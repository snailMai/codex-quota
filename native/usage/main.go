// 按需分析进程。标准输入、输出每行一个请求和结果，不接入网络。
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type Query struct {
	Comprehensive                                                                                  bool
	SetHistory                                                                                     *string
	until                                                                                          string
	UseSynced                                                                                      bool
	Edit                                                                                           *ProjectEdit
	Account, Start, End, Device, Project, Model, Effort, Source, Thread, Group, Grain, Sort, Split string
	Ascending, Refresh, Sync                                                                       bool
	Limit                                                                                          int
	Directory, Secret, Name                                                                        string
	Aliases                                                                                        map[string]string
}
type Metric struct {
	Mac, Windows, Unassigned                                                              int64
	Name                                                                                  string
	Total, Input, Output, Cached, Reason, Write, NonCached, Average, PerSession, HitsBase int64
	Sessions, Turns, Responses, Projects                                                  int
	First, Last, Models, Efforts, Devices, ProjectsText                                   string
	Share, HitRate                                                                        float64
}
type SeriesPoint struct {
	Period, Series string
	Value          int64
}
type Report struct {
	HistoryUntil, HistoryStatus, ResponseDigest                     string
	Anomalies                                                       []string
	Recovered, Estimated, Pending                                   int64
	Catalog                                                         []ProjectItem
	ProjectBuckets                                                  []Metric
	Assigned                                                        int64
	Series                                                          []SeriesPoint
	ProjectStats                                                    map[string]int64
	UnknownShare                                                    float64
	History                                                         []HistoryPoint
	Error, Account, Status, Updated, Coverage, Note                 string
	Accounts, Devices, Projects, Models, Efforts, Sources           []string
	Roots, Peers                                                    map[string]string
	Files, Changed, Bad, Skipped, Unknown, Partial, Conflicts, Gaps int
	Legacy                                                          int64
	Summary                                                         Metric
	Ranking, Trend                                                  []Metric
}
type aggregate struct {
	Metric
	sessions, turns, projects, models, efforts, devices map[string]bool
}

func add(groups map[string]*aggregate, name string, r DeviceEvent) {
	a := groups[name]
	if a == nil {
		a = &aggregate{Metric: Metric{Name: name, First: clock(r.At)}, sessions: map[string]bool{}, turns: map[string]bool{}, projects: map[string]bool{}, models: map[string]bool{}, efforts: map[string]bool{}, devices: map[string]bool{}}
		groups[name] = a
	}
	v := r.Usage
	a.Total += v.Total
	switch r.OS {
	case "macOS":
		a.Mac += v.Total
	case "Windows":
		a.Windows += v.Total
	default:
		a.Unassigned += v.Total
	}
	a.Input += v.Input
	a.Output += v.Output
	a.Responses++
	if v.Cached >= 0 {
		a.Cached += v.Cached
		a.HitsBase += v.Input
		a.NonCached += v.Input - v.Cached
	}
	if v.Reason < 0 || a.Reason < 0 {
		a.Reason = -1
	} else {
		a.Reason += v.Reason
	}
	if v.Write < 0 || a.Write < 0 {
		a.Write = -1
	} else {
		a.Write += v.Write
	}
	a.Last = clock(r.At)
	a.sessions[r.Thread] = true
	a.turns[r.Thread+r.Turn] = true
	a.projects[r.Project] = true
	a.models[r.Model] = true
	a.efforts[r.Effort] = true
	a.devices[r.Device] = true
}
func names(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func (a *aggregate) finish(total int64) Metric {
	if a == nil {
		return Metric{HitRate: -1}
	}
	m := a.Metric
	m.Sessions = len(a.sessions)
	m.Turns = len(a.turns)
	m.Projects = len(a.projects)
	if a.projects["未分类"] {
		m.Projects--
	}
	m.Average = m.Total / int64(m.Turns)
	m.PerSession = m.Total / int64(m.Sessions)
	m.Models = strings.Join(names(a.models), " / ")
	m.Efforts = strings.Join(names(a.efforts), " / ")
	m.ProjectsText = strings.Join(names(a.projects), " / ")
	m.Devices = strings.Join(names(a.devices), " / ")
	m.HitRate = -1
	if m.HitsBase > 0 {
		m.HitRate = 100 * float64(m.Cached) / float64(m.HitsBase)
	}
	if m.HitsBase == 0 || m.HitsBase != m.Input {
		m.Cached = -1
		m.NonCached = -1
	}
	if total > 0 {
		m.Share = 100 * float64(m.Total) / float64(total)
	}
	return m
}
func clock(ms int64) string { return time.UnixMilli(ms).In(shanghai).Format("2006-01-02 15:04") }
func bucket(t time.Time, grain string) string {
	switch grain {
	case "每小时":
		return t.Format("2006-01-02 15:00")
	case "每周":
		t = t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
	case "每月":
		return t.Format("2006-01")
	}
	return t.Format("2006-01-02")
}
func groupName(r DeviceEvent, dim string) string {
	switch dim {
	case "模型":
		return r.Model
	case "推理强度":
		return r.Effort
	case "模型 × 强度":
		return r.Model + " · " + r.Effort
	case "会话":
		return r.Thread[:16]
	case "任务来源":
		return r.Source
	case "设备":
		return r.Device
	case "回合":
		return r.Turn[:16]
	}
	return r.Project
}

var anonymousProject = regexp.MustCompile(`^项目 [0-9a-f]{8}$`)

func reportProject(name string) string {
	if name == "" || name == "多项目待确认" || anonymousProject.MatchString(name) {
		return "未分类"
	}
	return name
}

func summarize(out *Report, rows []DeviceEvent, q Query) {
	var unknown int64
	var selected []DeviceEvent
	breakdown := map[string]map[string]int64{}
	totals, rank, trend := map[string]*aggregate{}, map[string]*aggregate{}, map[string]*aggregate{}
	devices, projects, models, efforts, sources := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		r.Project = reportProject(r.Project)
		devices[r.Device] = true
		projects[r.Project] = true
		models[r.Model] = true
		efforts[r.Effort] = true
		sources[r.Source] = true
		day := dateAt(r.At)
		if day < q.Start || day > q.End || q.Device != "" && q.Device != r.Device || q.Project != "" && q.Project != r.Project || q.Model != "" && q.Model != r.Model || q.Effort != "" && q.Effort != r.Effort || q.Source != "" && q.Source != r.Source || q.Thread != "" && q.Thread != r.Thread[:16] {
			continue
		}
		selected = append(selected, r)
		switch r.Tier {
		case "strict":
			out.Recovered += r.Usage.Total
		case "estimate":
			out.Estimated += r.Usage.Total
		case "pending":
			out.Pending += r.Usage.Total
		}
		if r.Project != "未分类" {
			out.Assigned += r.Usage.Total
		}
		add(totals, "总览", r)
		add(rank, groupName(r, q.Group), r)
		period := bucket(time.UnixMilli(r.At).In(shanghai), q.Grain)
		add(trend, period, r)
		if r.Source == "未知" {
			unknown += r.Usage.Total
		}
		if breakdown[period] == nil {
			breakdown[period] = map[string]int64{}
		}
		switch q.Split {
		case "输入与输出":
			breakdown[period]["输入"] += r.Usage.Input
			breakdown[period]["输出"] += r.Usage.Output
		case "模型", "设备", "任务来源":
			breakdown[period][groupName(r, q.Split)] += r.Usage.Total
		default:
			breakdown[period]["总量"] += r.Usage.Total
		}
	}
	out.ResponseDigest = responseDigest(selected)
	out.Devices = names(devices)
	out.Projects = names(projects)
	out.Models = names(models)
	out.Efforts = names(efforts)
	out.Sources = names(sources)
	if len(rows) > 0 {
		out.Coverage = dateAt(rows[0].At) + " 至 " + dateAt(rows[len(rows)-1].At)
	}
	out.Summary = totals["总览"].finish(0)
	if len(rows) == 0 {
		out.Note = "没有可核对数据"
	} else if q.End < dateAt(rows[0].At) || q.Start > dateAt(rows[len(rows)-1].At) {
		out.Note = "所选时间超出已知覆盖范围"
	} else if out.Summary.Responses == 0 {
		out.Note = "筛选范围内没有已记录消耗"
	}
	out.Ranking = []Metric{}
	out.Trend = []Metric{}
	if q.Group == "项目排行" {
		v := rank["未分类"].finish(out.Summary.Total)
		v.Name = "未分类"
		out.ProjectBuckets = []Metric{v}
		delete(rank, "未分类")
	}
	for _, a := range rank {
		out.Ranking = append(out.Ranking, a.finish(out.Summary.Total))
	}
	for _, a := range trend {
		out.Trend = append(out.Trend, a.finish(out.Summary.Total))
	}
	sort.Slice(out.Trend, func(i, j int) bool { return out.Trend[i].Name < out.Trend[j].Name })
	if out.Summary.Total > 0 {
		out.UnknownShare = 100 * float64(unknown) / float64(out.Summary.Total)
	}
	for _, point := range out.Trend {
		labels := make([]string, 0, len(breakdown[point.Name]))
		for label := range breakdown[point.Name] {
			labels = append(labels, label)
		}
		sort.Strings(labels)
		for _, label := range labels {
			out.Series = append(out.Series, SeriesPoint{point.Name, label, breakdown[point.Name][label]})
		}
	}
	value := func(m Metric) int64 {
		switch q.Sort {
		case "Mac":
			return m.Mac
		case "Windows":
			return m.Windows
		case "设备待确认":
			return m.Unassigned
		case "输入":
			return m.Input
		case "输出":
			return m.Output
		case "推理":
			return m.Reason
		case "回合":
			return int64(m.Turns)
		case "每回合":
			return m.Average
		case "会话":
			return int64(m.Sessions)
		}
		return m.Total
	}
	sort.Slice(out.Ranking, func(i, j int) bool {
		a, b := out.Ranking[i], out.Ranking[j]
		if q.Sort == "名称" {
			if q.Ascending {
				return a.Name < b.Name
			}
			return a.Name > b.Name
		}
		if value(a) == value(b) {
			return a.Name < b.Name
		}
		if q.Ascending {
			return value(a) < value(b)
		}
		return value(a) > value(b)
	})
	if q.Group == "会话" && q.Limit > 0 && q.Limit < len(out.Ranking) {
		out.Ranking = out.Ranking[:q.Limit]
	}
}
func buildReport(db *database, d Dataset, q Query) Report {
	out := Report{Files: d.Files, Bad: d.Bad, Changed: d.Changed, Skipped: d.Skipped, Unknown: d.Unknown, Partial: d.Partial, Accounts: []string{}, Roots: map[string]string{}, Updated: d.Updated}
	_, startErr := time.Parse("2006-01-02", q.Start)
	_, endErr := time.Parse("2006-01-02", q.End)
	if startErr != nil || endErr != nil || q.Start > q.End {
		return Report{Error: "请检查起止日期"}
	}
	for _, a := range d.Accounts {
		out.Accounts = append(out.Accounts, a[:12])
	}
	if d.Unknown > 0 {
		out.Accounts = append(out.Accounts, "归属不明")
	}
	if q.Account == "" && len(d.Accounts) == 1 {
		q.Account = d.Accounts[0][:12]
	}
	out.Account = q.Account
	var account string
	for _, a := range d.Accounts {
		if a[:12] == q.Account {
			account = a
		}
	}
	if account == "" && q.Account != "归属不明" {
		out.Status = "请选择账号，暂无可确认用量"
		return out
	}
	q.Account = account
	until, err := historySetting(db, d, account, q.SetHistory)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	q.until = until
	out.HistoryUntil = until
	if account != "" {
		out.History = history(d.Observations, q)
	}
	// 日期和排行切换仅重算视图，避免反复读写同步目录。
	var stamp string
	if q.UseSynced && !q.Sync && account != "" {
		_ = db.load("view-stamp:"+account, &stamp)
	}
	signature, _ := json.Marshal([]any{account, stamp, until, q.UseSynced, q.Sync, q.Directory, q.Name, q.Aliases, digest(q.Secret)})
	cache := d.View
	if cache == nil {
		cache = &viewCache{}
	}
	if cache.Key != string(signature) {
		cache.Checked = reconcile(d.Rows, account)
		var saved SyncResult
		if !q.Sync && q.UseSynced && account != "" && db.load("latest-project-view:"+account, &saved) == nil && saved.Catalog.Owner == d.Device && saved.Updated != "" {
			cache.Data = saved
			cache.Data.Status = "双端快照 " + saved.Updated + " · " + saved.Status
		} else {
			cache.Data = syncUsage(db, d, cache.Checked, q)
		}
		cache.Key = string(signature)
	}
	checked := cache.Checked
	out.Conflicts = checked.Conflicts
	out.Gaps = checked.Gaps
	out.Legacy = checked.Legacy
	out.ProjectStats = map[string]int64{}
	for _, r := range checked.Rows {
		day := dateAt(r.At)
		if day < q.Start || day > q.End {
			continue
		}
		assigned, rule := assign(r, q.Aliases)
		rule = reportProject(rule)
		out.ProjectStats[rule] += r.Usage.Total
		if r.Root != "" {
			label := r.Project
			if label == "未分类" {
				label = "工作目录 " + r.Folder
			}
			out.Roots[r.Root] = label + " · " + r.Root[:8]
		}
		if r.Hint.Root != "" {
			out.Roots[r.Hint.Root] = "工具推断 " + r.Hint.Name + " · " + r.Hint.Root[:8]
		}
		if q.Thread != "" {
			thread := r.Thread
			if q.Sync && q.Account != "" && idPattern.MatchString(q.Secret) {
				thread = sign(sign(q.Secret, "account:"+q.Account), "thread:"+thread)
			}
			if len(thread) >= 16 && thread[:16] == q.Thread {
				out.Roots[sessionRule(r)] = "整个会话 · " + q.Thread
				out.Roots[turnRule(r)] = "回合 " + clock(r.At) + " · " + rule + " · " + assigned.Project + " · " + r.Turn[:8]
			}
		}
	}
	synced := cache.Data
	active := until != "" && synced.HistoryUntil == until
	if active && len(synced.RecoveredRows) > 0 {
		synced.Rows = slices.Concat(synced.Rows, synced.RecoveredRows)
		sort.Slice(synced.Rows, func(i, j int) bool {
			a, b := synced.Rows[i], synced.Rows[j]
			return a.At < b.At || a.At == b.At && a.ID < b.ID
		})
	}
	if synced.Catalog.Space != "" {
		c := synced.Catalog
		c.Entries = maps.Clone(c.Entries)
		c.Decisions = maps.Clone(c.Decisions)
		if q.Edit != nil {
			if err := c.edit(db, *q.Edit); err != nil {
				out.Error = err.Error()
			} else {
				synced.Status += " · 规则已保存，待下次同步"
			}
		}
		if p, err := prefs(db, c); err == nil {
			c.overlay(p)
		}
		synced.Rows = append([]DeviceEvent(nil), synced.Rows...)
		out.Catalog = c.resolve(synced.Rows)
	} else if q.Edit != nil {
		out.Error = "请先同步项目"
	}
	out.HistoryStatus = synced.HistoryStatus
	out.Anomalies = append([]string(nil), synced.Issues...)
	out.Anomalies = append(out.Anomalies, checked.Issues...)
	sort.Strings(out.Anomalies)

	if !active {
		out.HistoryStatus = "历史恢复未启用"
		if until != "" {
			out.HistoryStatus = "等待定时同步生成恢复快照"
		}
	}
	visible := make([]DeviceEvent, 0, len(synced.Rows))
	for _, r := range synced.Rows {
		if r.Tier == "" || active && (r.Tier == "strict" || q.Comprehensive && (r.Tier == "estimate" || r.Tier == "pending")) {
			visible = append(visible, r)
		}
	}
	out.Peers = synced.Devices
	out.Status = synced.Status
	summarize(&out, visible, q)
	return out
}

type viewCache struct {
	Key     string
	Checked Checked
	Data    SyncResult
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root := os.Getenv("CODEX_HOME")
	if root == "" {
		root = filepath.Join(home, ".codex")
	}
	cacheOnly := len(os.Args) == 2 && os.Args[1] == "--cache-only"
	if len(os.Args) > 1 && os.Args[1] == "--audit-projects" {
		if len(os.Args) != 4 {
			return errors.New("expected start and end dates")
		}
		return auditProjects(root, os.Args[2], os.Args[3])
	}
	db, err := localDB()
	if err != nil {
		return err
	}
	defer db.close()
	var data Dataset
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	encoder := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var q Query
		if json.Unmarshal(in.Bytes(), &q) != nil {
			return errors.New("分析请求无效")
		}
		if q.Aliases == nil {
			q.Aliases, err = aliasFile()
			if err != nil {
				return err
			}
		}
		if q.Refresh || data.Device == "" {
			if cacheOnly {
				data, err = readCheckpoints(db, root)
			} else {
				data, err = readLogs(db, root)
			}
			data.View = &viewCache{}
			if err != nil {
				return err
			}
		}
		if err = encoder.Encode(buildReport(db, data, q)); err != nil {
			return err
		}
	}
	return in.Err()
}
func main() {
	if err := run(); err != nil {
		if len(os.Args) > 1 && os.Args[1] == "--audit-projects" {
			os.Stderr.WriteString("Audit failed. Check date range, account count, file access, mappings and log completeness.\n")
			os.Exit(1)
		}
		json.NewEncoder(os.Stdout).Encode(Report{Error: "用量读取失败，请检查本地缓存权限或稍后重试"})
		os.Exit(1)
	}
}
