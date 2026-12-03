package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"maimai-mcp-toolkit-go/internal/scoring"
)

func (c *Catalog) Handlers() map[string]Handler {
	out := map[string]Handler{}
	for _, name := range []string{"search_maimai_songs", "batch_search_maimai_songs", "add_maimai_alias", "delete_maimai_alias", "list_maimai_aliases", "refresh_maimai_sources", "refresh_maimai_sources_job_status", "random_maimai_songs", "today_maimai", "list_maimai_songs_by_id", "list_maimai_versions", "score_counts", "find_score_combinations"} {
		out[name] = func(ctx context.Context, b json.RawMessage) (any, error) {
			p, e := decode(b)
			if e != nil {
				return nil, e
			}
			f := strings.ToLower(text(p["format"]))
			if f != "" && f != "text" && f != "compact" && f != "json" {
				return nil, fmt.Errorf("format must be text, compact, or json")
			}
			var v any
			switch name {
			case "search_maimai_songs", "random_maimai_songs", "list_maimai_songs_by_id":
				v, e = c.search(p, name)
			case "batch_search_maimai_songs":
				v, e = c.batch(p)
			case "list_maimai_versions":
				v, e = c.versions(p)
			case "today_maimai":
				v, e = c.today(p, time.Now())
			case "add_maimai_alias", "delete_maimai_alias", "list_maimai_aliases":
				v, e = c.alias(p, name)
			case "refresh_maimai_sources":
				v, e = c.refresh(ctx, p)
			case "refresh_maimai_sources_job_status":
				v, e = c.job(p)
			case "find_score_combinations":
				v, e = c.scoringLookup(ctx, p)
			default:
				v, e = scoring.Handlers()[name](ctx, b)
			}
			if e != nil {
				return nil, e
			}
			if f == "json" || p["include_raw"] == true || p["debug"] == true {
				return v, nil
			}
			return render(name, v, f == "compact"), nil
		}
	}
	return out
}
func (c *Catalog) batch(p object) (object, error) {
	items, ok := p["items"].([]any)
	if !ok || len(items) == 0 || len(items) > 100 {
		return nil, fmt.Errorf("items must contain 1–100 searches")
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	results := []object{}
	okCount := 0
	for idx, v := range items {
		row, ok := v.(object)
		result := object{"index": idx, "key": nil, "ok": false, "result": nil, "error": nil}
		var e error
		if !ok {
			e = fmt.Errorf("invalid search item")
		} else {
			result["key"] = row["key"]
			p := object{}
			for k, v := range row {
				if k != "key" {
					p[k] = v
				}
			}
			result["result"], e = c.searchLocked(p, "search_maimai_songs")
		}
		if e != nil {
			result["result"] = nil
			result["error"] = object{"message": e.Error()}
		} else {
			okCount++
			result["ok"] = true
		}
		results = append(results, result)
	}
	return object{"count": len(results), "counts": object{"requested": len(items), "success": okCount, "failure": len(items) - okCount}, "items": results}, nil
}
func (c *Catalog) versions(p object) (object, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	limit, e := intArg(p["limit"], 5000, 1, 5000)
	if e != nil {
		return nil, e
	}
	type version struct {
		songs      map[string]bool
		chartCount int
		sources    map[string]bool
	}
	all := map[string]*version{}
	query := text(p["query"])
	add := func(v, id, source string, chart bool) {
		if v == "" || !c.contains(v, query) {
			return
		}
		b := all[v]
		if b == nil {
			b = &version{map[string]bool{}, 0, map[string]bool{}}
			all[v] = b
		}
		b.songs[id] = true
		b.sources[source] = true
		if chart {
			b.chartCount++
		}
	}
	for _, s := range c.songs {
		for source, proj := range s.Projections {
			add(text(proj["version"]), s.ID, source, false)
		}
		for _, ch := range s.Charts {
			add(ch.Version, s.ID, ch.Source, true)
		}
	}
	names := []string{}
	for v := range all {
		names = append(names, v)
	}
	sort.Strings(names)
	rows := []object{}
	for _, v := range names[:min(limit, len(names))] {
		x := all[v]
		sources := []string{}
		for s := range x.sources {
			sources = append(sources, s)
		}
		sort.Strings(sources)
		rows = append(rows, object{"version": v, "song_count": len(x.songs), "chart_count": x.chartCount, "sources": sources})
	}
	years := []string{}
	for _, v := range c.latestCN {
		t := strconv.Itoa(v)
		years = append(years, t[:min(2, len(t))])
	}
	r := object{"count": len(rows), "total_matches": len(names), "criteria": object{"query": p["query"], "limit": p["limit"]}, "versions": rows, "latest_cn_versions": c.latestCN, "latest_cn_years": years}
	if len(names) > len(rows) {
		r["truncated"] = true
	}
	return r, nil
}
func (c *Catalog) today(p object, now time.Time) (object, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	qq, ok := new(big.Int).SetString(text(p["qq"]), 10)
	if !ok || qq.Sign() <= 0 || qq.BitLen() > 64 {
		return nil, fmt.Errorf("invalid qq")
	}
	off, ok := new(big.Int).SetString(text(p["offset"]), 10)
	if p["offset"] == nil {
		off = big.NewInt(0)
		ok = true
	}
	if !ok || !off.IsInt64() {
		return nil, fmt.Errorf("invalid offset")
	}
	date := now.In(time.FixedZone("UTC+8", 8*60*60))
	days := new(big.Int).Add(off, big.NewInt(int64(date.Day()+31*int(date.Month())+77)))
	h := new(big.Int).Rsh(new(big.Int).Mul(days, qq), 8)
	rp := new(big.Int).Mod(h, big.NewInt(100)).Int64()
	good, bad := []string{}, []string{}
	for _, v := range []string{"拼机", "推分", "越级", "下埋", "夜勤", "练底力", "练手法", "打旧框", "干饭", "抓绝赞", "收歌"} {
		bits := new(big.Int).And(h, big.NewInt(3)).Int64()
		if bits == 3 {
			good = append(good, v)
		} else if bits == 0 {
			bad = append(bad, v)
		}
		h.Rsh(h, 2)
	}
	pool := []*song{}
	for _, s := range c.songs {
		if slices.ContainsFunc(s.Charts, func(ch chart) bool { return ch.CN }) {
			pool = append(pool, s)
		}
	}
	if len(pool) == 0 {
		return nil, fmt.Errorf("本地曲库为空，无法生成今日舞萌。")
	}
	s := pool[new(big.Int).Mod(h, big.NewInt(int64(len(pool)))).Int64()]
	ds := []string{}
	for _, ch := range s.Charts {
		if ch.DS != nil {
			v := fmt.Sprintf("%.1f", *ch.DS)
			if !slices.Contains(ds, v) {
				ds = append(ds, v)
			}
		}
	}
	bot := text(p["botName"])
	if bot == "" {
		bot = "MaiBot"
	}
	lines := []string{fmt.Sprintf("今日人品值：%d", rp)}
	for _, v := range good {
		lines = append(lines, "宜 "+v)
	}
	for _, v := range bad {
		lines = append(lines, "忌 "+v)
	}
	lines = append(lines, bot+"提醒您：杨树森：在当前的知识水平下，以内屏为主的，可能有人品问题", "今日推荐歌曲：", "ID."+s.ID+" - "+s.Title, strings.Join(ds, "/"))
	return object{"qq": qq.String(), "rp": rp, "good": good, "bad": bad, "offset": off.Int64(), "total_candidates": len(pool), "song": object{"id": s.ID, "title": s.Title, "ds": ds}, "text": strings.Join(lines, "\n")}, nil
}
func runScoring(ctx context.Context, p object) (any, error) {
	b, e := json.Marshal(p)
	if e != nil {
		return nil, e
	}
	return scoring.Handlers()["find_score_combinations"](ctx, b)
}
func (c *Catalog) scoringLookup(ctx context.Context, p object) (any, error) {
	if p["note_totals"] != nil {
		return runScoring(ctx, p)
	}
	q := text(p["query"])
	if q == "" {
		q = text(p["song_id"])
	}
	if q == "" {
		q = text(p["title"])
	}
	if q == "" {
		return nil, fmt.Errorf("note_totals or query/song_id/title is required")
	}
	criteria := object{"query": q}
	for _, k := range []string{"level", "genre", "version", "ds", "ds_min", "ds_max", "fit_diff", "fit_diff_min", "fit_diff_max", "fit_delta", "fit_delta_min", "fit_delta_max", "fit_label", "region_has", "region_missing", "difficulty", "song_type", "artist", "charter"} {
		if p[k] != nil {
			criteria[k] = p[k]
		}
	}
	c.mu.RLock()
	matches, e := c.hits(criteria)
	if id := text(p["song_id"]); id != "" && text(p["query"]) == "" {
		matches = slices.DeleteFunc(matches, func(m hit) bool { return m.how != "id" })
	}
	if e != nil {
		c.mu.RUnlock()
		return nil, e
	}
	meta := object{"resolved": false, "calculated": false, "criteria": criteria}
	if len(matches) != 1 {
		songs := []object{}
		for _, m := range matches[:min(20, len(matches))] {
			songs = append(songs, c.songJSON(m))
		}
		c.mu.RUnlock()
		meta["songs"] = songs
		if len(matches) == 0 {
			meta["reason"] = "no_song_match"
		} else {
			meta["reason"] = "multiple_song_matches"
			meta["total_matches"] = len(matches)
			if len(matches) > 20 {
				meta["truncated"] = true
			}
		}
		return meta, nil
	}
	m := matches[0]
	charts := []chart{}
	seen := map[string]bool{}
	for _, ch := range m.charts {
		if ch.NoteCounts == nil {
			continue
		}
		k := fmt.Sprintf("%s/%d", ch.Type, ch.Index)
		if !seen[k] {
			seen[k] = true
			charts = append(charts, ch)
		}
	}
	meta["song"] = c.songJSON(m)
	c.mu.RUnlock()
	if len(charts) != 1 {
		rows := []object{}
		for _, ch := range charts[:min(20, len(charts))] {
			rows = append(rows, chartJSON(ch))
		}
		meta["charts"], meta["total_charts"] = rows, len(charts)
		if len(charts) == 0 {
			meta["reason"] = "no_chart_match"
		} else {
			meta["reason"] = "multiple_chart_matches"
		}
		return meta, nil
	}
	ch := charts[0]
	nt := map[string]int64{}
	for k, v := range ch.NoteCounts {
		if k != "total" {
			nt[k] = v
		}
	}
	meta["resolved"], meta["chart"], meta["original_note_counts"], meta["touch_scored_as_tap"] = true, chartJSON(ch), nt, nt["touch"] > 0
	scored := map[string]int64{}
	for k, v := range nt {
		scored[k] = v
	}
	scored["tap"] += scored["touch"]
	scored["touch"] = 0
	meta["note_totals"] = scored
	p["note_totals"] = scored
	r, e := runScoring(ctx, p)
	if e != nil {
		return nil, e
	}
	out := r.(object)
	out["calculated"], out["lookup"] = true, meta
	return out, nil
}

func render(name string, value any, compact bool) string {
	r, _ := value.(object)
	switch name {
	case "today_maimai":
		return text(r["text"])
	case "score_counts":
		return scoreCountsText(r)
	case "find_score_combinations":
		return combinationsText(r)
	case "search_maimai_songs", "random_maimai_songs", "list_maimai_songs_by_id":
		var lines []string
		title := map[string]string{"search_maimai_songs": "搜索结果", "random_maimai_songs": "随机结果", "list_maimai_songs_by_id": "ID 列表"}[name]
		total := r["total_matches"]
		if total == nil {
			total = r["total_candidates"]
		}
		lines = append(lines, fmt.Sprintf("%s: 返回 %v / %v", title, r["count"], total))
		for _, s := range r["songs"].([]object) {
			lines = append(lines, fmt.Sprintf("ID.%v - %v | %v | %v | BPM %v", s["id"], s["title"], s["artist"], s["genre"], s["bpm"]))
			seen := map[string]bool{}
			for _, ch := range s["matched_charts"].([]object) {
				k := fmt.Sprintf("%s %s", text(ch["chart_type"]), text(ch["difficulty"]))
				if compact && seen[k] {
					continue
				}
				seen[k] = true
				ds := "-"
				if n, ok := ch["ds"].(*float64); ok && n != nil {
					ds = fmt.Sprintf("%.2f", *n)
				}
				suffix := ""
				if !compact {
					suffix = fmt.Sprintf(" | %s | %s", text(ch["charter"]), text(ch["source_name"]))
				}
				lines = append(lines, fmt.Sprintf("  %s | Lv.%s | ds %s%s", k, text(ch["level"]), ds, suffix))
			}
		}
		return strings.Join(lines, "\n")
	case "list_maimai_versions":
		lines := []string{fmt.Sprintf("版本列表: 返回 %v / %v", r["count"], r["total_matches"])}
		for _, v := range r["versions"].([]object) {
			lines = append(lines, fmt.Sprintf("- %v | songs %v | charts %v", v["version"], v["song_count"], v["chart_count"]))
		}
		return strings.Join(lines, "\n")
	}
	bytes, e := json.MarshalIndent(value, "", "  ")
	if e != nil {
		return "无法格式化结果"
	}
	return string(bytes)
}
