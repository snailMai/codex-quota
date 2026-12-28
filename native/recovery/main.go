package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type Tokens struct{ Total, Input, Output, Cached, Reason, Write int64 }
type Event struct {
	ID, Thread, Turn string
	Usage            Tokens
	At               int64
}
type Local struct {
	Event
	Account string
	Legacy  bool
	End     int64
}
type State struct {
	Rows                 []Local
	Account, Thread      string
	Inherited, Uncertain bool
	Skipped, Invalid     int
}
type View struct {
	Catalog struct{ Space string }
	Rows    []struct {
		Event
		OS string
	}
	Updated string
}

func hash(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func sign(k, v string) string {
	m := hmac.New(sha256.New, []byte(k))
	m.Write([]byte(v))
	return hex.EncodeToString(m.Sum(nil))
}
func must(err error) {
	if err != nil {
		panic("Read-only cache operation failed")
	}
}
func read(d *database, q string) []byte { b, e := d.query(q, nil); must(e); return b }
func load(d *database, s string, z any) bool {
	b := read(d, "select body from cache where key='"+hash(s)+"'")
	if b == nil {
		return false
	}
	must(gob.NewDecoder(bytes.NewReader(b)).Decode(z))
	return true
}
func unhex(s string) string { b, e := hex.DecodeString(s); must(e); return string(b) }

type Count struct{ N, Tokens int64 }
type Stats map[string]Count

func (s Stats) add(k string, n int64)  { c := s[k]; c.N++; c.Tokens += n; s[k] = c }
func (s Stats) rows(k string, r Local) { s.add(k, r.Usage.Total) }
func output(file string, v any) {
	f, e := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(e)
	defer f.Close()
	must(json.NewEncoder(f).Encode(v))
}

// A single-use index of opaque tags, bound to the paired account and frozen snapshot.
type Index struct {
	Nonce, Check, Updated      string
	Base, Mac                  Count
	AsOf                       int64
	Official, Turns, PeerTurns map[string]bool
	PeerIDs                    map[string]string
	Incomplete                 bool
}
type trial struct {
	sets      map[string][]string
	flags     map[string][]string
	idx       Index
	key, salt string
	mac       bool
	stats     Stats
}

func (t *trial) tag(s string) string { return sign(t.salt, s)[:32] }
func (t *trial) bind(acct, code string) {
	t.key = sign(code, "account:"+acct)
	t.salt = sign(t.key, "preview-v2:"+t.idx.Nonce)
	if !t.mac && t.idx.Check != t.indexSeal() {
		panic("Pairing or account mismatch")
	}
}
func (t *trial) indexSeal() string {
	idx := t.idx
	idx.Check = ""
	b, e := json.Marshal(idx)
	must(e)
	return sign(t.salt, "index:"+string(b))
}
func (t *trial) baseline(v View) {
	if v.Catalog.Space != sign(t.key, "space") || len(v.Rows) == 0 || v.Updated == "" {
		panic("No paired snapshot")
	}
	i := &t.idx
	i.Updated = v.Updated
	i.Official = map[string]bool{}
	i.Turns = map[string]bool{}
	i.PeerIDs = map[string]string{}
	i.PeerTurns = map[string]bool{}
	for _, r := range v.Rows {
		id := t.tag("id:" + r.ID)
		if i.Official[id] || !valid(r.Usage) {
			panic("Invalid snapshot")
		}
		i.Official[id] = true
		i.Turns[t.tag("turn:"+r.Thread+r.Turn)] = true
		i.Base.N++
		i.Base.Tokens += r.Usage.Total
		i.AsOf = max(i.AsOf, r.At)
		t.stats.add("base."+r.OS, r.Usage.Total)
	}
	if t.stats["base.Windows"].N == 0 || t.stats["base.macOS"].N == 0 {
		panic("Need both devices")
	}
}
func valid(u Tokens) bool {
	return u.Total > 0 && u.Total <= 1e12 && u.Input >= 0 && u.Output >= 0 && u.Input <= u.Total && u.Output <= u.Total && u.Input+u.Output == u.Total && u.Cached >= -1 && u.Cached <= u.Input && u.Write >= -1 && u.Write <= u.Input && u.Reason >= -1 && u.Reason <= u.Output
}

type entry struct {
	Local
	risk string
}

func (t *trial) summaries() map[string]string {
	result := map[string]string{}
	for group, ids := range t.sets {
		sort.Strings(ids)
		result[group] = sign(t.key, "response-set-v1:"+strings.Join(ids, ""))
	}
	return result
}
func (t *trial) classify(rows []entry) {
	t.sets = map[string][]string{}
	if t.flags == nil {
		t.flags = map[string][]string{}
	}
	s, i := t.stats, &t.idx
	seen := map[string]entry{}
	bad := map[string]bool{}
	groups := map[string][]entry{}
	for _, r := range rows {
		if r.Legacy {
			s.rows("legacy.excluded", r.Local)
			continue
		}
		if p, ok := seen[r.ID]; ok {
			if p.Event != r.Event || p.End != r.End {
				bad[p.Thread+p.Turn] = true
				bad[r.Thread+r.Turn] = true
				t.flags["conflict"] = append(t.flags["conflict"], r.ID)
				s.rows("conflict", r.Local)
			} else {
				s.rows("duplicate.local", r.Local)
			}
			if p.Account != "" || r.Account == "" && p.risk != "" {
				continue
			}
		}
		seen[r.ID] = r
	}
	for _, r := range seen {
		k := r.Thread + r.Turn
		groups[k] = append(groups[k], r)
	}
	for k, g := range groups {
		sort.Slice(g, func(a, b int) bool { return g[a].End < g[b].End })
		turn := t.tag("turn:" + sign(t.key, "thread:"+g[0].Thread) + sign(t.key, "turn:"+g[0].Turn))
		peer := i.PeerTurns[turn]
		if t.mac {
			i.PeerTurns[turn] = true
		}
		var sum int64
		risk := ""
		var eligible []entry
		for _, r := range g {
			id := t.tag("id:" + sign(t.key, "response:"+r.ID))
			peerValue, overlap := i.PeerIDs[id]
			content, err := json.Marshal(r.Event)
			must(err)
			fingerprint := t.tag("value:" + string(content))
			if overlap && peerValue != fingerprint {
				t.flags["conflict"] = append(t.flags["conflict"], r.ID)
				s.rows("conflict", r.Local)
			}
			if t.mac {
				i.PeerIDs[id] = fingerprint
			}
			sum += r.Usage.Total
			if !valid(r.Usage) || r.End != sum || r.At <= 0 || len(r.Thread) != 64 || len(r.Turn) != 64 || len(r.ID) != 64 {
				bad[k] = true
			}
			if r.Account != "" {
				s.rows("alreadyAttributed", r.Local)
				if !i.Official[id] {
					s.rows("attributedOutsideSnapshot", r.Local)
				}
				if (overlap || peer) && !i.Official[id] {
					s.rows("peerKnownOverlap", r.Local)
				}
				risk = "mixedAccountEvidence"
				continue
			}
			if i.Official[id] {
				s.rows("duplicate.formal", r.Local)
				continue
			}
			if overlap {
				s.rows("duplicate.peer", r.Local)
				risk = "peerTurn"
				continue
			}
			if r.risk != "" {
				risk = r.risk
			}
			if r.At > i.AsOf {
				risk = "afterSnapshot"
			}
			eligible = append(eligible, r)
		}
		if peer {
			risk = "peerTurn"
		}
		if i.Turns[turn] {
			risk = "formalTurn"
		}
		if bad[k] {
			risk = "invalidTurn"
		}
		if risk == "invalidTurn" {
			t.flags["invalidTurn"] = append(t.flags["invalidTurn"], k)
		}
		for _, r := range eligible {
			group := "preview"
			if risk != "" {
				group = "hold." + risk
			}
			raw, _ := json.Marshal(r.Event)
			t.sets[group] = append(t.sets[group], sign(t.key, "row:"+string(raw)))
			if risk != "" {
				s.rows("hold."+risk, r.Local)
			} else {
				s.rows("preview", r.Local)
			}
		}
	}
}
func main() {
	defer func() {
		if e := recover(); e != nil {
			msg, ok := e.(string)
			if !ok {
				msg = "Preview failed"
			}
			os.Stderr.WriteString(msg + "\n")
			os.Exit(1)
		}
	}()

	if len(os.Args) != 2 || os.Args[1] != "--single-account" {
		panic("Requires explicit --single-account confirmation")
	}
	home, e := os.UserHomeDir()
	must(e)
	root := os.Getenv("CODEX_HOME")
	if root == "" {
		root = filepath.Join(home, ".codex")
	}
	t := trial{mac: runtime.GOOS == "darwin", stats: Stats{}}
	base := os.Getenv("LOCALAPPDATA")
	if t.mac {
		base = filepath.Join(home, "Library", "Application Support")
		t.idx.Nonce = rand.Text()
	} else {
		b, e := os.ReadFile("comparison-v2.json")
		must(e)
		must(json.Unmarshal(b, &t.idx))
		if int64(len(t.idx.Official)) != t.idx.Base.N || t.idx.Base.N == 0 || len(t.idx.PeerIDs) == 0 || len(t.idx.Turns) == 0 || len(t.idx.PeerTurns) == 0 {
			panic("Invalid index")
		}
	}
	usage := filepath.Join(base, "Codex Quota", "Usage")
	meta, e := openDB(filepath.Join(root, "state_5.sqlite"))
	must(e)
	defer meta.close()
	db, e := openDB(filepath.Join(usage, "usage.sqlite"))
	must(e)
	defer db.close()
	read(meta, "BEGIN")
	read(db, "BEGIN")
	t.flags = map[string][]string{}
	acct, rows := cached(meta, db, root, t.stats, t.flags)
	b, e := os.ReadFile(filepath.Join(usage, "pairing-code.txt"))
	if !t.mac && os.IsNotExist(e) {
		b, e = io.ReadAll(io.LimitReader(os.Stdin, 256))
	}
	must(e)
	code := strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff"))
	if len(code) != 64 {
		panic("Existing pairing code unavailable")
	}
	t.bind(acct, code)
	if t.mac {
		var v View
		if !load(db, "latest-project-view:"+acct, &v) {
			panic("No snapshot")
		}
		t.baseline(v)
	}
	t.classify(rows)
	for _, k := range []string{"missing", "ambiguous", "peerKnownOverlap", "conflict"} {
		if t.stats[k].N > 0 {
			t.idx.Incomplete = true
		}
	}
	if t.mac {
		t.idx.Mac = t.stats["preview"]
		t.idx.Check = t.indexSeal()
		output("comparison-v2.json", t.idx)
	}
	net := t.idx.Mac.Tokens
	if !t.mac {
		net += t.stats["preview"].Tokens
	}
	result := map[string]any{"Trial": hash(t.idx.Nonce)[:12], "System": runtime.GOOS, "Snapshot": t.idx.Updated, "Baseline": t.idx.Base, "MacPreview": t.idx.Mac, "Counters": t.stats, "Generated": time.Now().Format(time.RFC3339), "PendingPeer": t.mac}
	for kind, ids := range t.flags {
		for n, id := range ids {
			ids[n] = sign(t.key, "issue:"+kind+":"+id)[:24]
		}
		sort.Strings(ids)
	}
	result["AnomalyIDs"] = t.flags
	result["SetDigests"] = t.summaries()
	if !t.idx.Incomplete {
		result["ProvisionalAdded"] = net
		result["ProvisionalTotal"] = t.idx.Base.Tokens + net
	}
	output("Preview-"+runtime.GOOS+"-"+time.Now().Format("20060102-150405")+".json", result)
}
