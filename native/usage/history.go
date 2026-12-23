package main

import (
	"sort"
	"time"
)

// 订阅窗口是账号级观测，与响应计量独立。仅使用已写入日志的读数。
type rateWindow struct {
	Minutes int      `json:"window_minutes"`
	Reset   int64    `json:"resets_at"`
	Used    *float64 `json:"used_percent"`
}
type rates struct {
	ID                 string `json:"limit_id"`
	Primary, Secondary rateWindow
}
type Observation struct {
	Account   string
	At, Reset int64
	Minutes   int
	Remaining float64
}
type HistoryPoint struct {
	Time, Reset, Window string
	Remaining           float64
}

func (s *State) observe(at time.Time, r rates) {
	if s.Account == "" || r.ID != "codex" {
		return
	}
	for _, w := range []rateWindow{r.Primary, r.Secondary} {
		if w.Used == nil || *w.Used < 0 || *w.Used > 100 || w.Reset <= at.Unix() || w.Minutes != 300 && w.Minutes != 10080 {
			continue
		}
		s.Observations = append(s.Observations, Observation{s.Account, at.UnixMilli(), w.Reset, w.Minutes, 100 - *w.Used})
	}
}
func history(samples []Observation, q Query) []HistoryPoint {
	type key struct {
		minute int
		reset  int64
		period string
	}
	latest := map[key]Observation{}
	conflicts := map[key]bool{}
	for _, o := range samples {
		if o.Account != q.Account || dateAt(o.At) < q.Start || dateAt(o.At) > q.End {
			continue
		}
		k := key{o.Minutes, o.Reset, bucket(time.UnixMilli(o.At).In(shanghai), q.Grain)}
		last := latest[k]
		if o.At > last.At {
			latest[k] = o
			conflicts[k] = false
		} else if o.At == last.At && o.Remaining != last.Remaining {
			conflicts[k] = true
		}
	}
	points := []HistoryPoint{}
	for k, o := range latest {
		if conflicts[k] {
			continue
		}
		window := "5 小时"
		if o.Minutes == 10080 {
			window = "每周"
		}
		points = append(points, HistoryPoint{clock(o.At), clock(o.Reset * 1000), window, o.Remaining})
	}
	sort.Slice(points, func(i, j int) bool {
		if points[i].Time == points[j].Time {
			return points[i].Window < points[j].Window
		}
		return points[i].Time > points[j].Time
	})
	return points
}
