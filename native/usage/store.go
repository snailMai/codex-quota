package main

import (
	"bytes"
	"crypto/rand"
	"encoding/gob"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (db *database) load(key string, target any) error {
	data, err := db.query("SELECT body FROM cache WHERE key='"+digest(key)+"'", nil)
	if err != nil || data == nil {
		return err
	}
	return gob.NewDecoder(bytes.NewReader(data)).Decode(target)
}
func (db *database) save(key string, item any) error {
	var buffer bytes.Buffer
	if err := gob.NewEncoder(&buffer).Encode(item); err != nil {
		return err
	}
	_, err := db.query("INSERT OR REPLACE INTO cache VALUES('"+digest(key)+"',?)", buffer.Bytes())
	return err
}

type Dataset struct {
	root                                           string
	evidence                                       map[string]*threadProof
	problems                                       []string
	Observations                                   []Observation
	Updated                                        string
	View                                           *viewCache
	Device                                         string
	Rows                                           []Local
	Accounts                                       []string
	Files, Changed, Bad, Skipped, Unknown, Partial int
}

func readLogs(db *database, root string) (Dataset, error) {
	d := Dataset{root: root, evidence: map[string]*threadProof{}}
	if _, err := db.query("CREATE TABLE IF NOT EXISTS cache(key TEXT PRIMARY KEY, body BLOB NOT NULL)", nil); err != nil {
		return d, err
	}
	if _, err := db.query("BEGIN IMMEDIATE", nil); err != nil {
		return d, err
	}
	defer db.query("ROLLBACK", nil)
	if err := db.load("device", &d.Device); err != nil {
		return d, err
	}
	if d.Device == "" {
		d.Device = rand.Text()
		if err := db.save("device", d.Device); err != nil {
			return d, err
		}
	}
	accounts := map[string]bool{}
	for _, folder := range []string{"sessions", "archived_sessions"} {
		dir := filepath.Join(root, folder)
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, problem error) error {
			if problem != nil {
				d.problems = append(d.problems, issue("目录不可读", digest(path)))
				if !os.IsNotExist(problem) || folder == "sessions" {
					d.Bad++
				}
				return nil
			}
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() || (!strings.HasSuffix(path, ".jsonl") && !strings.HasSuffix(path, ".jsonl.zst")) {
				return nil
			}
			d.Files++
			var state State
			key := "usage-projects-v2:" + path
			if err := db.load(key, &state); err != nil {
				return err
			}
			next, changed, err := scan(path, state)
			if err != nil {
				d.Bad++
			} else if changed {
				if err := db.save(key, next); err != nil {
					return err
				}
				d.Changed++
			}
			if err != nil || next.Invalid > 0 || strings.HasSuffix(path, ".jsonl") && next.Offset < next.Size {
				d.problems = append(d.problems, issue("文件异常", digest(path)))
			}
			d.collect(next, path, err != nil)
			if next.Invalid > 0 {
				d.Bad++
			}
			if strings.HasSuffix(path, ".jsonl") && next.Offset < next.Size {
				d.Partial++
			}
			d.Skipped += next.Skipped + next.Invalid
			for _, r := range next.Rows {
				if r.Account == "" {
					d.Unknown++
				} else {
					accounts[r.Account] = true
				}
			}
			for _, r := range next.Rows {
				r.Hint = next.Hints[r.Thread+r.Turn]
				d.Rows = append(d.Rows, r)
			}
			d.Observations = append(d.Observations, next.Observations...)
			for _, o := range next.Observations {
				accounts[o.Account] = true
			}
			return nil
		})
		if err != nil {
			return d, err
		}
	}
	for a := range accounts {
		d.Accounts = append(d.Accounts, a)
	}
	sort.Strings(d.Accounts)
	d.Updated = clock(time.Now().UnixMilli())
	_, err := db.query("COMMIT", nil)
	return d, err
}

type Checked struct {
	Issues          []string
	Rows            []Local
	Legacy          int64
	Gaps, Conflicts int
}

func reconcile(rows []Local, account string) Checked {
	var out Checked
	unique := map[string]Local{}
	conflicts := map[string]bool{}
	present := map[string]bool{}
	for _, r := range rows {
		if r.Account != account {
			continue
		}
		if !r.Legacy {
			present[r.Thread+r.Turn] = true
		}
		if old, ok := unique[r.ID]; ok {
			if old.Usage != r.Usage || old.Thread != r.Thread || old.Turn != r.Turn || old.At != r.At || old.End != r.End {
				conflicts[r.ID] = true
			}
			continue
		}
		unique[r.ID] = r
	}
	out.Conflicts = len(conflicts)
	for id := range conflicts {
		out.Issues = append(out.Issues, issue("响应冲突", id))
	}
	groups := map[string][]Local{}
	for id, r := range unique {
		if conflicts[id] {
			continue
		}
		key := r.Thread + r.Turn
		if r.Legacy {
			if !present[key] {
				out.Legacy += r.Usage.Total
			}
			continue
		}
		groups[key] = append(groups[key], r)
	}
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool { return g[i].End < g[j].End })
		var sum int64
		valid := true
		for _, r := range g {
			sum += r.Usage.Total
			if sum != r.End {
				valid = false
				break
			}
		}
		if !valid {
			out.Gaps++
			out.Issues = append(out.Issues, issue("回合断点", g[0].Thread+g[0].Turn))
			continue
		}
		out.Rows = append(out.Rows, g...)
	}
	sort.Slice(out.Rows, func(i, j int) bool { return out.Rows[i].ID < out.Rows[j].ID })
	return out
}

func usageDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" && filepath.Separator == '\\' {
		dir = local
	}
	return filepath.Join(dir, "Codex Quota", "Usage"), nil
}
func localDB() (*database, error) {
	dir, err := usageDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("无法创建本机缓存目录")
	}
	return openDB(filepath.Join(dir, "usage.sqlite"))
}
