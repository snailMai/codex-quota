package main

import (
	"encoding/json"
	"errors"
	"os"
	"time"
)

// Offline audit. Only totals leave the process. Do not open the normal index or sync directory.
type auditTotals struct {
	Total, Input, Output, Cached, Reason int64
	Sessions, Turns, Responses           int
}

func counts(m Metric) auditTotals {
	return auditTotals{m.Total, m.Input, m.Output, m.Cached, m.Reason, m.Sessions, m.Turns, m.Responses}
}

func auditProjects(root, start, end string) error {
	for _, day := range []string{start, end} {
		if _, err := time.Parse("2006-01-02", day); err != nil || start > end {
			return errors.New("invalid range")
		}
	}
	db, err := openDB(":memory:")
	if err != nil {
		return err
	}
	defer db.close()
	d, err := readLogs(db, root)
	if err != nil {
		return err
	}
	if len(d.Accounts) != 1 || d.Bad != 0 || d.Partial != 0 {
		return errors.New("expected one confirmed account and complete logs")
	}
	checked := reconcile(d.Rows, d.Accounts[0])
	if checked.Gaps != 0 || checked.Conflicts != 0 {
		return errors.New("incomplete or conflicting turns")
	}
	rules, err := aliasFile()
	if err != nil {
		return err
	}
	q := Query{Account: d.Accounts[0], Start: start, End: end, Aliases: rules}
	after := syncUsage(db, d, checked, q)
	var before, now Report
	summarize(&now, after.Rows, q)
	var old []DeviceEvent
	var unknown int64
	byRule := map[string]int64{}
	for _, r := range checked.Rows {
		e := r.Event
		if r.Root != "" && rules[r.Root] != "" {
			e.Project = rules[r.Root]
		}
		old = append(old, DeviceEvent{Event: e})
		if dateAt(r.At) < start || dateAt(r.At) > end {
			continue
		}
		if e.Project == "未分类" || e.Project == "" {
			unknown += r.Usage.Total
		}
		_, rule := assign(r, rules)
		byRule[rule] += r.Usage.Total
	}
	summarize(&before, old, q)
	if counts(before.Summary) != counts(now.Summary) || now.Summary.Responses == 0 || len(now.Trend) != len(before.Trend) {
		return errors.New("inconsistent totals or empty range")
	}
	for i, v := range now.Trend {
		if v.Name != before.Trend[i].Name || counts(v) != counts(before.Trend[i]) {
			return errors.New("inconsistent daily totals")
		}
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"Start": start, "End": end, "Before": counts(before.Summary), "After": counts(now.Summary),
		"ActiveDays": len(now.Trend), "BeforeUnclassified": unknown, "AfterByRule": byRule,
	})
}
