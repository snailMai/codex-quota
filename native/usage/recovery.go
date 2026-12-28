package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Raw cache rows are never assigned an account. Only copies enter the derived view.
type threadProof struct {
	paths             []string
	unsafe, uncertain bool
}

func (d *Dataset) collect(st State, path string, failed bool) {
	if st.Thread == "" {
		return
	}
	p := d.evidence[st.Thread]
	if p == nil {
		p = &threadProof{}
		d.evidence[st.Thread] = p
	}
	p.paths = append(p.paths, path)
	p.unsafe = p.unsafe || failed || st.Inherited || st.Invalid != 0 || strings.HasSuffix(path, ".jsonl") && st.Offset < st.Size
	p.uncertain = p.uncertain || st.Uncertain
	for _, r := range st.Rows {
		if r.Thread != st.Thread {
			p.unsafe = true
		}
	}
}
func issue(kind, id string) string { return kind + " · " + digest("audit-v1:" + id)[:20] }
func allowedTier(tier, platform string) bool {
	return tier == "strict" || tier == "estimate" || tier == "pending" && platform == "Windows"
}

const cutoffLayout = "2006-01-02 15:04:05.000"

func historySetting(db *database, d Dataset, account string, set *string) (string, error) {
	if set != nil && *set == "" && account != "" {
		return "", db.save("single-account-until:"+account, "")
	}
	if account == "" || len(d.Accounts) != 1 || d.Accounts[0] != account {
		if set != nil {
			return "", errors.New("仅支持已确认的单一账号")
		}
		return "", nil
	}
	k := "single-account-until:" + account
	var until string
	if set != nil {
		until = *set
	} else if err := db.load(k, &until); err != nil {
		return "", err
	}
	if until != "" {
		stamp, err := time.ParseInLocation(cutoffLayout, until, shanghai)
		if err != nil || stamp.After(time.Now()) || stamp.UnixMilli() <= 0 {
			return "", errors.New("请填写有效的北京时间截止点（精确到毫秒）")
		}
	}
	if set != nil {
		return until, db.save(k, until)
	}
	return until, nil
}

// Missing cache identities come from the thread index, never from exported paths.
func (d Dataset) historyIndex(account string, until int64) (map[string]bool, []string, error) {
	meta, err := readOnlyDB(filepath.Join(d.root, "state_5.sqlite"))
	if err != nil {
		return nil, nil, err
	}
	defer meta.close()
	b, err := meta.query("SELECT group_concat(hex(id)||':'||hex(creator_account_id)||':'||CASE WHEN attached_thread_parent_id IS NOT NULL OR id IN (SELECT child_thread_id FROM thread_spawn_edges) THEN '1' ELSE '0' END||':'||CASE WHEN created_at <= "+strconv.FormatInt(until/1000, 10)+" THEN '1' ELSE '0' END,';') FROM threads", nil)
	if err != nil || len(b) == 0 {
		return nil, nil, errors.New("线程索引不可用")
	}
	index := map[string]bool{}
	var anomalies []string
	found := false
	for _, line := range strings.Split(string(b), ";") {
		f := strings.Split(line, ":")
		if len(f) != 4 {
			return nil, nil, errors.New("线程索引异常")
		}
		raw, _ := hex.DecodeString(f[0])
		id := digest(string(raw))
		if f[1] != "" {
			a, _ := hex.DecodeString(f[1])
			if digest(string(a)) != account {
				return nil, nil, errors.New("多账号历史，暂停恢复")
			}
			found = true
		}
		if d.evidence[id] == nil {
			reason := "缓存缺失"
			if f[3] == "0" {
				reason = "截止后缺失"
			}
			anomalies = append(anomalies, issue(reason, id))
		}
		index[id] = f[2] == "0" && f[3] == "1"
	}
	if !found {
		return nil, nil, errors.New("未确认历史账号")
	}
	return index, anomalies, nil
}
func sumUsage(a, b Tokens) Tokens {
	return Tokens{Total: a.Total + b.Total, Input: a.Input + b.Input, Output: a.Output + b.Output, Cached: a.Cached + b.Cached, Write: a.Write + b.Write, Reason: a.Reason + b.Reason}
}
func sameRecord(a, b Local) bool {
	return a.ID == b.ID && a.At == b.At && a.Usage == b.Usage && a.Thread == b.Thread && a.Turn == b.Turn && a.End == b.End && a.Account == b.Account
}
func priorRows(db *database, p *threadProof, thread string) map[string]Local {
	out := map[string]Local{}
	paths := map[string]bool{}
	for _, path := range p.paths {
		base := strings.TrimSuffix(path, ".zst")
		for _, v := range []string{base, base + ".zst"} {
			if paths[v] {
				continue
			}
			paths[v] = true
			var old State
			if db.load("usage-v1:"+v, &old) != nil || old.Thread != thread || old.Inherited {
				continue
			}
			for _, r := range old.Rows {
				if r.Legacy || r.Thread != thread {
					continue
				}
				if a, ok := out[r.ID]; ok && !sameRecord(a, r) {
					out[r.ID] = Local{}
				} else {
					out[r.ID] = r
				}
			}
		}
	}
	return out
}
func (d Dataset) candidates(db *database, index map[string]bool, until int64, platform string) ([]Local, []string) {
	known := map[string]bool{}
	seen := map[string]Local{}
	groups := map[string][]Local{}
	bad := map[string]string{}
	legacy := map[string]Tokens{}
	copies := map[Event]int{}
	shape := func(r Local) Event { return Event{Usage: r.Usage, At: r.At} }
	for _, r := range d.Rows {
		k := r.Thread + r.Turn
		if !r.Legacy && r.Account != "" {
			known[r.ID] = true
			bad[k] = "已归属回合"
			copies[shape(r)]++
			continue
		}
		if r.Account != "" {
			continue
		}
		if a, ok := seen[r.ID]; ok {
			if !sameRecord(a, r) || a.Legacy != r.Legacy {
				bad[k] = "响应冲突"
				bad[a.Thread+a.Turn] = "响应冲突"
			}
			continue
		}
		seen[r.ID] = r
		if r.Legacy {
			legacy[k] = sumUsage(legacy[k], r.Usage)
			continue
		}
		groups[k] = append(groups[k], r)
		copies[shape(r)]++
	}
	prior := map[string]map[string]Local{}
	var out []Local
	var issues []string
	for k, g := range groups {
		th := g[0].Thread
		p := d.evidence[th]
		if p == nil || p.unsafe || !index[th] {
			issues = append(issues, issue("线程暂缓", k))
			continue
		}
		var sum Tokens
		var at int64
		matched := true
		for _, r := range g {
			sum = sumUsage(sum, r.Usage)
			if !idPattern.MatchString(r.Thread) || !idPattern.MatchString(r.ID) || !idPattern.MatchString(r.Turn) || !r.Usage.valid() || r.End != sum.Total || r.At <= 0 || r.At < at || known[r.ID] || copies[shape(r)] != 1 {
				bad[k] = "回合异常"
			}
			if r.At > until {
				bad[k] = "超过截止点"
			}
			at = r.At
			if p.uncertain {
				if prior[th] == nil {
					prior[th] = priorRows(db, p, th)
				}
				if v, ok := prior[th][r.ID]; !ok {
					matched = false
				} else if !sameRecord(v, r) {
					bad[k] = "旧缓存冲突"
				}
			}
		}
		tier := "strict"
		if p.uncertain {
			if prev, ok := legacy[k]; ok {
				if prev != sum {
					bad[k] = "累计不符"
				} else if platform == "Windows" {
					tier = "pending"
				}
			} else if matched {
				tier = "estimate"
			} else {
				bad[k] = "证据不足"
			}
		}
		if reason := bad[k]; reason != "" {
			issues = append(issues, issue(reason, k))
			continue
		}
		for _, r := range g {
			r.Tier = tier
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, issues
}

// The checksum ignores labels and display order but detects changed metering.
func responseDigest(rows []DeviceEvent) string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		b, _ := json.Marshal([]any{r.ID, r.Thread, r.Turn, r.At, r.Usage})
		ids = append(ids, digest(string(b)))
	}
	sort.Strings(ids)
	return digest("response-set-v1:" + strings.Join(ids, ""))
}
