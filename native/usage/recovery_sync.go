package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// A different signature domain and directory keep v1 metering immutable.
// Commit the manifest last. A missing or mismatched day invalidates the whole layer.
func historyDays(db *database, dir, space, key, device, platform string, send map[string][]Event) ([]Event, error) {
	folder := filepath.Join(dir, device)
	if send != nil {
		if _, err := secureDir(dir, device); err != nil {
			return nil, err
		}
	} else if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		return nil, errors.New("恢复目录未就绪")
	}
	file := filepath.Join(folder, "device.json")
	stateKey := "history-manifest:" + file
	var prev Manifest
	if err := db.load(stateKey, &prev); err != nil {
		return nil, err
	}
	m, err := readIndex(file, key, space, device, true)
	if err != nil && (!os.IsNotExist(err) || send == nil || prev.Updated != 0) {
		return nil, err
	}
	if m.Updated < prev.Updated || m.Updated == prev.Updated && m.Signature != prev.Signature {
		return nil, errors.New("恢复清单回退")
	}
	if send != nil {
		next := Manifest{Schema: 1, Space: space, Device: device, Days: map[string]string{}, Updated: max(time.Now().UnixMilli(), m.Updated+1)}
		for day, events := range send {
			shard := Shard{Schema: 1, Space: space, Device: device, Day: day, OS: platform, Events: events, Revision: 1, Updated: events[0].At}
			shard.Signature = shard.signature(key)
			if !shard.validate(key, space, device, day, true) {
				return nil, errors.New("恢复分片无效")
			}
			next.Days[day] = shard.Signature
			path := filepath.Join(folder, day+".json")
			if old, e := readShard(path); e == nil && old.Signature == shard.Signature && old.validate(key, space, device, day, true) {
				continue
			}
			if err := writeJSON(path, shard); err != nil {
				return nil, err
			}
		}
		if m.Signature == "" || !maps.Equal(m.Days, next.Days) {
			next.Signature = next.signature(key)
			if err := writeJSON(file, next); err != nil {
				return nil, err
			}
			m = next
		}
	}
	var rows []Event
	if send == nil {
		for day, sig := range m.Days {
			sh, err := readShard(filepath.Join(folder, day+".json"))
			if err != nil || sh.Signature != sig || sh.OS != platform || !sh.validate(key, space, device, day, true) {
				return nil, errors.New("恢复分片不完整")
			}
			rows = append(rows, sh.Events...)
		}
	}
	if prev.Signature != m.Signature {
		if err := db.save(stateKey, m); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func (s *SyncResult) recover(db *database, d Dataset, q Query, key, platform, local string, base map[string]DeviceEvent, peers map[string]string) string {
	cutoff, err := time.ParseInLocation(cutoffLayout, q.until, shanghai)
	if err != nil {
		return ""
	}
	until := cutoff.UnixMilli()
	idx, issues, err := d.historyIndex(q.Account, until)
	if err != nil {
		s.HistoryStatus = "恢复暂停 · " + err.Error()
		return ""
	}
	s.Issues = append(s.Issues, issues...)
	rows, issues := d.candidates(db, idx, until, platform)
	s.Issues = append(s.Issues, issues...)
	var all []DeviceEvent
	days := map[string][]Event{}
	for _, raw := range rows {
		r, rule := assign(raw, q.Aliases)
		r.Rule = rule
		e := r.Event
		member := ""
		if key != "" {
			e.ID = sign(key, "response:"+e.ID)
			e.Thread = sign(key, "thread:"+e.Thread)
			e.Turn = sign(key, "turn:"+e.Turn)
			e.Project = sign(key, "project:"+projectKey(r, d.Device))
			if rule != "未分类" && rule != "多项目待确认" {
				member = d.Device + ":" + e.Project
				if _, ok := s.Catalog.Entries[member]; !ok {
					s.Catalog.Entries[member] = ProjectEntry{Name: r.Project, OS: platform, Method: rule}
				}
			}
			days[dateAt(e.At)] = append(days[dateAt(e.At)], e)
		}
		e.Project = r.Project
		all = append(all, DeviceEvent{Event: e, OS: platform, Device: local, Member: member})
	}
	s.HistoryStatus = "本机恢复"
	if key != "" {
		space := s.Catalog.Space
		signing := sign(key, "history-v1:"+q.until)
		dir, err := secureDir(q.Directory, "v1", space, "recovery", sign(signing, "period"))
		if err == nil {
			_, err = historyDays(db, dir, space, signing, d.Device, platform, days)
		}
		if err != nil {
			s.HistoryStatus = "历史分片发布失败"
			s.Issues = append(s.Issues, issue("发布失败", d.Device))
			return ""
		}
		ready := 0
		for id, osName := range peers {
			events, e := historyDays(db, dir, space, signing, id, osName, nil)
			if e != nil {
				s.Issues = append(s.Issues, issue("恢复清单待核对", id))
				continue
			}
			ready++
			for _, event := range events {
				if event.At > until {
					s.Issues = append(s.Issues, issue("截止异常", event.ID))
					return ""
				}
				member := ""
				if event.Project != sign(key, "project:multi") && event.Project != sign(key, "project:"+id) {
					member = id + ":" + event.Project
					if _, ok := s.Catalog.Entries[member]; !ok {
						s.Catalog.Entries[member] = ProjectEntry{OS: osName, Method: "对端标识"}
					}
				}
				event.Project = "未分类"
				all = append(all, DeviceEvent{Event: event, OS: osName, Device: osName + " · " + id[:6], Member: member})
			}
		}
		s.HistoryStatus = fmt.Sprintf("恢复分片 · 对端 %d/%d", ready, len(peers))
		if ready != len(peers) {
			s.HistoryStatus += " · 等待相同截止点"
			return ""
		}
	}
	s.mergeHistory(base, all)
	sort.Strings(s.Issues)
	sort.Slice(all, func(i, j int) bool {
		if all[i].ID == all[j].ID {
			return all[i].Device < all[j].Device
		}
		return all[i].ID < all[j].ID
	})
	b, _ := json.Marshal(all)
	return digest(string(b))
}

// A partial overlap must never splice two turns or count a recovered suffix twice.
func (s *SyncResult) mergeHistory(base map[string]DeviceEvent, rows []DeviceEvent) {
	blocked := map[string]bool{}
	byTurn := map[string]map[string][]DeviceEvent{}
	seen := map[string]string{}
	for _, r := range base {
		blocked[r.Thread+r.Turn] = true
	}
	for _, r := range rows {
		k := r.Thread + r.Turn
		if _, ok := base[r.ID]; ok {
			blocked[k] = true
		}
		if prev, ok := seen[r.ID]; ok && prev != k {
			blocked[prev] = true
			blocked[k] = true
		}
		seen[r.ID] = k
		if byTurn[k] == nil {
			byTurn[k] = map[string][]DeviceEvent{}
		}
		byTurn[k][r.Device] = append(byTurn[k][r.Device], r)
	}
	for k, devices := range byTurn {
		var chosen map[string]DeviceEvent
		var fingerprint string
		for _, group := range devices {
			if chosen == nil {
				chosen = map[string]DeviceEvent{}
				if len(devices) > 1 {
					fingerprint = responseDigest(group)
				}
				for _, r := range group {
					chosen[r.ID] = r
				}
				if len(chosen) != len(group) {
					blocked[k] = true
				}
				continue
			}
			if len(chosen) != len(group) || responseDigest(group) != fingerprint {
				blocked[k] = true
				break
			}
			for _, r := range group {
				a := chosen[r.ID]
				if a.Tier != r.Tier {
					blocked[k] = true
					break
				}
				a.Device = "设备待确认"
				a.OS = ""
				if a.Model != r.Model {
					a.Model = "未知"
				}
				if a.Effort != r.Effort {
					a.Effort = "未知"
				}
				if a.Source != r.Source {
					a.Source = "未知"
				}
				if a.Member != r.Member {
					if a.Member == "" || r.Member == "" {
						a.Project = "未分类"
						a.Member = ""
					} else {
						a.Also = append(a.Also, r.Member)
					}
				}
				chosen[r.ID] = a
			}
		}
		if blocked[k] {
			s.Issues = append(s.Issues, issue("恢复回合重叠或冲突", k))
			continue
		}
		if len(devices) > 1 {
			s.Issues = append(s.Issues, issue("跨端重复已合并", k))
		}
		maps.Copy(base, chosen)
	}
}
