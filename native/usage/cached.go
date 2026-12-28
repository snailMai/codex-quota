package main

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Cache-only requests resolve checkpoint keys from SQLite. No session directory
// traversal, file probing, log reader or fallback rebuild is allowed here.
func checkpointNames(root, path string) []string {
	p := strings.TrimPrefix(strings.ReplaceAll(path, "\\", "/"), "//?/")
	if strings.HasPrefix(p, "UNC/") {
		p = "//" + p[4:]
	}
	paths := []string{path, filepath.FromSlash(p)}
	for _, dir := range []string{"sessions", "archived_sessions"} {
		if i := strings.LastIndex(strings.ToLower(p), "/"+dir+"/"); i >= 0 {
			paths = append(paths, filepath.Join(root, dir, filepath.FromSlash(p[i+len(dir)+2:])))
		}
	}
	name := strings.TrimSuffix(filepath.Base(filepath.FromSlash(p)), ".zst")
	if strings.HasPrefix(name, "rollout-") && len(name) > 18 {
		if dt, e := time.Parse("2006-01-02", name[8:18]); e == nil {
			paths = append(paths, filepath.Join(root, "sessions", dt.Format("2006/01/02"), name), filepath.Join(root, "archived_sessions", name))
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, v := range paths {
		base := strings.TrimSuffix(v, ".zst")
		for _, n := range []string{base, base + ".zst"} {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}
func readCheckpoints(db *database, root string) (Dataset, error) {
	d := Dataset{root: root, evidence: map[string]*threadProof{}, Updated: clock(time.Now().UnixMilli())}
	meta, e := readOnlyDB(filepath.Join(root, "state_5.sqlite"))
	if e != nil {
		return d, e
	}
	defer meta.close()
	b, e := meta.query("select group_concat(hex(id)||':'||hex(rollout_path),';') from threads", nil)
	if e != nil || len(b) == 0 {
		return d, errors.New("线程索引不可用")
	}
	if _, e = db.query("BEGIN", nil); e != nil {
		return d, e
	}
	defer db.query("ROLLBACK", nil)
	if db.load("device", &d.Device) != nil || !devicePattern.MatchString(d.Device) {
		return d, errors.New("设备缓存不可用")
	}
	accounts := map[string]bool{}
	for _, pair := range strings.Split(string(b), ";") {
		f := strings.Split(pair, ":")
		if len(f) != 2 {
			return d, errors.New("索引异常")
		}
		id, _ := hex.DecodeString(f[0])
		raw, _ := hex.DecodeString(f[1])
		th := digest(string(id))
		var chosen State
		var path string
		for _, name := range checkpointNames(root, string(raw)) {
			var v State
			if err := db.load("usage-projects-v2:"+name, &v); err != nil {
				return d, err
			}
			if v.Thread != th {
				if len(v.Rows) > 0 {
					d.Bad++
					d.problems = append(d.problems, issue("缓存线程冲突", th))
				}
				continue
			}
			if path != "" {
				a, z := chosen.Rows, v.Rows
				if len(a) > len(z) {
					a, z = z, a
				}
				for j := range a {
					if !sameRecord(a[j], z[j]) || a[j].Legacy != z[j].Legacy {
						return d, errors.New("缓存副本冲突")
					}
				}
				if v.Account != chosen.Account || v.Inherited != chosen.Inherited {
					return d, errors.New("缓存归属冲突")
				}
				v.Uncertain = v.Uncertain || chosen.Uncertain
				v.Invalid = max(v.Invalid, chosen.Invalid)
				if len(chosen.Rows) >= len(v.Rows) {
					chosen.Uncertain = v.Uncertain
					chosen.Invalid = v.Invalid
					continue
				}
			}
			chosen, path = v, name
		}
		if path == "" {
			d.problems = append(d.problems, issue("索引无缓存", th))
			continue
		}
		d.Files++
		if chosen.Invalid > 0 {
			d.Bad++
		}
		if strings.HasSuffix(path, ".jsonl") && chosen.Offset < chosen.Size {
			d.Partial++
		}
		d.collect(chosen, path, false)
		for _, row := range chosen.Rows {
			if row.Thread != th {
				return d, errors.New("线程标识不一致")
			}
			if row.Account != "" {
				accounts[row.Account] = true
			} else {
				d.Unknown++
			}
			row.Hint = chosen.Hints[row.Thread+row.Turn]
			d.Rows = append(d.Rows, row)
		}
	}
	for a := range accounts {
		d.Accounts = append(d.Accounts, a)
	}
	sort.Strings(d.Accounts)
	return d, nil
}
