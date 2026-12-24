package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func toolLine(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]string{"type": "custom_tool_call", "name": "exec", "input": text}})
	return string(b) + "\n"
}

func projectLog(root string) string {
	path, _ := json.Marshal(root)
	return meta + strings.Replace(contextLine, `"private-path"`, string(path), 1)
}

func TestProjectIncremental(t *testing.T) {
	root, db := fixture(t)
	for _, name := range []string{"app", "notes"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
		save(t, filepath.Join(root, name, "AGENTS.md"), "")
	}
	path := filepath.Join(root, "sessions", "test.jsonl")
	log := projectLog(root) + record("r1", before, 100)
	save(t, path, log)
	d := load(t, db, root)
	q := full()
	q.Group = "项目"
	baseline := buildReport(db, d, q)
	if baseline.Ranking[0].Name != "未分类" {
		t.Fatal("no evidence")
	}
	log += toolLine(`await tools.exec_command({cmd:"test",workdir:"app"})`)
	save(t, path, log)
	d = load(t, db, root)
	r := buildReport(db, d, q)
	if r.Ranking[0].Name != "app" || r.ProjectStats["工具路径推断"] != 100 || counts(baseline.Summary) != counts(r.Summary) {
		t.Fatal(r)
	}
	if load(t, db, root).Changed != 0 {
		t.Fatal("replay")
	}
	save(t, path, log+toolLine("tools.apply_patch(\n*** Update File: notes/a.txt\n)"))
	d = load(t, db, root)
	r = buildReport(db, d, q)
	if r.Ranking[0].Name != "多项目待确认" || counts(baseline.Summary) != counts(r.Summary) {
		t.Fatal("ambiguous")
	}
	row := d.Rows[0]
	q.Aliases = map[string]string{row.Root: "folder", sessionRule(row): "session", turnRule(row): "turn"}
	for _, pair := range [][2]string{{"turn", turnRule(row)}, {"session", sessionRule(row)}, {"folder", row.Root}, {"多项目待确认", ""}} {
		got := buildReport(db, d, q)
		if got.Ranking[0].Name != pair[0] || counts(got.Summary) != counts(r.Summary) {
			t.Fatal(pair)
		}
		delete(q.Aliases, pair[1])
	}
}

func TestProjectPaths(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	save(t, filepath.Join(outside, "AGENTS.md"), "")
	s := State{Thread: "a", Turn: "b", Context: Context{Project: "未分类"}, cwd: localPath(root)}
	s.hint(outside)
	s.hint("../other")
	s.hint(`\\server\repo`)
	if len(s.Hints) != 0 {
		t.Fatal("escaped workspace")
	}
	child := filepath.Join(root, "folder with space")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	save(t, filepath.Join(child, "package.json"), "{}")
	args, _ := json.Marshal(map[string]string{"workdir": child})
	call, _ := json.Marshal(map[string]string{"type": "function_call", "name": "exec_command", "arguments": string(args)})
	s.tool(call)
	if s.Hints["ab"].Name != "folder with space" {
		t.Fatal("structured workdir")
	}
}

func TestProjectSharedRepo(t *testing.T) {
	a, adb := fixture(t)
	b, bdb := fixture(t)
	prepare := func(dir, name, url string) {
		repo := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		save(t, filepath.Join(repo, ".git", "config"), "[remote \"origin\"]\n url = "+url+"\n")
		save(t, filepath.Join(dir, "sessions", "log.jsonl"), projectLog(repo)+record(name, before, 100))
	}
	prepare(a, "first", "git@github.com:Example/Quota.git")
	prepare(b, "other", "https://github.com/example/quota")
	q := full()
	q.Group = "项目"
	q.Sync = true
	q.Directory = t.TempDir()
	q.Secret = strings.Repeat("e", 64)
	left, right := load(t, adb, a), load(t, bdb, b)
	if left.Rows[0].Repo == "" || left.Rows[0].Repo != right.Rows[0].Repo {
		t.Fatal("repo id")
	}
	buildReport(adb, left, q)
	for _, r := range []Report{buildReport(bdb, right, q), buildReport(adb, left, q)} {
		if len(r.Ranking) != 1 || r.Summary.Total != 200 || r.Summary.Responses != 2 {
			t.Fatal(r.Ranking)
		}
	}
	files, _ := filepath.Glob(filepath.Join(q.Directory, "v1", "*", "devices", "*", "*", "*", "*.json"))
	if len(files) != 2 {
		t.Fatal("shards")
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{a, b, "github.com", "Example/Quota", left.Rows[0].Repo, "first", "other"} {
			if strings.Contains(string(data), v) {
				t.Fatal("private path or label leaked")
			}
		}
	}
}

func TestProjectAliasFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	dir, err := usageDir()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "aliases.json")
	save(t, file, "\ufeff{\"a\":\"两端\"}")
	rules, err := aliasFile()
	if err != nil || rules["a"] != "两端" {
		t.Fatal(err)
	}
	save(t, file, "{")
	if _, err = aliasFile(); err == nil {
		t.Fatal("malformed settings")
	}
}

func TestProjectWindowsDrive(t *testing.T) {
	for _, p := range []string{`\\?\UNC\host\data`, `\\host\data`, `\\.\device`, `C:\work`} {
		if windowsDrive(p) != p {
			t.Fatal("invalid conversion")
		}
	}
	if windowsDrive(`\\?\C:\work`) != `C:\work` {
		t.Fatal("drive prefix")
	}
}
