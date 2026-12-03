package render

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type song struct {
	ID, Title, Type string
	DS              []float64
	Level           []string
	Charts          []struct {
		Notes   []int
		Charter string
	}
	Info struct {
		Artist, Genre, From string
		BPM                 float64
		New                 bool `json:"is_new"`
	} `json:"basic_info"`
}
type stats struct {
	Count float64   `json:"cnt"`
	Fit   float64   `json:"fit_diff"`
	Avg   float64   `json:"avg"`
	Dist  []float64 `json:"dist"`
	FC    []float64 `json:"fc_dist"`
}

var levels = []string{"Basic", "Advanced", "Expert", "Master", "Re:MASTER"}
var ranks = []string{"D", "C", "B", "BB", "BBB", "A", "AA", "AAA", "S", "S+", "SS", "SS+", "SSS", "SSS+"}

func chartType(typ string) string {
	if strings.EqualFold(typ, "DX") {
		return "DX"
	}
	return "ST"
}
func difficulty(a fields) (int, error) {
	if v, ok := a["level_index"]; ok {
		n, ok := v.(float64)
		if !ok || n < 0 || n > 4 || math.Trunc(n) != n {
			return 0, errors.New("难度下标必须为 0 至 4")
		}
		return int(n), nil
	}
	switch strings.ToLower(str(a, "difficulty")) {
	case "basic", "绿":
		return 0, nil
	case "advanced", "黄":
		return 1, nil
	case "expert", "红":
		return 2, nil
	case "", "master", "紫":
		return 3, nil
	case "re:master", "remaster", "白":
		return 4, nil
	}
	return 0, errors.New("无法识别难度")
}
func (s *Service) songs() ([]song, error) {
	var v []song
	e := s.read("divingfish_song_list.json", &v)
	return v, e
}
func (s *Service) stats() map[string][]stats {
	var v struct{ Charts map[string][]stats }
	_ = s.read("divingfish_chart_stats.json", &v)
	return v.Charts
}
func (s *Service) resolve(songs []song, a fields) ([]song, string, error) {
	q := str(a, "music_id", "id", "query", "title", "songQuery")
	if q == "" {
		return nil, q, errors.New("需要提供曲名、别名或 ID")
	}
	mode := strings.ToLower(str(a, "songType"))
	switch mode {
	case "standard", "st", "sd":
		mode = "ST"
	case "dx":
		mode = "DX"
	case "":
	default:
		return nil, q, errors.New("无法识别谱面类型")
	}
	match := map[string]bool{}
	numeric := false
	var exact song
	for _, v := range songs {
		if q == v.ID {
			match[v.ID] = true
			numeric = true
			exact = v
			break
		}
	}
	if numeric {
		n, _ := strconv.Atoi(exact.ID)
		var out []song
		for _, typ := range []string{"ST", "DX"} {
			if mode != "" && mode != typ {
				continue
			}
			if chartType(exact.Type) == typ {
				out = append(out, exact)
				continue
			}
			for _, v := range songs {
				m, _ := strconv.Atoi(v.ID)
				if n > 0 && m > 0 && n%10000 == m%10000 && chartType(v.Type) == typ && v.Title == exact.Title && v.Info.Artist == exact.Info.Artist {
					out = append(out, v)
					break
				}
			}
		}
		if len(out) > 0 {
			return out, q, nil
		}
		return nil, q, fmt.Errorf("未找到曲目的指定谱面类型：%s", q)
	}
	if !numeric {
		for _, v := range songs {
			if strings.EqualFold(q, v.Title) {
				match[v.ID] = true
			}
		}
		if len(match) == 0 {
			var aliases struct {
				Content []struct {
					SongID int
					Alias  []string
				}
			}
			if s.read("music_alias.json", &aliases) == nil {
				for _, v := range aliases.Content {
					for _, t := range v.Alias {
						if strings.EqualFold(t, q) {
							match[strconv.Itoa(v.SongID)] = true
							break
						}
					}
				}
			}
			if len(match) == 0 {
				var aliases struct {
					Aliases []struct {
						SongID  int `json:"song_id"`
						Aliases []string
					}
				}
				if s.read("lxns_alias_list.json", &aliases) == nil {
					for _, v := range aliases.Aliases {
						for _, t := range v.Aliases {
							if strings.EqualFold(t, q) {
								match[strconv.Itoa(v.SongID)] = true
								match[strconv.Itoa(v.SongID+10000)] = true
								break
							}
						}
					}
				}
			}
		}
		if len(match) == 0 {
			for _, v := range songs {
				if strings.Contains(strings.ToLower(v.Title), strings.ToLower(q)) {
					match[v.ID] = true
				}
			}
		}
	}
	if len(match) > 0 {
		titles := map[string]bool{}
		for _, v := range songs {
			if match[v.ID] {
				titles[v.Title] = true
			}
		}
		if len(titles) > 1 {
			return nil, q, fmt.Errorf("匹配到多个曲目：%s", q)
		}
		var out []song
		for _, typ := range []string{"ST", "DX"} {
			if mode != "" && mode != typ {
				continue
			}
			seen := false
			for _, v := range songs {
				if titles[v.Title] && chartType(v.Type) == typ {
					if seen {
						return nil, q, fmt.Errorf("匹配到多个曲目：%s", q)
					}
					out = append(out, v)
					seen = true
				}
			}
		}
		if len(out) > 0 {
			return out, q, nil
		}
	}
	if n, e := strconv.Atoi(q); e == nil && n > 0 && n <= 9999999 && s.cover(q) != nil {
		return []song{{ID: q, Title: "曲目 " + q, Type: mode}}, q, nil
	}
	return nil, q, fmt.Errorf("未找到曲目：%s", q)
}
func (s *Service) music(ctx context.Context, name string, a fields) (any, error) {
	songs, e := s.songs()
	if e != nil {
		return nil, e
	}
	many := name == "music_info_batch"
	args := []fields{a}
	if many {
		args = nil
		items := array(a["items"])
		if len(items) == 0 {
			items = array(a["queries"])
		}
		if len(items) == 0 || len(items) > 50 {
			return nil, errors.New("曲目批量数量必须为 1 至 50")
		}
		for _, item := range items {
			m := object(item)
			if m == nil {
				m = fields{}
				if t, ok := item.(string); ok {
					m["query"] = t
				}
			}
			if str(m, "songType") == "" {
				m["songType"] = a["songType"]
			}
			args = append(args, m)
		}
	}
	var all []fields
	var hist map[string]fields
	if name == "music_score" {
		all, e = s.records(ctx, a)
		if e != nil {
			return nil, e
		}
		hist = indexRecords(all)
	}
	var old, new float64
	if (name == "music_info" || many) && hasPlayer(a) {
		b, e := s.call(ctx, s.cfg.B50, a)
		if e != nil {
			return nil, e
		}
		old, new = b50Floors(b)
	}
	var global map[string][]stats
	var d int
	if name == "music_global_stats" {
		d, e = difficulty(a)
		if e != nil {
			return nil, e
		}
		global = s.stats()
	}
	var images, fail []fields
	for i, m := range args {
		variants, q, e := s.resolve(songs, m)
		if e != nil && str(m, "music_id", "id") != "" && str(m, "query", "title", "songQuery") != "" {
			variants, q, e = s.resolve(songs, fields{"query": str(m, "query", "title", "songQuery"), "songType": m["songType"]})
		}
		if e != nil {
			if !many {
				return nil, e
			}
			fail = append(fail, fields{"index": strconv.Itoa(i + 1), "query": q, "message": e.Error()})
			continue
		}
		for j, v := range variants {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			note := fmt.Sprintf("%s • %s • %s", v.ID, chartType(v.Type), v.Info.Artist)
			var rows []row
			switch name {
			case "music_global_stats":
				if d >= len(global[v.ID]) || global[v.ID][d].Count <= 0 {
					e = errors.New("没有该谱面的全服统计")
				} else {
					g := global[v.ID][d]
					note = fmt.Sprintf("%s • %s • 样本 %.0f", note, levels[d], g.Count)
					rows = append(rows, row{key: "平均达成率", value: fmt.Sprintf("%.4f%%", g.Avg)})
					rows = append(rows, bars(ranks, g.Dist, g.Count)...)
					rows = append(rows, bars([]string{"无 FC", "FC", "FC+", "AP", "AP+"}, g.FC, g.Count)...)
				}
			case "music_score":
				for k, lv := range v.Level {
					if k >= len(levels) {
						break
					}
					r := hist[v.ID+":"+strconv.Itoa(k)]
					val := "未游玩"
					var ratio float64
					if r != nil {
						val = scoreDisplay(r)
						ratio = achievement(r) / 101
					}
					rows = append(rows, row{key: levels[k] + " " + lv, value: val, ratio: ratio})
				}
			default:
				rows = append(rows, row{key: "BPM / 分类", value: fmt.Sprintf("%.0f  %s", v.Info.BPM, v.Info.Genre)})
				for k, lv := range v.Level {
					if k >= len(v.DS) || k >= len(levels) {
						break
					}
					ds := v.DS[k]
					val := fmt.Sprintf("定数 %.1f", ds)
					if k < len(v.Charts) {
						ch := v.Charts[k]
						n := 0
						for _, x := range ch.Notes {
							n += x
						}
						val += fmt.Sprintf("  %d notes  %s", n, ch.Charter)
					}
					rows = append(rows, row{key: levels[k] + " " + lv, value: val})
					if hasPlayer(a) {
						floor := old
						if v.Info.New {
							floor = new
						}
						val = fmt.Sprintf("SSS +%.0f / SSS+ +%.0f", math.Max(0, rating(ds, 100)-floor), math.Max(0, rating(ds, 100.5)-floor))
						rows = append(rows, row{key: "  B50 估算", value: val})
					}
				}
			}
			var img fields
			if e == nil {
				img, e = s.image(v.Title, note, rows, s.cover(v.ID), aqua)
			}
			if e != nil {
				if !many && len(variants) == 1 {
					return nil, e
				}
				fail = append(fail, fields{"index": strconv.Itoa(i + 1), "query": q, "chartType": chartType(v.Type), "message": e.Error()})
				e = nil
				continue
			}
			img["index"], img["query"], img["musicId"], img["title"], img["chartType"] = j+1, q, v.ID, v.Title, chartType(v.Type)
			if many {
				img["index"], img["subIndex"] = i+1, j+1
			}
			if name == "music_global_stats" {
				img["levelIndex"] = d
			}
			images = append(images, img)
		}
	}
	if !many && len(images) == 1 && len(fail) == 0 {
		im := images[0]
		return fields{"imagePath": im["imagePath"], "mimeType": im["mimeType"], "width": im["width"], "height": im["height"]}, nil
	}
	return batch(images, fail, true), nil
}
func bars(names []string, counts []float64, total float64) []row {
	r := make([]row, 0, len(names))
	for i, v := range counts {
		if i >= len(names) {
			break
		}
		r = append(r, row{key: names[i], value: fmt.Sprintf("%.0f  (%.1f%%)", v, v/total*100), ratio: v / total})
	}
	return r
}
