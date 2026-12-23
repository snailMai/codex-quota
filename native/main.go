package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"
)

type locateResult struct {
	host     uintptr
	size     geometry
	position placement
	source   string
	err      error
}

func locate(ctx context.Context, worker string, models chan<- modelRequest, host uintptr, size geometry) locateResult {
	if position := locateModelButton(ctx, models, host, size); position.valid(size) {
		return locateResult{host: host, size: size, position: position, source: "UIA"}
	}
	result := locateResult{host: host, size: size, source: "OCR"}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	output, err := child(ctx, worker, strconv.FormatUint(uint64(host), 10)).Output()
	if err != nil {
		result.err = err
		return result
	}
	if len(output) > 0 {
		result.err = json.Unmarshal(output, &result.position)
	}
	return result
}

func printQuota(q quotas) {
	fmt.Printf("usage_read_at=%s five=%d five_present=%t five_reset=%s weekly=%d weekly_present=%t weekly_reset=%s\n",
		time.Now().Format("15:04:05.000"), q.Five.percent, q.Five.valid, resetLabel(q.Five.resetAt, "15:04"),
		q.Weekly.percent, q.Weekly.valid, resetLabel(q.Weekly.resetAt, "01/02T15:04"))
}

func queryMode() error {
	host, _ := findHost(0, "")
	if host == 0 {
		return fmt.Errorf("Codex window unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	requests := make(chan uintptr, 1)
	fetches := make(chan fetchResult, 1)
	go runQuotaReader(ctx, requests, fetches, nil)
	requests <- host
	select {
	case result := <-fetches:
		printQuota(result.value)
		return result.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func run(worker string, verbose bool) error {
	lock, _, err := createMutex.Call(0, 1, pointer(u16("Local\\CodexQuotaComposer")))
	if lock == 0 {
		return err
	}
	defer syscall.CloseHandle(syscall.Handle(lock))
	if err == syscall.Errno(183) {
		return nil
	}
	instance, err := registerOverlay()
	if err != nil {
		return err
	}
	removeTray := installTray(instance, filepath.Dir(worker))
	defer removeTray()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	locations := make(chan locateResult, 1)
	requests := make(chan uintptr, 1)
	fetches := make(chan fetchResult, 1)
	models := make(chan modelRequest)
	go runQuotaReader(ctx, requests, fetches, models)
	var probing screenProbe
	defer probing.close()
	defer rendered.close()
	deadline := time.Now().Add(90 * time.Second)
	var host uintptr
	var hostPath string
	var size geometry
	var current placement
	var currentSignature, attemptedSignature uint32
	var looked, locating, fetching, painted bool
	var lastCaptureFailure string
	var nextLocation, nextFetch, nextTick time.Time
	var value quotas
	for {
		pump()
		now := time.Now()
		if now.Before(nextTick) {
			waitForInput.Call(0, 0, uintptr(100), 0x04ff, 4)
			continue
		}
		nextTick = now.Add(650 * time.Millisecond)
		candidate, path := findHost(host, hostPath)
		if candidate == 0 && now.After(deadline) {
			return nil
		}
		if candidate != 0 {
			deadline = now.Add(8 * time.Second)
		}
		dim, ok := clientGeometry(candidate)
		if !ok {
			dim = geometry{}
		}
		if host != candidate {
			value = quotas{}
			nextFetch = time.Time{}
		}
		if host != candidate || size != dim {
			rendered.close()
			host, hostPath, size = candidate, path, dim
			current = placement{}
			looked, painted = false, false
			nextLocation = time.Time{}
		}
		active := ok && !yes(isIconic, host)
		select {
		case query := <-fetches:
			fetching = false
			if query.host == host {
				if value != query.value {
					value, painted = query.value, false
				}
				if verbose && query.err != nil {
					fmt.Println("query:", query.err)
				}
				if verbose {
					printQuota(value)
				}
			}
		default:
		}
		select {
		case found := <-locations:
			locating = false
			if active && found.host == host && found.size == size {
				if found.err == nil && found.position.valid(size) {
					anchor, available := probing.fingerprint(host, found.position.probeArea())
					if available {
						current, currentSignature = found.position, anchor
						if verbose {
							fmt.Printf("located host=%d source=%s position=%+v\n", host, found.source, current)
						}
					}
				} else {
					if found.err != nil {
						looked = false
					}
					if verbose {
						fmt.Printf("locate miss host=%d source=%s err=%v\n", host, found.source, found.err)
					}
				}
				nextLocation = now.Add(4 * time.Second)
			}
		default:
		}
		if host != 0 && !fetching && !now.Before(nextFetch) {
			const quotaInterval = 5 * time.Second
			fetching = true
			requests <- host
			nextFetch = nextFetch.Add(quotaInterval)
			if !nextFetch.After(now) {
				nextFetch = now.Add(quotaInterval)
			}
		}
		if !active {
			if painted {
				rendered.hide()
				painted = false
			}
			continue
		}
		if current.valid(size) {
			sig, visible := probing.fingerprint(host, current.probeArea())
			switch {
			case visible && sig == currentSignature:
				if !painted {
					if err := rendered.show(host, instance, current, size.DPI, value); err != nil {
						return err
					}
					painted = true
				}
				continue
			case !visible:
				rendered.hide()
				painted = false
				continue
			default:
				rendered.hide()
				current = placement{}
				looked, painted = false, false
				nextLocation = now.Add(650 * time.Millisecond)
			}
		}
		if locating || now.Before(nextLocation) {
			continue
		}
		// A failed lookup is retried after visible composer pixels change.
		w := min(size.Width, int32(650*size.DPI/96), 1600)
		h := min(size.Height, int32(105*size.DPI/96), 320)
		band := rect{size.Width - w, size.Height - h, size.Width, size.Height}
		signature, visible := probing.fingerprint(host, band)
		if verbose && !visible && probing.failure != lastCaptureFailure {
			fmt.Printf("host=%d size=%+v capture: %s\n", host, size, probing.failure)
			lastCaptureFailure = probing.failure
		}
		if !visible || (looked && signature == attemptedSignature) {
			continue
		}
		looked, locating, attemptedSignature = true, true, signature
		go func(hwnd uintptr, d geometry) { locations <- locate(ctx, worker, models, hwnd, d) }(host, size)
	}
}

func main() {
	runtime.LockOSThread()
	setDPI.Call(^uintptr(3))
	if len(os.Args) > 1 && os.Args[1] == "--query" {
		if err := queryMode(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	exe, err := os.Executable()
	if err == nil {
		worker := filepath.Join(filepath.Dir(exe), "quota-locate.exe")
		_, err = os.Stat(worker)
		if err == nil {
			err = run(worker, os.Getenv("CODEX_QUOTA_TRACE") == "1")
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
