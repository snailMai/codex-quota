package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func recoveryFixture(t *testing.T, label string) (*database, Dataset) {
	t.Helper()
	root, db := fixture(t)
	metaDB, e := openDB(filepath.Join(root, "state_5.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer metaDB.close()
	for _, sql := range []string{"create table threads(id,creator_account_id,attached_thread_parent_id,created_at integer)", "create table thread_spawn_edges(child_thread_id)", "insert into threads values('known" + label + "','acct',null,1),('plain" + label + "',null,null,1),('legacy" + label + "',null,null,1),('prior" + label + "',null,null,1),('orphan" + label + "',null,null,1)"} {
		if _, err := metaDB.query(sql, nil); err != nil {
			t.Fatal(err)
		}
	}
	d := load(t, db, root)
	acct := digest("acct")
	d.Accounts = []string{acct}
	d.View = &viewCache{}
	for n, kind := range []string{"known", "plain", "legacy", "prior"} {
		id := kind + label
		path := filepath.Join(root, id+".jsonl")
		e := Event{ID: digest("response" + id), Thread: digest(id), Turn: digest("turn" + id), At: time.Date(2025, 1, 1+n, 0, 0, 0, 0, time.UTC).UnixMilli(), Usage: Tokens{Input: 80, Output: 20, Total: 100}, Source: "用户线程", Model: kind, Project: kind, Effort: "high"}
		r := Local{Event: e, End: 100, Root: digest("root" + kind)}
		if n == 0 {
			r.Account = acct
		} else {
			d.Unknown++
		}
		st := State{Thread: r.Thread, Rows: []Local{r}, Uncertain: n > 1}
		if n == 2 {
			copy := r
			copy.Legacy = true
			copy.ID = digest("legacy-copy")
			st.Rows = append(st.Rows, copy)
		}
		if n == 3 {
			if err := db.save("usage-v1:"+path, st); err != nil {
				t.Fatal(err)
			}
		}
		d.collect(st, path, false)
		d.Rows = append(d.Rows, st.Rows...)
	}
	return db, d
}

const testUntil = "2025-12-30 23:59:59.999"

func TestTierViews(t *testing.T) {
	db, d := recoveryFixture(t, "one")
	q := Query{Start: "2025-01-01", End: "2025-12-31", Group: "项目排行"}
	until := testUntil
	if r := buildReport(db, d, q); r.Summary.Total != 100 || r.Recovered != 0 {
		t.Fatal("default")
	}
	q.SetHistory = &until
	strict := buildReport(db, d, q)
	if strict.Summary.Total != 300 || strict.Recovered != 200 || len(strict.Anomalies) != 1 || !strings.Contains(strict.Anomalies[0], "缓存缺失") {
		t.Fatal(strict.Error, strict.HistoryStatus, strict.Anomalies, strict.Summary)
	}
	q.SetHistory = nil
	q.Comprehensive = true
	combined := buildReport(db, d, q)
	if combined.Summary.Total != 400 || combined.Estimated != 100 || len(combined.Ranking) != 4 || len(combined.Trend) != 4 || combined.ResponseDigest == strict.ResponseDigest {
		t.Fatal("combined", combined.Summary)
	}
	q.Group = "模型"
	models := buildReport(db, d, q)
	if len(models.Ranking) != 4 || models.ResponseDigest != combined.ResponseDigest {
		t.Fatal("models")
	}
	q.Project = "prior"
	if r := buildReport(db, d, q); r.Summary.Total != 100 || r.Trend[0].Total != 100 || r.Ranking[0].Name != "prior" {
		t.Fatal("drilldown")
	}
	q.Comprehensive = false
	if r := buildReport(db, d, q); r.Summary.Total != 0 {
		t.Fatal("filter")
	}
	q.Project = ""
	d.Accounts = append(d.Accounts, digest("other"))
	q.Account = d.Accounts[0][:12]
	if r := buildReport(db, d, q); r.Summary.Total != 100 {
		t.Fatal("multi-account")
	}
	if d.Rows[1].Tier != "" || d.Rows[1].Account != "" {
		t.Fatal("mutated input")
	}
}
func TestRecoveryIsolation(t *testing.T) {
	db, d := recoveryFixture(t, "A")
	peerDB, peer := recoveryFixture(t, "B")
	until := testUntil
	q := Query{Start: "2025-01-01", End: "2025-12-31", Group: "模型", Secret: digest("secret"), Directory: t.TempDir(), Sync: true, SetHistory: &until}
	q.SetHistory = nil
	original := buildReport(db, d, q)
	files, _ := filepath.Glob(filepath.Join(q.Directory, "v1", "*", "devices", "*", "*", "*", "*.json"))
	if len(files) != 1 || original.Summary.Total != 100 {
		t.Fatal("base", original.Status)
	}
	prior, _ := os.ReadFile(files[0])
	q.SetHistory = &until
	one := buildReport(db, d, q)
	two := buildReport(peerDB, peer, q)
	if one.Summary.Total != 300 || two.Summary.Total != 600 {
		t.Fatal(one.Summary, two.Summary, two.Status, two.HistoryStatus, two.Anomalies)
	}
	q.SetHistory = nil
	d.View = &viewCache{}
	q.Comprehensive = true
	a, b := buildReport(db, d, q), buildReport(peerDB, peer, q)
	if a.Summary.Total != 800 || a.ResponseDigest != b.ResponseDigest || a.Estimated != 200 {
		t.Fatal("synchronized", a.Summary, b.Summary)
	}
	after, _ := os.ReadFile(files[0])
	if string(prior) != string(after) {
		t.Fatal("metering shard changed")
	}
	var rawView SyncResult
	if err := db.load("latest-project-view:"+d.Accounts[0], &rawView); err != nil || len(rawView.Rows) != 2 || len(rawView.RecoveredRows) != 6 {
		t.Fatal("derived rows altered baseline")
	}
	q.Sync = false
	q.UseSynced = true
	q.Comprehensive = false
	snapshot := buildReport(db, d, q)
	if snapshot.Summary.Total != 600 || snapshot.ResponseDigest != two.ResponseDigest {
		t.Fatal("snapshot")
	}
	q.Comprehensive = true
	if buildReport(db, d, q).Summary.Total != 800 {
		t.Fatal("toggle")
	}
	files, _ = filepath.Glob(filepath.Join(q.Directory, "v1", "*", "recovery", "*", peer.Device, "2025*.json"))
	if len(files) != 3 {
		t.Fatal("recovery days")
	}
	data, _ := os.ReadFile(files[0])
	for _, s := range []string{q.Secret, d.Accounts[0], peer.Rows[1].ID, "private-path"} {
		if strings.Contains(string(data), s) {
			t.Fatal("leak")
		}
	}
	if err := os.WriteFile(files[0], []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	q.Sync = true
	d.View = &viewCache{}
	if r := buildReport(db, d, q); r.Summary.Total != 200 || !strings.Contains(r.HistoryStatus, "等待") {
		t.Fatal("tampered layer", r.HistoryStatus)
	}
}
func TestRecoveryBoundaries(t *testing.T) {
	db, d := recoveryFixture(t, "A")
	idx := map[string]bool{}
	for _, r := range d.Rows {
		idx[r.Thread] = true
	}
	rows, _ := d.candidates(db, idx, 1<<60, "Windows")
	tiers := map[string]int{}
	for _, r := range rows {
		tiers[r.Tier]++
	}
	if tiers["pending"] != 1 || tiers["estimate"] != 1 || tiers["strict"] != 1 {
		t.Fatal(tiers)
	}
	d.evidence[d.Rows[1].Thread].unsafe = true
	d.Rows[2].End++
	d.Rows[4].Usage.Total++
	if got, _ := d.candidates(db, idx, 1<<60, "Windows"); len(got) != 0 {
		t.Fatal("bad rows accepted")
	}
	base := map[string]DeviceEvent{"one": {Event: Event{ID: "one", Thread: "a", Turn: "one"}}}
	dup := DeviceEvent{Event: Event{ID: "one", Thread: "b", Turn: "other", Tier: "strict"}}
	suffix := dup
	suffix.ID = "two"
	var s SyncResult
	s.mergeHistory(base, []DeviceEvent{dup, suffix})
	if len(base) != 1 || len(s.Issues) != 1 {
		t.Fatal("partial duplicate")
	}
	if responseDigest([]DeviceEvent{dup, suffix}) != responseDigest([]DeviceEvent{suffix, dup}) || responseDigest([]DeviceEvent{dup}) == responseDigest([]DeviceEvent{suffix}) {
		t.Fatal("digest")
	}
	raw, _ := json.Marshal(s.Issues)
	if strings.Contains(string(raw), "other") {
		t.Fatal("identifier leak")
	}
}

func TestSameTurnRepeatedAcrossDevices(t *testing.T) {
	a := DeviceEvent{Device: "A", OS: "macOS", Event: Event{Thread: "one", Turn: "two", ID: "response", Tier: "strict", Usage: Tokens{Total: 10}}}
	b := a
	b.Device = "B"
	b.OS = "Windows"
	rows := map[string]DeviceEvent{}
	var s SyncResult
	s.mergeHistory(rows, []DeviceEvent{a, b})
	if len(rows) != 1 || rows[a.ID].OS != "" {
		t.Fatal("expected one unattributed response")
	}
	b.Usage.Total++
	rows = map[string]DeviceEvent{}
	s.mergeHistory(rows, []DeviceEvent{a, b})
	if len(rows) != 0 {
		t.Fatal("conflicting responses counted")
	}
}
