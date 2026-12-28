package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestPathFallback(t *testing.T) {
	for _, p := range []string{`\\?\C:\Users\old\.codex\sessions\2026\a.jsonl`, `C:\Users\old\.codex\sessions\2026\a.jsonl.zst`} {
		got := candidates(p, "current")
		n := filepath.Join("current", "sessions", "2026", "a.jsonl")
		if !slices.Contains(got, n) || !slices.Contains(got, n+".zst") {
			t.Fatal("path fallback")
		}
	}
}
func TestPrefix(t *testing.T) {
	a := State{Rows: []Local{{End: 1}}}
	b := State{Rows: []Local{{End: 1}, {End: 2}}}
	if s, ok := prefer(a, b); !ok || len(s.Rows) != 2 {
		t.Fatal("prefix")
	}
	b.Rows[0].End = 3
	if _, ok := prefer(a, b); ok {
		t.Fatal("conflicting versions")
	}
}
func newTrial() trial {
	t := trial{mac: true, stats: Stats{}, idx: Index{Nonce: "random", AsOf: 100, PeerIDs: map[string]string{}, PeerTurns: map[string]bool{}, Official: map[string]bool{}, Turns: map[string]bool{}}}
	t.bind("account", "code")
	return t
}
func fixture(id string) entry {
	return entry{Local: Local{Event: Event{ID: hash(id), Turn: hash(id), Thread: hash("thread"), At: 1, Usage: Tokens{Total: 10, Input: 8, Output: 2}}, End: 10}}
}
func TestPeer(t *testing.T) {
	m := newTrial()
	a := fixture("a")
	m.classify([]entry{a, a})
	if m.stats["preview"].Tokens != 10 {
		t.Fatal("local dedup")
	}
	m.idx.Check = m.indexSeal()
	w := trial{idx: m.idx, stats: Stats{}}
	w.bind("account", "code")
	w.classify([]entry{a, fixture("b")})
	if w.stats["preview"].Tokens != 10 || w.stats["duplicate.peer"].N != 1 {
		t.Fatal("peer dedup")
	}
	a.Usage.Input--
	a.Usage.Output++
	w.classify([]entry{a})
	if w.stats["conflict"].N != 1 {
		t.Fatal("peer conflict")
	}
	w.idx.Base.Tokens++
	if w.indexSeal() == m.idx.Check {
		t.Fatal("modified index")
	}
}
func TestHold(t *testing.T) {
	m := newTrial()
	a, b, c, d, e, f, g, h := fixture("a"), fixture("b"), fixture("c"), fixture("d"), fixture("e"), fixture("f"), fixture("g"), fixture("h")
	a.Account = "known"
	b.Legacy = true
	c.risk = "uncertain"
	d.risk = "inherited"
	e.End++
	f.At = 101
	m.idx.Official[m.tag("id:"+sign(m.key, "response:"+g.ID))] = true
	m.idx.Turns[m.tag("turn:"+sign(m.key, "thread:"+h.Thread)+sign(m.key, "turn:"+h.Turn))] = true
	m.classify([]entry{a, b, c, d, e, f, g, h})
	if m.stats["preview"].N != 0 {
		t.Fatal("unsafe inclusion")
	}
	for _, k := range []string{"alreadyAttributed", "legacy.excluded", "hold.uncertain", "hold.inherited", "hold.invalidTurn", "hold.afterSnapshot", "duplicate.formal", "hold.formalTurn"} {
		if m.stats[k].N != 1 {
			t.Fatal(k)
		}
	}
}

func TestEqualTotalsDifferentIDs(t *testing.T) {
	a, b := newTrial(), newTrial()
	a.classify([]entry{fixture("first")})
	b.classify([]entry{fixture("second")})
	if a.summaries()["preview"] == b.summaries()["preview"] {
		t.Fatal("same amount is not same response")
	}
}
