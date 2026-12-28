package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

type Shard struct {
	Schema                 int
	Space, Device, OS, Day string
	Revision, Updated      int64
	Events                 []Event
	Signature              string
}
type DeviceEvent struct {
	Event
	Device, OS, Member string
	Also               []string
}
type SyncResult struct {
	// Keep Rows compatible with earlier readers and offline baselines.
	RecoveredRows []DeviceEvent
	HistoryUntil  string
	Issues        []string
	HistoryStatus string
	Catalog       catalog
	Updated       string
	Rows          []DeviceEvent
	Status        string
	Devices       map[string]string
}

func sign(key, value string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(value))
	return hex.EncodeToString(m.Sum(nil))
}
func (s Shard) signature(key string) string {
	s.Signature = ""
	b, _ := json.Marshal(s)
	return sign(key, string(b))
}
func dateAt(ms int64) string { return time.UnixMilli(ms).In(shanghai).Format("2006-01-02") }

var idPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var devicePattern = regexp.MustCompile("^[A-Z2-7]{26}$")

func (s Shard) valid(key, space, device, day string) bool {
	return s.validate(key, space, device, day, false)
}
func (s Shard) validate(key, space, device, day string, recovery bool) bool {
	if !devicePattern.MatchString(device) || s.Schema != 1 || s.Space != space || s.Device != device || s.Day != day || s.Revision < 1 || s.Updated <= 0 || len(s.Events) > 100000 ||
		(s.OS != "Windows" && s.OS != "macOS") || !hmac.Equal([]byte(s.signature(key)), []byte(s.Signature)) {
		return false
	}
	for _, e := range s.Events {
		if (!recovery && e.Tier != "") || (recovery && !allowedTier(e.Tier, s.OS)) {
			return false
		}
		if e.At <= 0 || !idPattern.MatchString(e.ID) || !idPattern.MatchString(e.Thread) || !idPattern.MatchString(e.Turn) || !idPattern.MatchString(e.Project) ||
			!e.Usage.valid() || dateAt(e.At) != day || safeLabel(e.Model) != e.Model || safeLabel(e.Effort) != e.Effort {
			return false
		}
		switch e.Source {
		case "用户线程", "子 Agent", "系统审核", "自动化", "未知":
		default:
			return false
		}
	}
	return true
}

func readShard(path string) (Shard, error) {
	var s Shard
	stat, err := os.Lstat(path)
	if err != nil {
		return s, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > 64<<20 {
		return s, errors.New("分片文件异常")
	}
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	decoder := json.NewDecoder(io.LimitReader(f, 64<<20))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&s); err != nil {
		return s, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return s, errors.New("分片未完整写入")
	}
	return s, nil
}
func writeJSON(path string, s any) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".quota-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func secureDir(root string, parts ...string) (string, error) {
	for _, p := range parts {
		root = filepath.Join(root, p)
		if err := os.Mkdir(root, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("同步路径无效")
		}
	}
	return root, nil
}
func publish(db *database, dir string, s Shard, key string) error {
	folder, err := secureDir(dir, s.Device, s.Day[:4], s.Day[5:7])
	if err != nil {
		return err
	}
	path := filepath.Join(folder, s.Day+".json")
	last, err := readShard(path)
	var saved Shard
	dbkey := "sent:" + path
	if e := db.load(dbkey, &saved); e != nil {
		return e
	}
	if err == nil {
		if !last.valid(key, s.Space, s.Device, s.Day) || last.Revision == saved.Revision && saved.Signature != last.Signature {
			return errors.New("本机分片冲突")
		}
		old, _ := json.Marshal(last.Events)
		next, _ := json.Marshal(s.Events)
		if last.Revision >= saved.Revision && string(old) == string(next) {
			if last.Revision > saved.Revision {
				last.Events = nil
				return db.save(dbkey, last)
			}
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	// 同步盘可能只恢复了旧修订。不能用不完整的本地扫描覆盖已发布历史。
	existing := map[string]bool{}
	for _, e := range s.Events {
		existing[e.ID] = true
	}
	for _, e := range last.Events {
		if !existing[e.ID] {
			return errors.New("本机历史缺失")
		}
	}
	s.Revision = max(saved.Revision, last.Revision) + 1
	s.Updated = time.Now().UnixMilli()
	s.Signature = s.signature(key)
	if err := writeJSON(path, s); err != nil {
		return err
	}
	s.Events = nil
	return db.save(dbkey, s)
}

func projectKey(r Local, device string) string {
	switch r.Rule {
	case "手动目录", "手动回合", "手动会话":
		return "alias:" + r.Project
	case "未分类":
		return device
	case "多项目待确认":
		return "multi"
	}
	if r.Repo != "" {
		return "repo:" + r.Repo
	}
	return device + r.Root
}

func syncUsage(db *database, d Dataset, checked Checked, q Query) SyncResult {
	result := SyncResult{HistoryUntil: q.until, Issues: append([]string(nil), d.problems...), Status: "同步已关闭", Devices: map[string]string{}}
	local := "Mac mini"
	if runtime.GOOS == "windows" {
		local = "Windows"
	}
	if q.Name != "" {
		local = q.Name
	}
	local += "（本机）"
	key := ""
	if q.Sync && q.Account != "" && idPattern.MatchString(q.Secret) {
		key = sign(q.Secret, "account:"+q.Account)
	}
	if key != "" {
		result.Catalog = catalog{sign(key, "space"), d.Device, ProjectDoc{map[string]ProjectEntry{}, map[string]Decision{}}}
	}
	var viewStamp string
	var historyStamp string
	peers := map[string]string{}
	platform := "macOS"
	if runtime.GOOS == "windows" {
		platform = "Windows"
	}
	aliases := map[string]string{}
	roots := map[string]string{}
	ambiguous := map[string]bool{}
	labels := map[string]string{}
	localRows := make([]Local, 0, len(checked.Rows))
	for _, raw := range checked.Rows {
		r, rule := assign(raw, q.Aliases)
		r.Rule = rule
		localRows = append(localRows, r)
		id := projectKey(r, d.Device)
		if label, ok := labels[id]; !ok || r.Project < label {
			labels[id] = r.Project
		}
		if prev, ok := roots[r.Project]; ok && prev != id {
			ambiguous[r.Project] = true
		}
		roots[r.Project] = id
	}
	days := map[string][]Event{}
	unique := map[string]DeviceEvent{}
	for _, r := range localRows {
		e := r.Event
		projectID := projectKey(r, d.Device)
		e.Project = labels[projectID]
		if ambiguous[e.Project] {
			e.Project += " · " + digest(projectID)[:8]
		}
		label := e.Project
		member := ""
		if key != "" {
			e.ID = sign(key, "response:"+e.ID)
			e.Thread = sign(key, "thread:"+e.Thread)
			e.Turn = sign(key, "turn:"+e.Turn)
			e.Project = sign(key, "project:"+projectID)
			aliases[e.Project] = label
			if r.Rule != "未分类" && r.Rule != "多项目待确认" {
				member = d.Device + ":" + e.Project
				method := r.Rule
				if strings.HasPrefix(projectID, "repo:") {
					method = "Git 仓库"
				}
				if strings.HasPrefix(projectID, "alias:") {
					method = "统一别名"
				}
				result.Catalog.Entries[member] = ProjectEntry{labels[projectID], platform, method, false}
			}
			day := dateAt(e.At)
			days[day] = append(days[day], e)
		}
		e.Project = label
		unique[e.ID] = DeviceEvent{Event: e, Device: local, OS: platform, Member: member}
	}
	if q.Sync {
		result.Status = "同步未完成，请选择已确认账号、目录和 64 位配对码"
	}
	root, err := os.Lstat(q.Directory)
	if key != "" && filepath.IsAbs(q.Directory) && err == nil && root.IsDir() && root.Mode()&os.ModeSymlink == 0 {
		space := sign(key, "space")
		dir, err := secureDir(q.Directory, "v1", space, "devices")
		if err == nil {
			failures := 0

			manifest := map[string]string{}
			if d.Bad == 0 && d.Partial == 0 && checked.Conflicts == 0 && checked.Gaps == 0 {
				for day, events := range days {
					s := Shard{Schema: 1, Space: space, Device: d.Device, OS: platform, Day: day, Events: events}
					if publish(db, dir, s, key) != nil {
						failures++
						continue
					}
					var saved Shard
					path := filepath.Join(dir, s.Device, day[:4], day[5:7], day+".json")
					if db.load("sent:"+path, &saved) != nil || saved.Signature == "" {
						failures++
						continue
					}
					manifest[day] = saved.Signature
				}
				if failures == 0 && publishManifest(dir, key, space, d.Device, manifest) != nil {
					failures++
				}
			} else {
				failures++
			}
			seen := map[string]string{}
			expected := map[string]string{}
			known := map[string]bool{}
			index := "inbound:" + dir
			if db.load(index, &known) != nil {
				failures++
			}
			err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, problem error) error {
				if problem != nil {
					failures++
					return nil
				}
				if entry.IsDir() {
					if entry.Name() == d.Device {
						return filepath.SkipDir
					}
					return nil
				}
				if !strings.HasSuffix(path, ".json") {
					return nil
				}
				rel, _ := filepath.Rel(dir, path)
				parts := strings.Split(filepath.ToSlash(rel), "/")
				if len(parts) == 2 && parts[1] == "device.json" && devicePattern.MatchString(parts[0]) {
					m, err := readManifest(path, key, space, parts[0])
					if err != nil {
						failures++
						return nil
					}
					for day, sig := range m.Days {
						expected[filepath.Join(dir, parts[0], day[:4], day[5:7], day+".json")] = sig
					}
					return nil
				}
				if len(parts) != 4 || !devicePattern.MatchString(parts[0]) {
					failures++
					return nil
				}
				day := strings.TrimSuffix(parts[3], ".json")
				if _, err := time.Parse("2006-01-02", day); err != nil || parts[1] != day[:4] || parts[2] != day[5:7] {
					failures++
					return nil
				}
				s, err := readShard(path)
				if err != nil || !s.valid(key, space, parts[0], day) {
					failures++
					return nil
				}
				var prev Shard
				if db.load("peer:"+path, &prev) != nil || s.Revision < prev.Revision || s.Revision == prev.Revision && prev.Signature != s.Signature {
					failures++
					return nil
				}
				if s.Revision > prev.Revision && db.save("peer:"+path, s) != nil {
					failures++
					return nil
				}
				known[path] = true
				seen[path] = s.Signature
				return nil
			})
			if err != nil || db.save(index, known) != nil {
				failures++
			}
			for path, sig := range expected {
				if seen[path] != sig {
					failures++
				}
			}
			conflicts := map[string]bool{}
			for path := range known {
				if seen[path] == "" || expected[path] == "" {
					failures++
				}
				var s Shard
				if db.load("peer:"+path, &s) != nil || !s.valid(key, space, s.Device, s.Day) {
					failures++
					continue
				}
				peers[s.Device] = s.OS
				name := s.OS + " · " + s.Device[:6]

				when := time.UnixMilli(s.Updated).In(shanghai).Format("2006-01-02 15:04")
				result.Devices[name] = max(when, result.Devices[name])
				multi, unclassified := sign(key, "project:multi"), sign(key, "project:"+s.Device)
				for _, e := range s.Events {
					member := s.Device + ":" + e.Project
					label := aliases[e.Project]
					if e.Project == multi || e.Project == unclassified {
						member = ""
					} else {
						result.Catalog.Entries[member] = ProjectEntry{OS: s.OS, Method: "对端标识"}
					}
					if e.Project == multi {
						label = "多项目待确认"
					}
					if e.Project == unclassified {
						label = "未分类"
					}
					if label == "" {
						label = "项目 " + e.Project[:8]
					}
					e.Project = label
					if old, ok := unique[e.ID]; ok {
						if old.At != e.At || old.Usage != e.Usage || old.Thread != e.Thread || old.Turn != e.Turn {
							conflicts[e.ID] = true
							continue
						}
						if old.Model != e.Model {
							old.Model = "未知"
						}
						if old.Effort != e.Effort {
							old.Effort = "未知"
						}
						if old.Source != e.Source {
							old.Source = "未知"
						}
						if old.Project != e.Project && old.Device != local {
							old.Project = "未分类"
						}
						if old.Device != name {
							old.Device = "设备待确认"
							old.OS = ""
							if old.Member != member {
								old.Also = append(old.Also, member)
								if old.Member == "" && member != "" {
									old.Member = member
									old.Also[len(old.Also)-1] = ""
								}
							}
							unique[e.ID] = old
						}
						continue
					}
					unique[e.ID] = DeviceEvent{Event: e, Device: name, OS: s.OS, Member: member}
				}
			}
			for id := range conflicts {
				result.Issues = append(result.Issues, issue("跨端冲突", id))
				delete(unique, id)
				failures++
			}
			result.Status = fmt.Sprintf("本地同步目录已读取 · %d 台对端", len(result.Devices))
			if q.until != "" && failures == 0 {
				historyStamp = result.recover(db, d, q, key, platform, local, unique, peers)
			} else if q.until != "" {
				result.HistoryStatus = "同步异常，暂停恢复"
			}
			if !result.Catalog.exchange(db, q.Directory, key, failures == 0) {
				result.Status += " · 项目映射异常，沿用缓存或代号"
			}
			if failures == 0 {
				meta, _ := json.Marshal([]any{manifest, seen, result.Catalog, result.Status, local, q.until, historyStamp, result.HistoryStatus, result.Issues})
				viewStamp = digest(string(meta))
			}
			if failures > 0 {
				result.Status = fmt.Sprintf("同步未完成 · %d 项异常", failures)
			}
		}
	} else if key != "" {
		result.Status = "同步目录不可用 · 仅本机"
	}
	if q.until != "" && result.HistoryStatus == "" && key == "" {
		result.recover(db, d, q, "", platform, local, unique, nil)
	}
	for _, r := range unique {
		if r.Tier != "" {
			result.RecoveredRows = append(result.RecoveredRows, r)
			continue
		}
		result.Rows = append(result.Rows, r)
	}
	sort.Slice(result.Rows, func(i, j int) bool {
		if result.Rows[i].At == result.Rows[j].At {
			return result.Rows[i].ID < result.Rows[j].ID
		}
		return result.Rows[i].At < result.Rows[j].At
	})
	if viewStamp != "" {
		result.Updated = d.Updated
		if saveView(db, q.Account, viewStamp, result) != nil {
			result.Status += " · 排行缓存写入失败"
		}
	}
	return result
}
