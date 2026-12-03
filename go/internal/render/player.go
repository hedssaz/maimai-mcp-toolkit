package render

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

func recordArray(v any) []fields {
	if m := object(v); m != nil {
		for _, k := range []string{"records", "verlist", "scores", "data", "results", "entries"} {
			if child := m[k]; child != nil {
				return recordArray(child)
			}
		}
	}
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]fields, 0, len(a))
	for _, v := range a {
		if r := object(v); r != nil {
			out = append(out, r)
		}
	}
	return out
}
func (s *Service) records(ctx context.Context, a fields) ([]fields, error) {
	v, e := s.call(ctx, s.cfg.Records, fields{"qq": a["qq"], "username": a["username"]})
	if e != nil {
		return nil, e
	}
	if m := object(v); m != nil && m["error"] != nil {
		return nil, errors.New("完整成绩查询失败，请检查授权")
	}
	out := recordArray(v)
	if out == nil {
		return nil, errors.New("完整成绩响应缺少成绩列表")
	}
	return out, nil
}
func chartID(r fields) string { return str(r, "song_id", "songId", "music_id", "musicId", "id") }
func levelIndex(r fields) int {
	return int(number(r, "level_index", "levelIndex", "difficultyIndex", "index"))
}
func achievement(r fields) float64 { return number(r, "achievements", "achievement") }
func scoreDisplay(r fields) string {
	return strings.TrimSpace(fmt.Sprintf("%.4f%%  %s  %s/%s  DX %.0f  RA %.0f", achievement(r), str(r, "rate", "rank"), str(r, "fc"), str(r, "fs"), number(r, "dxScore", "dx_score"), number(r, "ra", "rating")))
}
func indexRecords(records []fields) map[string]fields {
	m := map[string]fields{}
	for _, r := range records {
		id := chartID(r)
		if id == "" {
			continue
		}
		key := id + ":" + strconv.Itoa(levelIndex(r))
		if m[key] == nil || achievement(r) > achievement(m[key]) {
			m[key] = r
		}
	}
	return m
}
func rating(ds, acc float64) float64 {
	a := int64(math.Round(min(acc, 100.5) * 10000))
	for i, threshold := range []int64{1005000, 1000000, 995000, 990000, 980000, 970000, 940000, 900000, 800000, 750000, 700000, 600000, 500000, 400000, 300000, 200000, 100000, 0} {
		if a >= threshold {
			return float64(int64(math.Round(ds*100)) * a * []int64{224, 216, 211, 208, 203, 200, 168, 152, 136, 120, 112, 96, 80, 64, 48, 32, 16, 0}[i] / 1000000000)
		}
	}
	return 0
}
func b50Groups(v any) (old, new []fields) {
	m := object(v)
	for _, k := range []string{"data", "result"} {
		if o := object(m[k]); o != nil {
			m = o
			break
		}
	}
	if o := object(m["charts"]); o != nil {
		m = o
	}
	for _, k := range []string{"sd", "b35", "old", "standard"} {
		if m[k] != nil {
			old = recordArray(m[k])
			break
		}
	}
	for _, k := range []string{"dx", "b15", "new", "deluxe"} {
		if m[k] != nil {
			new = recordArray(m[k])
			break
		}
	}
	return
}
func b50Floors(v any) (o, n float64) {
	old, new := b50Groups(v)
	for i, g := range [][]fields{old, new} {
		size := []int{35, 15}[i]
		if len(g) < size {
			continue
		}
		val := math.Inf(1)
		for _, r := range g {
			val = min(val, number(r, "ra", "rating"))
		}
		if i == 0 {
			o = val
		} else {
			n = val
		}
	}
	return
}
func (s *Service) player(ctx context.Context, name string, a fields) (any, error) {
	level := str(a, "rating", "level", "ds")
	page := max(1, int(number(a, "page")))
	if page > 100000 {
		return nil, errors.New("页码超出范围")
	}
	title, note := "", ""
	if name == "rise_score" {
		return s.rise(ctx, a, level)
	}
	var rows []row
	accent := aqua
	switch name {
	case "b50":
		style := strings.ToLower(str(a, "style"))
		if style == "" {
			style = "yuzu"
		}
		switch style {
		case "yuzu":
		case "maibot", "legacy":
		default:
			return nil, errors.New("渲染风格必须为 yuzu、maibot 或 legacy")
		}
		if ms := number(a, "timeoutMs"); ms > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(min(ms, 120000))*time.Millisecond)
			defer cancel()
		}
		c := s.cfg.B50
		switch strings.ToLower(str(a, "source")) {
		case "records", "computed", "fitted":
			a["computeFromRecords"] = true
		}
		if truth(a, "computeFromRecords") {
			c = s.cfg.ComputedB50
		}
		v, e := s.call(ctx, c, a)
		if e != nil {
			return nil, e
		}
		old, new := b50Groups(v)
		if old == nil && new == nil {
			return nil, errors.New("B50 未返回 B35/B15 成绩")
		}
		title = str(a, "title")
		if title == "" {
			title = "maimai DX · Best 50"
		}
		sum := float64(0)
		for _, group := range [][]fields{old, new} {
			for _, r := range group {
				sum += number(r, "ra", "rating")
			}
		}
		note = fmt.Sprintf("%s  /  Rating %.0f  /  B35 %d  B15 %d", strings.ToUpper(style), sum, len(old), len(new))
		return s.b50Grid(title, note, style, [][]fields{old, new})
	case "rating_ranking":
		user := str(a, "name", "username")
		if user == "" && str(a, "qq") != "" {
			b50, e := s.call(ctx, s.cfg.B50, fields{"qq": a["qq"], "includeCharts": false})
			if e != nil {
				return nil, e
			}
			m := object(b50)
			user = str(object(m["player"]), "username")
			if user == "" {
				user = str(m, "username")
			}
			if user == "" {
				return nil, errors.New("该 QQ 的 B50 没有公开查分器用户名")
			}
		}
		v, e := s.call(ctx, s.cfg.Ranking, fields{"operation": "maimai_rating_ranking_get"})
		if e != nil {
			return nil, e
		}
		data := recordArray(v)
		sort.SliceStable(data, func(i, j int) bool {
			x, y := number(data[i], "rating", "ra"), number(data[j], "rating", "ra")
			if x != y {
				return x > y
			}
			return strings.ToLower(str(data[i], "username", "name")) < strings.ToLower(str(data[j], "username", "name"))
		})
		start, end := int(number(a, "startRank")), int(number(a, "endRank"))
		if user != "" {
			for i, r := range data {
				if strings.EqualFold(str(r, "username", "name", "nickname"), user) {
					start = i + 1
					end = start
					break
				}
			}
			if start == 0 {
				return s.image("公开 DX Rating 排行榜", "未找到该玩家", []row{{key: user, value: "未上榜"}}, nil, aqua)
			}
		} else if start == 0 && end == 0 {
			start = (page-1)*50 + 1
			end = start + 49
		} else {
			if start == 0 {
				start = 1
			}
			if end == 0 {
				end = start
			}
			if end-start >= 30 {
				return nil, errors.New("名次区间最多 30 人")
			}
		}
		if start < 1 || end < start {
			return nil, errors.New("名次区间无效")
		}

		for i := start - 1; i < min(end, len(data)); i++ {
			r := data[i]
			rows = append(rows, row{key: fmt.Sprintf("#%d  %s", i+1, str(r, "username", "name", "nickname")), value: fmt.Sprintf("%.0f", number(r, "rating", "ra"))})
		}
		title, note = "公开 DX Rating 排行榜", fmt.Sprintf("第 %d–%d 名", start, min(end, len(data)))
	default:
		records, e := s.records(ctx, a)
		if e != nil {
			return nil, e
		}
		songs, e := s.songs()
		if e != nil {
			return nil, e
		}
		hist := indexRecords(records)

		if level == "" {
			if name == "progress" {
				level = "14"
			} else {
				return nil, errors.New("需要提供等级或定数")
			}
		}
		var completed, unfinished, notStarted int
		type candidate struct {
			r     row
			score float64
		}
		var c []candidate
		goal := strings.ToLower(str(a, "plan"))
		if goal == "" {
			goal = "sss"
		}
		category := str(a, "category")
		switch category {
		case "", "default", "completed", "unfinished", "notstarted":
		default:
			return nil, errors.New("未知分类")
		}
		if name == "progress" && str(a, "server") != "" && str(a, "server") != "cn" {
			return nil, errors.New("仅支持国服等级进度")
		}
		if name == "progress" && !validGoal(goal) {
			return nil, errors.New("未知达成目标")
		}
		exact, exactErr := strconv.ParseFloat(level, 64)
		for _, song := range songs {
			for idx, lv := range song.Level {
				if idx >= len(song.DS) || idx >= len(levels) {
					break
				}
				ds := song.DS[idx]
				match := level == "" || lv == level
				if name == "score_list" && exactErr == nil && (strings.Contains(level, ".") || a["ds"] != nil) {
					match = math.Abs(exact-ds) < 0.0001
				}
				if !match {
					continue
				}
				r := hist[song.ID+":"+strconv.Itoa(idx)]
				key := fmt.Sprintf("%s · %s %s %.1f", song.Title, chartType(song.Type), levels[idx], ds)
				val := "未游玩"
				tint := subdued
				var ratio, order float64
				if r != nil {
					val = scoreDisplay(r)
					ratio = achievement(r) / 101
					order = achievement(r)
				}
				switch name {
				case "score_list":
					if r == nil {
						continue
					}
				case "progress", "rating":
					target := goal
					if name == "rating" {
						target = "sss"
						if truth(a, "isfc") {
							target = "fc"
						}
					}
					done := achieved(r, target)
					switch {
					case done:
						completed++
						tint = aqua
						val = "已完成  " + val
					case r == nil:
						notStarted++
					default:
						unfinished++
						tint = pink
						val = "未完成  " + val
					}
					if category == "completed" && !done || category == "unfinished" && (done || r == nil) || category == "notstarted" && r != nil {
						continue
					}
					order = ds
				}
				c = append(c, candidate{row{key: key, value: val, ratio: ratio, tint: tint}, order})
			}
		}
		sort.SliceStable(c, func(i, j int) bool { return c[i].score > c[j].score })
		n := len(c)
		start := (page - 1) * 30
		if start >= n && n > 0 {
			return nil, errors.New("页码超出范围")
		}
		for _, v := range c[min(start, n):min(start+30, n)] {
			rows = append(rows, v.r)
		}
		title = map[string]string{"score_list": "成绩列表", "rating": "定数完成表", "progress": "等级进度"}[name] + "  " + level
		note = fmt.Sprintf("第 %d 页 / %d 项", page, n)
		if name == "progress" || name == "rating" {
			note += fmt.Sprintf("  · 已完成 %d  · 未完成 %d  · 未游玩 %d", completed, unfinished, notStarted)
		}
	}
	return s.image(title, note, rows, nil, accent)
}
func validGoal(s string) bool {
	switch s {
	case "s", "s+", "ss", "ss+", "sss", "sss+", "fc", "ap", "fsd", "极", "将", "神", "舞舞":
		return true
	}
	return false
}
func achieved(r fields, goal string) bool {
	if r == nil {
		return false
	}
	fc, fs := strings.ToLower(str(r, "fc")), strings.ToLower(str(r, "fs"))
	switch goal {
	case "fc", "极":
		return fc == "fc" || fc == "fcp" || fc == "ap" || fc == "app"
	case "ap", "神":
		return fc == "ap" || fc == "app"
	case "fsd", "舞舞":
		return fs == "fsd" || fs == "fsdp" || fs == "fdx" || fs == "fdxp"
	}
	threshold := map[string]float64{"s": 97, "s+": 98, "ss": 99, "ss+": 99.5, "sss": 100, "将": 100, "sss+": 100.5}[goal]
	return threshold > 0 && achievement(r) >= threshold
}
