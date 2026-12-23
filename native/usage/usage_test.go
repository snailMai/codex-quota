package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

const meta = `{"type":"session_meta","payload":{"id":"foo","creator_account_id":"private-account","thread_source":"user"}}` + "\n"
const contextLine = `{"type":"turn_context","payload":{"turn_id":"turn","model":"future-model","effort":"high","cwd":"private-path"}}` + "\n"
const before = "2026-12-31T15:59:59Z"
const after = "2026-12-31T16:00:00Z"

func record(id, at string, end int) string {
	return fmt.Sprintf(`{"timestamp":"%s","type":"token_usage_record","payload":{"thread_id":"foo","response_id":"%s","turn_id":"turn","usage":{"input_tokens":80,"cached_input_tokens":50,"output_tokens":20,"reasoning_output_tokens":7,"total_tokens":100},"turn_token_usage":{"total_tokens":%d}}}`+"\n", at, id, end)
}
func fixture(t *testing.T) (string, *database) {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"sessions", "archived_sessions"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	db, err := openDB(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.close)
	return root, db
}
func save(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func load(t *testing.T, db *database, root string) Dataset {
	t.Helper()
	d, err := readLogs(db, root)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
func full() Query { return Query{Start: "2026-12-31", End: "2027-01-01", Group: "模型"} }

func TestIncrementalArchiveAndDates(t *testing.T) {
	root, db := fixture(t)
	path := filepath.Join(root, "sessions", "a.jsonl")
	one := "\ufeff" + meta + contextLine + record("first", before, 100)
	two := strings.Replace(contextLine, "future-model", "other", 1) + record("second", after, 200)
	save(t, path, one+two[:13])
	d := load(t, db, root)
	if d.Partial != 1 || len(d.Rows) != 1 {
		t.Fatal(d.Partial, len(d.Rows))
	}
	save(t, path, one+two)
	d = load(t, db, root)
	if d.Changed != 1 || d.Partial != 0 {
		t.Fatal("append")
	}
	q := full()
	r := buildReport(db, d, q)
	m := r.Summary
	if m.Total != 200 || m.Reason != 14 || m.NonCached != 60 || m.HitRate != 62.5 || m.Sessions != 1 || m.Turns != 1 || m.Responses != 2 || len(r.Ranking) != 2 || len(r.Trend) != 2 {
		t.Fatal(m)
	}
	for _, split := range []string{"设备", "模型", "输入与输出", "任务来源"} {
		q.Split = split
		var sum int64
		for _, p := range buildReport(db, d, q).Series {
			sum += p.Value
		}
		if sum != m.Total {
			t.Fatal("trend subtotal", split, sum)
		}
	}
	q.Start = "2027-01-01"
	if buildReport(db, d, q).Summary.Total != 100 {
		t.Fatal("Shanghai boundary")
	}
	if load(t, db, root).Changed != 0 {
		t.Fatal("unnecessary rescan")
	}
	z, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(root, "archived_sessions", "a.jsonl.zst")
	save(t, archive, string(z.EncodeAll([]byte(one+two), nil)))
	z.Close()
	if buildReport(db, load(t, db, root), full()).Summary.Total != 200 {
		t.Fatal("archive replay")
	}
	save(t, path, one)
	if buildReport(db, load(t, db, root), full()).Summary.Total != 200 {
		t.Fatal("truncated original")
	}
	save(t, archive, "bad frame")
	d = load(t, db, root)
	if d.Bad != 1 || buildReport(db, d, full()).Summary.Total != 200 {
		t.Fatal("last valid archive")
	}
}
func TestMissingConflictAndIsolation(t *testing.T) {
	root, db := fixture(t)
	log := meta + contextLine + record("r1", before, 100)
	save(t, filepath.Join(root, "sessions", "a.jsonl"), log+record("r1", before, 100)+"bad\n")
	save(t, filepath.Join(root, "sessions", "b.jsonl"), strings.Replace(log, "private-account", "other-account", 1))
	d := load(t, db, root)
	if len(d.Accounts) != 2 || d.Bad != 1 || buildReport(db, d, full()).Summary.Total != 0 {
		t.Fatal("mixed accounts")
	}
	q := full()
	q.Account = d.Accounts[0][:12]
	if buildReport(db, d, q).Summary.Total != 100 {
		t.Fatal("replay")
	}
	x := d.Rows[0]
	x.Usage.Total++
	if c := reconcile(append(d.Rows, x), x.Account); c.Conflicts != 1 || len(c.Rows) > 0 {
		t.Fatal("conflict")
	}
	x = d.Rows[0]
	x.End = 300
	if reconcile([]Local{x}, x.Account).Gaps != 1 {
		t.Fatal("missing history")
	}
}
func TestLegacyAndFork(t *testing.T) {
	var s State
	s.consume([]byte(meta))
	s.consume([]byte(contextLine))
	for _, n := range []int{100, 100, 200, 50, 150} {
		data, _ := json.Marshal(map[string]any{"type": "event_msg", "timestamp": before, "payload": map[string]any{"type": "token_count", "info": map[string]any{"total_token_usage": Tokens{Input: int64(n), Total: int64(n)}, "last_token_usage": Tokens{Input: 100, Total: 100}}}})
		s.consume(data)
	}
	if reconcile(s.Rows, s.Account).Legacy != 200 || !s.Uncertain {
		t.Fatal("legacy reset")
	}
	s.consume([]byte(record("r1", before, 100)))
	if reconcile(s.Rows, s.Account).Legacy != 0 {
		t.Fatal("overlap")
	}
	s.consume([]byte(strings.Replace(meta, `"id":"foo"`, `"id":"child","parent_thread_id":"foo"`, 1)))
	s.consume([]byte(record("r1", before, 100)))
	s.consume([]byte(strings.Replace(record("r2", after, 100), `"thread_id":"foo"`, `"thread_id":"child"`, 1)))
	if len(reconcile(s.Rows, s.Account).Rows) != 2 {
		t.Fatal("inherited response")
	}
}
func TestTwoDevices(t *testing.T) {
	a, adb := fixture(t)
	b, bdb := fixture(t)
	share := t.TempDir()
	save(t, filepath.Join(a, "sessions", "a.jsonl"), meta+contextLine+record("first", before, 100))
	save(t, filepath.Join(b, "sessions", "b.jsonl"), meta+contextLine+record("first", before, 100)+record("second", after, 200))
	left, right := load(t, adb, a), load(t, bdb, b)
	q := full()
	q.Sync = true
	q.Secret = strings.Repeat("b", 64)
	q.Directory = share
	first := buildReport(adb, left, q)
	if first.Summary.Total != 100 {
		t.Fatal(first.Status)
	}
	second := buildReport(bdb, right, q)
	if second.Summary.Total != 200 || len(second.Peers) != 1 || strings.Contains(second.Status, "异常") {
		t.Fatal(second.Status)
	}
	for i := 0; i < 2; i++ {
		r := buildReport(adb, left, q)
		if r.Summary.Total != 200 || len(r.Peers) != 1 {
			t.Fatal(r.Status)
		}
	}
	files, _ := filepath.Glob(filepath.Join(share, "v1", "*", "devices", right.Device, "*", "*", "*.json"))
	if len(files) != 2 {
		t.Fatal(len(files))
	}
	raw, _ := os.ReadFile(files[1])
	for _, secret := range []string{"private-account", "private-path", "second", q.Secret, "foo"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("sensitive data in shard")
		}
	}
	s, err := readShard(files[1])
	if err != nil {
		t.Fatal(err)
	}
	key := sign(q.Secret, "account:"+right.Accounts[0])
	original := s
	if err := os.Rename(files[1], files[1]+".part"); err != nil {
		t.Fatal(err)
	}
	incomplete := buildReport(adb, left, q)
	if incomplete.Summary.Total != 200 || !strings.Contains(incomplete.Status, "异常") {
		t.Fatal("missing day")
	}
	if err := os.Rename(files[1]+".part", files[1]); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buildReport(adb, left, q).Status, "异常") {
		t.Fatal("recovery")
	}
	conflicting := original
	conflicting.Updated++
	conflicting.Signature = conflicting.signature(key)
	if err := writeJSON(files[1], conflicting); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buildReport(adb, left, q).Status, "异常") {
		t.Fatal("same revision conflict")
	}
	s.Revision = 2
	s.Signature = s.signature(key)
	if err = writeJSON(files[1], s); err != nil {
		t.Fatal(err)
	}
	if buildReport(adb, left, q).Summary.Total != 200 {
		t.Fatal("new revision")
	}
	for _, bad := range []Shard{original, {Schema: 9}, {Schema: 1, Revision: 2}} {
		if err = writeJSON(files[1], bad); err != nil {
			t.Fatal(err)
		}
		r := buildReport(adb, left, q)
		if r.Summary.Total != 200 || !strings.Contains(r.Status, "异常") {
			t.Fatal("stale or malformed", r.Status)
		}
	}
	save(t, files[1], "{")
	if buildReport(adb, left, q).Summary.Total != 200 {
		t.Fatal("partial snapshot")
	}
	q.Directory = filepath.Join(share, "missing")
	if buildReport(adb, left, q).Summary.Total != 100 {
		t.Fatal("offline")
	}
	q.Sync = false
	if buildReport(adb, left, q).Summary.Total != 100 {
		t.Fatal("local only")
	}
}
func TestWeekAndTime(t *testing.T) {
	stamp, _ := time.Parse(time.RFC3339, after)
	if bucket(stamp.In(shanghai), "每周") != "2026-12-28" || bucket(stamp.In(shanghai), "每月") != "2027-01" {
		t.Fatal("time zone")
	}
}

func TestLimitsAndAccountSwitch(t *testing.T) {
	var s State
	s.consume([]byte(meta))
	s.consume([]byte(`{"timestamp":"2026-12-31T15:59:59Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","primary":{"window_minutes":300,"resets_at":1798736400,"used_percent":21},"secondary":{"window_minutes":10080,"resets_at":1798800000,"used_percent":40}}}}`))
	q := full()
	q.Account = s.Account
	if len(history(s.Observations, q)) != 2 || len(s.Rows) != 0 {
		t.Fatal("quota-only snapshot")
	}
	q.Account = "other"
	if len(history(s.Observations, q)) != 0 {
		t.Fatal("quota crossed accounts")
	}
	q.Account = s.Account
	newer := s.Observations[0]
	newer.Reset += 18000
	newer.Remaining = 98
	s.Observations = append(s.Observations, newer, newer)
	if len(history(s.Observations, q)) != 3 {
		t.Fatal("new window or repeated snapshot")
	}
}

func TestFilterAndMapping(t *testing.T) {
	root, db := fixture(t)
	project := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	cwd, _ := json.Marshal(project)
	context := strings.Replace(contextLine, `"private-path"`, string(cwd), 1)
	save(t, filepath.Join(root, "sessions", "one.jsonl"), meta+context+record("first", before, 100)+strings.Replace(context, "high", "low", 1)+record("second", after, 200))
	d := load(t, db, root)
	q := full()
	q.Aliases = map[string]string{d.Rows[0].Root: "mapped"}
	q.Project = "mapped"
	q.Effort = "low"
	q.Group = "会话"
	r := buildReport(db, d, q)
	if len(r.Ranking) != 1 || r.Summary.Total != 100 || r.Summary.Projects != 1 {
		t.Fatal(r.Summary)
	}
	q.Thread = r.Ranking[0].Name
	q.Group = "回合"
	q.Effort = ""
	if buildReport(db, d, q).Summary.Total != 200 {
		t.Fatal("drilldown")
	}
	q.Account = "归属不明"
	q.Sync = true
	q.Secret = strings.Repeat("c", 64)
	q.Directory = t.TempDir()
	buildReport(db, d, q)
	entries, _ := os.ReadDir(q.Directory)
	if len(entries) != 0 {
		t.Fatal("unknown account published")
	}
}
func TestRestartAndRedaction(t *testing.T) {
	root, db := fixture(t)
	path := filepath.Join(root, "sessions", "log.jsonl")
	save(t, path, meta+contextLine+`{"type":"response_item","payload":{"content":"secret-body"}}`+"\n"+record("first", before, 100))
	d := load(t, db, root)
	again, err := openDB(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer again.close()
	next := load(t, again, root)
	if next.Device != d.Device || next.Changed != 0 || len(next.Rows) != 1 {
		t.Fatal("persistent checkpoint")
	}
	raw, err := os.ReadFile(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"secret-body", "private-account", "private-path"} {
		if strings.Contains(string(raw), marker) {
			t.Fatal("private field persisted")
		}
	}
}
