package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptedProjectExchange(t *testing.T) {
	root, db := fixture(t)
	other, peer := fixture(t)
	// Two distinct directories with the same name.
	for i, dir := range []string{root, other} {
		path := filepath.Join(dir, "private-demo")
		if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		save(t, filepath.Join(dir, "sessions", "log.jsonl"), projectLog(path)+record([]string{"one", "two"}[i], before, 100))
	}
	a, b := load(t, db, root), load(t, peer, other)
	q := full()
	q.Group = "项目排行"
	q.Sync = true
	q.Directory = t.TempDir()
	q.Secret = strings.Repeat("a", 64)
	buildReport(db, a, q)
	buildReport(peer, b, q)
	r := buildReport(db, a, q)
	if len(r.Ranking) != 2 || len(r.Catalog) != 2 || !r.Catalog[0].Pending || r.Summary.Total != 200 {
		t.Fatal("unexpected auto merge", r.Status)
	}
	files, _ := filepath.Glob(filepath.Join(q.Directory, "v1", "*", "projects", a.Device+".json"))
	if len(files) != 1 {
		t.Fatal("project doc")
	}
	read := func() []byte {
		raw, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	raw := read()
	if bytes.Contains(raw, []byte("private-demo")) || bytes.Contains(raw, []byte(q.Secret)) {
		t.Fatal("plaintext")
	}
	buildReport(db, a, q)
	if !bytes.Equal(raw, read()) {
		t.Fatal("unchanged file rewritten")
	}
	id, target := r.Catalog[0].ID, r.Catalog[1].ID
	if !r.Catalog[0].Local {
		id, target = target, id
	}
	cached := full()
	cached.UseSynced = true
	cached.Group = q.Group
	cached.Edit = &ProjectEdit{Action: "merge", ID: id, Target: target}
	merged := buildReport(db, a, cached)
	if len(merged.Ranking) != 1 || counts(r.Summary) != counts(merged.Summary) || merged.Error != "" {
		t.Fatal("cached merge", merged.Error)
	}
	buildReport(db, a, q)
	published := read()
	got := buildReport(peer, b, q)
	if len(got.Ranking) != 1 || counts(got.Summary) != counts(r.Summary) {
		t.Fatal("peer did not merge")
	}
	cached.Edit = &ProjectEdit{Action: "split", ID: id}
	buildReport(peer, b, cached)
	buildReport(peer, b, q)
	got = buildReport(db, a, q)
	if len(got.Ranking) != 2 || !got.Catalog[0].Pending {
		t.Fatal("split did not propagate")
	}
	save(t, files[0], string(raw))
	got = buildReport(peer, b, q)
	if !strings.Contains(got.Status, "映射异常") || got.Summary.Total != 200 {
		t.Fatal("rollback")
	}
	save(t, files[0], "broken")
	got = buildReport(peer, b, q)
	if !strings.Contains(got.Status, "映射异常") || len(got.Ranking) != 2 || !got.Catalog[0].Pending {
		t.Fatal("fallback")
	}
	save(t, files[0], string(published))
	cached.Edit = &ProjectEdit{Action: "name", ID: id, Name: "/private/path"}
	if buildReport(db, a, cached).Error == "" {
		t.Fatal("path accepted")
	}
	cached.Edit = &ProjectEdit{Action: "name", ID: id, Name: "工程甲"}
	buildReport(db, a, cached)
	buildReport(db, a, q)
	got = buildReport(peer, b, q)
	if got.Catalog[0].Pending || !strings.Contains(got.Summary.ProjectsText, "工程甲") {
		t.Fatal("rename")
	}
	cached.Edit = &ProjectEdit{Action: "hide", ID: id}
	buildReport(db, a, cached)
	buildReport(db, a, q)
	got = buildReport(peer, b, q)
	if strings.Contains(got.Summary.ProjectsText, "工程甲") || got.Summary.Total != 200 {
		t.Fatal("hidden name")
	}
	cached.Edit = &ProjectEdit{Action: "show", ID: id}
	buildReport(db, a, cached)
	buildReport(db, a, q)
	if !strings.Contains(buildReport(peer, b, q).Summary.ProjectsText, "工程甲") {
		t.Fatal("resume")
	}
}
func TestProjectTable(t *testing.T) {
	q := full()
	q.Group = "项目排行"
	var rows []DeviceEvent
	for i, name := range []string{"demo", "demo", "demo", "未分类", "多项目待确认", "项目 0e479766"} {
		rows = append(rows, DeviceEvent{OS: []string{"macOS", "Windows", "", "macOS", "Windows", "Windows"}[i], Event: Event{At: 1798732799000, Project: name, Thread: digest("thread"), Turn: digest("turn"), Usage: Tokens{Total: 100, Input: 80, Output: 20}}})
	}
	var r Report
	q.Start = "2026-01-01"
	summarize(&r, rows, q)
	if r.Summary.Total != 600 || r.Assigned != 300 || r.Summary.Mac != 200 || r.Summary.Windows != 300 || r.Summary.Unassigned != 100 || len(r.Ranking) != 1 || r.Ranking[0].Share != 50 || len(r.ProjectBuckets) != 1 || r.ProjectBuckets[0].Total != 300 || len(r.Projects) != 2 || r.Projects[1] != "未分类" {
		t.Fatal("breakdown")
	}
	q.Project = "未分类"
	var filtered Report
	summarize(&filtered, rows, q)
	if filtered.Summary.Total != 300 || filtered.Summary.Mac != 100 || filtered.Summary.Windows != 200 || filtered.Assigned != 0 || filtered.Summary.Projects != 0 || len(filtered.Ranking) != 0 || rows[5].Project != "项目 0e479766" {
		t.Fatal("unclassified filter")
	}
}

func TestCatalogIntegrityAndDedup(t *testing.T) {
	root, db := fixture(t)
	load(t, db, root)
	a, b := strings.Repeat("A", 26), strings.Repeat("B", 26)
	left, right := a+":"+digest("first"), b+":"+digest("second")
	key, space := digest("key"), digest("space")
	doc := ProjectDoc{map[string]ProjectEntry{left: {Name: "Example", OS: "macOS"}}, map[string]Decision{}}
	if _, ok := exchangeDoc(db, root, key, space, a, &doc); !ok {
		t.Fatal("publish")
	}
	raw, err := os.ReadFile(filepath.Join(root, a+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, b+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := exchangeDoc(db, root, key, space, b, nil); ok {
		t.Fatal("device swap")
	}
	if _, ok := exchangeDoc(db, root, key, digest("other"), a, nil); ok {
		t.Fatal("space swap")
	}
	c := catalog{space, a, doc}
	c.Entries[right] = ProjectEntry{Name: "Example", OS: "Windows"}
	rows := []DeviceEvent{{Event: Event{Usage: Tokens{Total: 100}}, Member: left, Also: []string{right}, Device: "设备待确认"}}
	c.resolve(rows)
	if rows[0].Project != "多项目待确认" {
		t.Fatal("ambiguous")
	}
	if err = c.edit(db, ProjectEdit{Action: "merge", ID: right, Target: left}); err != nil {
		t.Fatal(err)
	}
	p, _ := prefs(db, c)
	c.overlay(p)
	c.resolve(rows)
	if rows[0].Project != "Example" || rows[0].OS != "" {
		t.Fatal("resolved duplicate")
	}
}

func TestMissingProjectNameRecovers(t *testing.T) {
	id := strings.Repeat("B", 26) + ":" + digest("remote")
	c := catalog{ProjectDoc: ProjectDoc{Entries: map[string]ProjectEntry{id: {OS: "Windows"}}}}
	rows := []DeviceEvent{{Member: id, Event: Event{Usage: Tokens{Total: 100}}}}
	items := c.resolve(rows)
	if len(items) != 1 || rows[0].Project != "未分类" {
		t.Fatal("missing project name")
	}
	c.Entries[id] = ProjectEntry{OS: "Windows", Name: "demo"}
	c.resolve(rows)
	if rows[0].Project != "demo" || rows[0].Usage.Total != 100 {
		t.Fatal("project name recovery")
	}
}
