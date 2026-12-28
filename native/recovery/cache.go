package main

import (
	"path/filepath"
	"slices"
	"strings"
)

// Derive exact cache keys in memory. Never stat, enumerate or open history files.
func candidates(path, root string) []string {
	p := strings.ReplaceAll(path, "\\", "/")
	p = strings.TrimPrefix(p, "//?/")
	if strings.HasPrefix(p, "UNC/") {
		p = "//" + p[4:]
	}
	var paths []string
	for _, dir := range []string{"sessions", "archived_sessions"} {
		if n := strings.LastIndex(strings.ToLower(p), "/"+dir+"/"); n >= 0 {
			tail := p[n+len(dir)+2:]
			paths = append(paths, filepath.Join(root, dir, filepath.FromSlash(tail)))
			break
		}
	}
	paths = append(paths, filepath.FromSlash(p), path)
	var keys []string
	used := map[string]bool{}
	for _, name := range paths {
		base := strings.TrimSuffix(name, ".zst")
		for _, candidate := range []string{base, base + ".zst"} {
			if !used[candidate] {
				keys = append(keys, candidate)
				used[candidate] = true
			}
		}
	}
	return keys
}

// A stale compressed copy is redundant only when all its rows are a prefix.
func prefer(a, b State) (State, bool) {
	if len(a.Rows) < len(b.Rows) {
		a, b = b, a
	}
	if a.Account != b.Account || a.Thread != b.Thread || !slices.Equal(a.Rows[:len(b.Rows)], b.Rows) {
		return State{}, false
	}
	a.Uncertain = a.Uncertain || b.Uncertain
	a.Inherited = a.Inherited || b.Inherited
	a.Invalid = max(a.Invalid, b.Invalid)
	return a, true
}

func cached(meta, db *database, root string, s Stats, flags map[string][]string) (string, []entry) {
	data := string(read(meta, "select group_concat(hex(id)||':'||hex(rollout_path)||':'||hex(creator_account_id),';') from threads"))
	if data == "" {
		panic("No thread metadata")
	}
	accounts := map[string]bool{}
	var rows []entry
	for _, line := range strings.Split(data, ";") {
		f := strings.Split(line, ":")
		th, path := hash(unhex(f[0])), unhex(f[1])
		if f[2] != "" {
			accounts[hash(unhex(f[2]))] = true
		}
		var st State
		matches := 0
		empty := false
		for _, name := range candidates(path, root) {
			var tmp State
			if !load(db, "usage-projects-v2:"+name, &tmp) {
				continue
			}
			if tmp.Thread != th {
				flags["threadMismatch"] = append(flags["threadMismatch"], th)
				s.add("threadMismatch", 0)
				if len(tmp.Rows) == 0 {
					empty = true
				} else {
					flags["ambiguous"] = append(flags["ambiguous"], th)
					s.add("ambiguous", 0)
				}
				continue
			}
			if matches == 1 {
				var ok bool
				st, ok = prefer(st, tmp)
				if !ok {
					matches = 2
					break
				}
				s.add("redundantKey", 0)
			} else {
				st = tmp
				matches = 1
			}
		}
		if matches == 0 {
			if empty {
				flags["emptyState"] = append(flags["emptyState"], th)
				s.add("emptyState", 0)
			} else {
				flags["missing"] = append(flags["missing"], th)
				s.add("missing", 0)
			}
			continue
		}
		if matches > 1 {
			flags["ambiguous"] = append(flags["ambiguous"], th)
			s.add("ambiguous", 0)
			continue
		}
		s.add("matched", 0)
		if st.Account != "" {
			accounts[st.Account] = true
		}
		risk := ""
		if st.Uncertain || st.Invalid != 0 {
			risk = "uncertain"
		}
		if st.Inherited {
			risk = "inherited"
		}
		for _, r := range st.Rows {
			if r.Account != "" {
				accounts[r.Account] = true
			}
			if r.Thread != th {
				flags["ambiguous"] = append(flags["ambiguous"], th)
				s.add("ambiguous", 0)
				continue
			}
			rows = append(rows, entry{r, risk})
		}
	}
	if len(accounts) != 1 {
		panic("Single account not established")
	}
	for a := range accounts {
		return a, rows
	}
	panic("No account")
}
