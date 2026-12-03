package catalog

import (
	"fmt"
	"sort"
	"strings"
)

func scalar(v any) string {
	if v == nil {
		return "-"
	}
	switch k := v.(type) {
	case bool:
		if k {
			return "True"
		}
		return "False"
	case *float64:
		if k == nil {
			return "-"
		}
		return fmt.Sprint(*k)
	default:
		return text(v)
	}
}
func pairs(m object, format string) string {
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []string{}
	for _, k := range keys {
		out = append(out, fmt.Sprintf(format, k, scalar(m[k])))
	}
	return strings.Join(out, ", ")
}
func scoreCountsText(r object) string {
	totals, _ := r["totals"].(object)
	lines := []string{"计分结果:"}
	for _, k := range []string{"oldscore", "oldacc", "dxscore", "dxacc", "base", "break_bonus"} {
		val := scalar(totals[k])
		if pct, ok := totals[k].(object); ok {
			val = fmt.Sprintf("%s floor / %s half-up (raw %s)", scalar(pct["display_floor"]), scalar(pct["display_half_up"]), scalar(pct["raw"]))
		}
		lines = append(lines, "- "+k+": "+val)
	}
	if m, ok := r["note_totals"].(object); ok {
		lines = append(lines, "物量: "+pairs(m, "%s %s"))
	}
	if rows, ok := r["rows"].([]object); ok {
		for _, row := range rows[:min(20, len(rows))] {
			c := row["contribution"].(object)
			lines = append(lines, fmt.Sprintf("- %s.%s x%s: oldscore %s, dxscore %s, base %s, bonus %s", scalar(row["note_type"]), scalar(row["judgment"]), scalar(row["count"]), scalar(c["oldscore"]), scalar(c["dxscore"]), scalar(c["base"]), scalar(c["break_bonus"])))
		}
		if len(rows) > 20 {
			lines = append(lines, fmt.Sprintf("... 还有 %d 行明细未展开", len(rows)-20))
		}
	}
	return strings.Join(lines, "\n")
}
func combinationsText(r object) string {
	if r["resolved"] == false {
		lines := []string{"未计算: " + scalar(r["reason"])}
		if criteria, ok := r["criteria"].(object); ok {
			lines = append(lines, "条件: "+pairs(criteria, "%s=%s"))
		}
		if songs, ok := r["songs"].([]object); ok && len(songs) > 0 {
			lines = append(lines, "候选歌曲:")
			for _, s := range songs {
				charts, _ := s["matched_charts"].([]object)
				lines = append(lines, fmt.Sprintf("- %s | ID %s | charts %d", scalar(s["title"]), scalar(s["id"]), len(charts)))
			}
		}
		if charts, ok := r["charts"].([]object); ok && len(charts) > 0 {
			lines = append(lines, "候选谱面:")
			for _, c := range charts {
				lines = append(lines, fmt.Sprintf("- %s %s Lv %s ds %s | %s", strings.ToUpper(scalar(c["chart_type"])), scalar(c["difficulty"]), scalar(c["level"]), scalar(c["ds"]), scalar(c["charter"])))
			}
		}
		return strings.Join(lines, "\n")
	}
	trunc := r["truncated"]
	if trunc == nil {
		trunc = false
	}
	mode := scalar(r["score_mode"])
	matchCount := r["matching_score_count"]
	if matchCount == nil {
		matchCount = r["matching_"+mode+"_count"]
	}
	lines := []string{fmt.Sprintf("反查结果: found=%s mode=%s truncated=%s", scalar(r["found"]), mode, scalar(trunc)), fmt.Sprintf("匹配分数数: %s; 返回组合: %s; 组合总数: %s", scalar(matchCount), scalar(r["returned_solution_count"]), scalar(r["matching_combination_count"]))}
	if lookup, ok := r["lookup"].(object); ok {
		song, _ := lookup["song"].(object)
		chart, _ := lookup["chart"].(object)
		lines = append(lines, fmt.Sprintf("谱面: %s ID %s | %s %s Lv %s ds %s", scalar(song["title"]), scalar(song["id"]), strings.ToUpper(scalar(chart["chart_type"])), scalar(chart["difficulty"]), scalar(chart["level"]), scalar(chart["ds"])))
	}
	if m, ok := r["target_range"].(object); ok {
		lines = append(lines, "目标: "+pairs(m, "%s=%s"))
	}
	if m, ok := r["shortcut_constraints"].(object); ok {
		lines = append(lines, "快捷约束: "+pairs(m, "%s=%s"))
	}
	solutions, _ := r["solutions"].([]object)
	for i, s := range solutions {
		score := s["score"]
		if m, ok := s[mode].(object); ok && score == nil {
			score = m["display_floor"]
		}
		parts := []string{}
		if counts, ok := s["counts"].(object); ok {
			for _, k := range []string{"break", "hold", "slide", "tap", "touch"} {
				if row, ok := counts[k].(map[string]int64); ok && len(row) > 0 {
					m := object{}
					for k, v := range row {
						m[k] = v
					}
					parts = append(parts, k+"("+pairs(m, "%s:%s")+")")
				}
			}
		}
		line := "-"
		if len(parts) > 0 {
			line = strings.Join(parts, "; ")
		}
		lines = append(lines, fmt.Sprintf("%d. score=%s counts: %s", i+1, scalar(score), line))
	}
	if len(solutions) == 0 {
		lines = append(lines, "没有找到满足条件的判定组合。")
	}
	return strings.Join(lines, "\n")
}
