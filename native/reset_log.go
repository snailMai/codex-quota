package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxResetLogFiles = 8
	resetLogTailSize = 256 * 1024
)

type resetSnapshot struct {
	account      string
	recordedAt   time.Time
	five, weekly int64
}

type cachedResetLog struct {
	size     int64
	modified time.Time
	snapshot resetSnapshot
}

type resetLogReader struct {
	root  string
	cache map[string]cachedResetLog
}

func newResetLogReader() resetLogReader {
	root := os.Getenv("CODEX_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return resetLogReader{}
		}
		root = filepath.Join(home, ".codex")
	}
	return resetLogReader{root: filepath.Join(root, "sessions")}
}

func (r *resetLogReader) read(now time.Time) resetSnapshot {
	if r.root == "" {
		return resetSnapshot{}
	}
	type logFile struct {
		path string
		info os.FileInfo
	}
	var files []logFile
	for _, day := range []time.Time{now, now.AddDate(0, 0, -1)} {
		dir := filepath.Join(r.root, day.Format("2006/01/02"))
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "rollout-") ||
				!strings.HasSuffix(entry.Name(), ".jsonl") {
				continue
			}
			if info, err := entry.Info(); err == nil {
				files = append(files, logFile{filepath.Join(dir, entry.Name()), info})
			}
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].info.ModTime().After(files[j].info.ModTime()) })
	cache := make(map[string]cachedResetLog, min(len(files), maxResetLogFiles))
	var newest resetSnapshot
	multipleAccounts := false
	for _, file := range files[:min(len(files), maxResetLogFiles)] {
		entry, found := r.cache[file.path]
		if !found || entry.size != file.info.Size() || !entry.modified.Equal(file.info.ModTime()) {
			entry = cachedResetLog{file.info.Size(), file.info.ModTime(), readResetLog(file.path, file.info.Size())}
		}
		cache[file.path] = entry
		snapshot := entry.snapshot
		if snapshot.recordedAt.IsZero() || snapshot.recordedAt.After(now.Add(time.Minute)) {
			continue
		}
		if newest.account != "" && snapshot.account != newest.account {
			multipleAccounts = true
		}
		if snapshot.recordedAt.After(newest.recordedAt) {
			newest = snapshot
		}
	}
	r.cache = cache
	if multipleAccounts {
		return resetSnapshot{}
	}
	return newest
}

func readResetLog(path string, size int64) resetSnapshot {
	file, err := os.Open(path)
	if err != nil {
		return resetSnapshot{}
	}
	defer file.Close()

	head, err := bufio.NewReaderSize(file, 64*1024).ReadSlice('\n')
	var meta struct {
		Type    string
		Payload struct {
			Originator string
			Account    string `json:"creator_account_id"`
		}
	}
	if err != nil || json.Unmarshal(head, &meta) != nil || meta.Type != "session_meta" ||
		meta.Payload.Originator != "Codex Desktop" || meta.Payload.Account == "" {
		return resetSnapshot{}
	}

	start := max(int64(0), size-resetLogTailSize)
	tail := make([]byte, size-start)
	if _, err := file.ReadAt(tail, start); err != nil {
		return resetSnapshot{}
	}
	if start != 0 {
		// The tail may start in the middle of a line.
		tail = tail[bytes.IndexByte(tail, '\n')+1:]
	}
	return parseResetSnapshot(tail, meta.Payload.Account)
}

func parseResetSnapshot(tail []byte, account string) resetSnapshot {
	type window struct {
		Minutes int   `json:"window_minutes"`
		Reset   int64 `json:"resets_at"`
	}
	for len(tail) > 0 {
		split := bytes.LastIndexByte(tail, '\n')
		line := tail[split+1:]
		tail = tail[:max(split, 0)]
		if !bytes.Contains(line, []byte(`"token_count"`)) {
			continue
		}
		var event struct {
			Type      string
			Timestamp time.Time
			Payload   struct {
				Type  string
				Rates struct {
					LimitID            string `json:"limit_id"`
					Primary, Secondary window
				} `json:"rate_limits"`
			}
		}
		if json.Unmarshal(line, &event) != nil || event.Type != "event_msg" ||
			event.Payload.Type != "token_count" || event.Payload.Rates.LimitID != "codex" ||
			event.Timestamp.IsZero() {
			continue
		}
		snapshot := resetSnapshot{account: account, recordedAt: event.Timestamp}
		for _, w := range []window{event.Payload.Rates.Primary, event.Payload.Rates.Secondary} {
			switch w.Minutes {
			case 300:
				snapshot.five = w.Reset
			case 10080:
				snapshot.weekly = w.Reset
			}
		}
		return snapshot
	}
	return resetSnapshot{}
}

func (s resetSnapshot) apply(q quotas, now time.Time) quotas {
	if q.Five.valid && s.five > now.Unix() {
		q.Five.resetAt = s.five
	}
	if q.Weekly.valid && s.weekly > now.Unix() {
		q.Weekly.resetAt = s.weekly
	}
	return q
}
