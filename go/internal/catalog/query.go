package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type Handler = func(context.Context, json.RawMessage) (any, error)
type hit struct {
	song         *song
	charts       []chart
	how, matched string
	rank         int
}

func decode(raw json.RawMessage) (object, error) {
	p := object{}
	if len(raw) == 0 {
		return p, nil
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if e := d.Decode(&p); e != nil {
		return nil, fmt.Errorf("invalid tool arguments: %w", e)
	}
	if p == nil {
		p = object{}
	}
	return p, nil
}
func (c *Catalog) norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if r >= 0xff01 && r <= 0xff5e {
			r -= 0xfee0
		}
		if unicode.IsSpace(r) {
			continue
		}
		if v := c.simplified[string(r)]; v != "" {
			b.WriteString(v)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func (c *Catalog) contains(s, q string) bool { return strings.Contains(c.norm(s), c.norm(q)) }
func stringsOf(v any) []string {
	switch a := v.(type) {
	case []any:
		s := []string{}
		for _, v := range a {
			s = append(s, text(v))
		}
		return s
	case nil:
		return nil
	default:
		return []string{text(v)}
	}
}
func (c *Catalog) queryAlternatives(k string, v any) []string {
	list := stringsOf(v)
	out := append([]string(nil), list...)
	for _, a := range c.aliases {
		if a.Kind != k {
			continue
		}
		for _, v := range list {
			if c.norm(a.Alias) == c.norm(v) {
				out = append(out, a.Canonical)
			}
		}
	}
	return out
}
func (c *Catalog) textFilter(s string, v any) bool {
	for _, q := range stringsOf(v) {
		if c.contains(s, q) {
			return true
		}
	}
	return v == nil
}
func (c *Catalog) personMatch(k, s string, v any) bool {
	if v == nil {
		return true
	}
	for _, q := range c.queryAlternatives(k, v) {
		if c.contains(s, q) {
			return true
		}
	}
	return false
}
func val(v any) (float64, bool) {
	f, e := strconv.ParseFloat(text(v), 64)
	return f, e == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}
func numericFilter(value *float64, p object, field string) bool {
	for _, k := range []string{field, field + "_min", field + "_max"} {
		if p[k] != nil {
			wanted, ok := val(p[k])
			if !ok || value == nil {
				return false
			}
			n := *value
			if k == field && math.Abs(n-wanted) > 1e-8 || strings.HasSuffix(k, "_min") && n < wanted-1e-8 || strings.HasSuffix(k, "_max") && n > wanted+1e-8 {
				return false
			}
		}
	}
	return true
}
func difficulty(s string) int {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ":", "")) {
	case "basic", "绿", "綠", "bas", "0":
		return 0
	case "advanced", "黄", "黃", "adv", "1":
		return 1
	case "expert", "红", "紅", "exp", "2":
		return 2
	case "master", "紫", "mas", "3":
		return 3
	case "remaster", "白", "re", "4":
		return 4
	case "utage", "宴", "5":
		return 5
	default:
		return -1
	}
}
func difficultyName(ch chart) string {
	if ch.Type == "UTAGE" {
		return "Utage"
	}
	if ch.Index >= 0 && ch.Index < 5 {
		return []string{"Basic", "Advanced", "Expert", "Master", "Re:MASTER"}[ch.Index]
	}
	return "Utage"
}
func fit(ch chart) (*float64, string) {
	if ch.DS == nil || ch.Fit == nil {
		return nil, ""
	}
	d := *ch.DS - *ch.Fit
	if math.Abs(d) < 1e-8 {
		return &d, ""
	}
	if d > 0 {
		return &d, "虚高"
	}
	return &d, "虚低"
}
func chartType(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "standard", "sd", "st", "旧框", "舊框", "标准", "標準":
		return "ST"
	case "dx", "deluxe", "新框":
		return "DX"
	case "utage", "utage1p", "utage2p", "宴":
		return "UTAGE"
	}
	return ""
}
func region(s string, ch chart) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "cn", "china", "国服", "國服":
		return ch.CN
	case "jp", "japan", "日服":
		return ch.JP
	}
	return false
}
func (c *Catalog) chartMatch(ch chart, s *song, p object) bool {
	if p["song_type"] != nil {
		ok := false
		for _, x := range stringsOf(p["song_type"]) {
			if chartType(x) == ch.Type && (strings.ToLower(x) != "utage1p" || !ch.Buddy) && (strings.ToLower(x) != "utage2p" || ch.Buddy) {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if p["difficulty"] != nil {
		ok := false
		for _, x := range stringsOf(p["difficulty"]) {
			if ch.Type == "UTAGE" && difficulty(x) == 5 || ch.Type != "UTAGE" && difficulty(x) == ch.Index {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if p["version"] != nil && !c.textFilter(ch.Version, p["version"]) && !c.textFilter(s.Version, p["version"]) {
		return false
	}
	if p["level"] != nil && !slices.Contains(stringsOf(p["level"]), ch.Level) {
		return false
	}
	if !c.personMatch("charter", ch.Charter, p["charter"]) || !numericFilter(ch.DS, p, "ds") || !numericFilter(ch.Fit, p, "fit_diff") {
		return false
	}
	delta, label := fit(ch)
	if !numericFilter(delta, p, "fit_delta") {
		return false
	}
	if p["fit_label"] != nil && !slices.Contains(stringsOf(p["fit_label"]), label) {
		return false
	}
	for _, r := range stringsOf(p["region_has"]) {
		if !region(r, ch) {
			return false
		}
	}
	for _, r := range stringsOf(p["region_missing"]) {
		if region(r, ch) {
			return false
		}
	}
	return true
}
func (c *Catalog) songAliases(s *song) []string {
	a := append([]string{}, s.Aliases...)
	for _, e := range c.aliases {
		if e.Kind == "song" && e.ID == s.ID {
			a = append(a, e.Alias)
		}
	}
	slices.Sort(a)
	return slices.Compact(a)
}
func (c *Catalog) queryMatch(s *song, q string) (int, string, string) {
	if q == "" {
		return 0, "", ""
	}
	search := c.norm(q)
	id := strings.TrimPrefix(search, "id")
	if c.norm(s.ID) == id {
		return 0, "id", q
	}
	for _, ch := range s.Charts {
		if c.norm(ch.ID) == id {
			return 0, "id", q
		}
	}
	if c.norm(s.Title) == search {
		return 1, "title_exact", s.Title
	}
	for _, a := range c.songAliases(s) {
		if c.norm(a) == search {
			return 2, "alias_exact", a
		}
	}
	if c.contains(s.Title, q) {
		return 3, "title_substring", s.Title
	}
	for _, p := range s.Projections {
		if a := text(p["title"]); a != "" && c.contains(a, q) {
			return 3, "title_substring", a
		}
	}
	for _, a := range c.songAliases(s) {
		if c.contains(a, q) {
			return 4, "alias_substring", a
		}
	}
	return -1, "", ""
}
func (c *Catalog) hits(p object) ([]hit, error) {
	for _, k := range []string{"id", "bpm", "ds", "fit_diff", "fit_delta"} {
		for _, suffix := range []string{"", "_min", "_max"} {
			if p[k+suffix] != nil {
				if _, ok := val(p[k+suffix]); !ok {
					return nil, fmt.Errorf("invalid %s", k+suffix)
				}
			}
		}
	}
	// Dynamic tags depend on the complete Yuzu catalog; report this boundary instead
	// of silently treating tag queries as unfiltered.
	if p["tag"] != nil || p["tag_exclude"] != nil {
		return nil, fmt.Errorf("chart tag filters require Yuzu tag data")
	}
	newSource := strings.ToLower(text(p["is_new_source"]))
	if newSource != "" && newSource != "jp" && newSource != "cn" {
		return nil, fmt.Errorf("is_new_source must be cn or jp")
	}
	if newSource == "jp" && p["is_new"] != nil {
		return nil, fmt.Errorf("JP new-song filtering requires DXData")
	}
	out := []hit{}
	for _, s := range c.songs {
		idNumber, hasID := val(s.ID)
		var idptr *float64
		if hasID {
			idptr = &idNumber
		}
		if !numericFilter(idptr, p, "id") || !numericFilter(&s.BPM, p, "bpm") || !c.personMatch("artist", s.Artist, p["artist"]) || !c.textFilter(s.Genre, p["genre"]) {
			continue
		}
		if v, ok := p["is_new"].(bool); ok && v != s.New {
			continue
		}
		if v, ok := p["is_locked"].(bool); ok && v != s.Locked {
			continue
		}
		if v := text(p["released_after"]); v != "" && (s.Release == "" || s.Release < v) {
			continue
		}
		if v := text(p["released_before"]); v != "" && (s.Release == "" || s.Release > v) {
			continue
		}
		rank, how, matched := c.queryMatch(s, text(p["query"]))
		if rank < 0 {
			continue
		}
		charts := []chart{}
		for _, ch := range s.Charts {
			if c.chartMatch(ch, s, p) {
				charts = append(charts, ch)
			}
		}
		if len(charts) == 0 {
			continue
		}
		out = append(out, hit{song: s, charts: charts, how: how, matched: matched, rank: rank})
	}
	order := text(p["order"])
	if order == "desc" || order == "倒序" || order == "降序" {
		slices.Reverse(out)
	}
	sortSpec := strings.ToLower(text(p["sort"]))
	switch sortSpec {
	case "虚高", "最虚高":
		sortSpec = "fit_delta_desc"
	case "虚低", "最虚低":
		sortSpec = "fit_delta_asc"
	}
	switch sortSpec {
	case "", "id_asc", "id_desc", "id":
		if sortSpec == "id_desc" && order != "desc" {
			slices.Reverse(out)
		}
		if text(p["query"]) != "" {
			sort.SliceStable(out, func(i, j int) bool { return out[i].rank < out[j].rank })
		}
	default:
		attr := strings.TrimSuffix(strings.TrimSuffix(sortSpec, "_asc"), "_desc")
		if attr != "fit_diff" && attr != "fit_delta" && attr != "ds" && attr != "bpm" {
			return nil, fmt.Errorf("unsupported sort %q", sortSpec)
		}
		desc := !strings.HasSuffix(sortSpec, "_asc")
		score := func(h hit) *float64 {
			if attr == "bpm" {
				return &h.song.BPM
			}
			var r *float64
			for _, ch := range h.charts {
				v := ch.DS
				if attr == "fit_delta" {
					v, _ = fit(ch)
				} else if attr == "fit_diff" {
					v = ch.Fit
				}
				if v != nil && (r == nil || desc && *v > *r || !desc && *v < *r) {
					r = v
				}
			}
			return r
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := score(out[i]), score(out[j])
			if a == nil {
				return false
			}
			if b == nil {
				return true
			}
			if desc {
				return *a > *b
			}
			return *a < *b
		})
	}
	return out, nil
}
func contractType(ch chart) string {
	switch ch.Type {
	case "ST":
		return "standard"
	case "DX":
		return "dx"
	case "UTAGE":
		if ch.Buddy {
			return "utage2p"
		}
		return "utage1p"
	}
	return ch.Type
}
func chartJSON(ch chart) object {
	delta, label := fit(ch)
	var lb any
	if label != "" {
		lb = label
	}
	r := object{"chart_type": contractType(ch), "difficulty_index": ch.Index, "difficulty": difficultyName(ch), "level": ch.Level, "ds": ch.DS, "charter": ch.Charter, "source": ch.Source, "source_name": sourceName(ch.Source), "source_id": ch.ID, "music_id": idValue(ch.ID), "chart_id": ch.ChartID, "internal_id": nil, "version": ch.Version, "regions": object{"cn": ch.CN, "jp": ch.JP, "intl": false, "usa": false}, "release_date": nil, "is_buddy": ch.Buddy, "kanji": ch.Kanji, "description": ch.Description, "fit_diff": ch.Fit, "fit_delta": delta, "fit_label": lb, "fit_source_id": nil, "tags": []any{}}
	if ch.NoteCounts != nil {
		r["notes"] = ch.NoteCounts
	} else if ch.Buddy && len(ch.RawNotes) > 0 {
		r["notes"] = ch.RawNotes
	}
	if ch.Fit != nil {
		r["fit_stats"] = ch.FitStats
	}
	return r
}
func sourceName(s string) string {
	switch s {
	case "divingfish":
		return "cndivingfish"
	case "cn":
		return "lxns"
	case "official":
		return "official"
	default:
		return s
	}
}
func (c *Catalog) songJSON(h hit) object {
	s := h.song
	chartTypes, levels, ds, charts, sources, labels := []string{}, []string{}, []float64{}, []object{}, []string{}, []string{}
	sns := map[string]any{}
	cn, jp := false, false
	primary := ""
	for _, k := range []string{"cn", "official", "divingfish"} {
		if p, ok := s.Projections[k]; ok {
			labels = append(labels, k)
			sources = append(sources, sourceName(k))
			if p["source_id"] != nil {
				sns[k] = p["source_id"]
			}
			if primary == "" {
				primary = k
			}
		}
	}
	for _, ch := range s.Charts {
		cn = cn || ch.CN
		jp = jp || ch.JP
		if typ := contractType(ch); !slices.Contains(chartTypes, typ) {
			chartTypes = append(chartTypes, typ)
		}
		if !slices.Contains(levels, ch.Level) {
			levels = append(levels, ch.Level)
		}
		if ch.DS != nil && !slices.Contains(ds, *ch.DS) {
			ds = append(ds, *ch.DS)
		}
	}
	for _, ch := range h.charts {
		charts = append(charts, chartJSON(ch))
	}
	var date, image any
	if s.Release != "" {
		date = s.Release
	}
	if s.Image != "" {
		image = s.Image
	}
	out := object{"id": idValue(s.ID), "source_id": s.ID, "title": s.Title, "artist": s.Artist, "genre": s.Genre, "bpm": s.BPM, "version": s.Version, "release_date": date, "is_new": s.New, "is_locked": s.Locked, "image_name": image, "image_url": nil, "source": strings.Join(sources, "+"), "source_labels": labels, "primary_source": primary, "source_ids": sns, "source_fields": s.Projections, "available_chart_types": chartTypes, "levels": levels, "ds": ds, "aliases": c.songAliases(s), "regions": object{"cn": cn, "jp": jp, "intl": false, "usa": false}, "matched_charts": charts}
	if h.how != "" {
		field, mode, label := "title", "contains", "歌名包含"
		switch h.how {
		case "id":
			field, mode, label = "song_id", "exact", "歌曲ID命中"
		case "title_exact":
			mode, label = "exact", "歌名命中"
		case "alias_exact":
			field, mode, label = "alias", "exact", "别名命中"
		case "alias_substring":
			field, label = "alias", "别名包含"
		}
		out["match"] = object{"field": field, "label": label, "mode": mode, "value": h.matched}
	}
	return out
}
func intArg(v any, def, minValue, maxValue int) (int, error) {
	if v == nil {
		return def, nil
	}
	n, e := strconv.Atoi(text(v))
	if e != nil || n < minValue || n > maxValue {
		return 0, fmt.Errorf("number must be between %d and %d", minValue, maxValue)
	}
	return n, nil
}
func (c *Catalog) search(p object, mode string) (object, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.searchLocked(p, mode)
}
func (c *Catalog) searchLocked(p object, mode string) (object, error) {
	list, e := c.hits(p)
	if e != nil {
		return nil, e
	}
	total := len(list)
	def := total
	if mode == "list_maimai_songs_by_id" {
		def = 20
	}
	limit, e := intArg(p["limit"], def, 1, 5000)
	if e != nil {
		return nil, e
	}
	if mode == "random_maimai_songs" {
		limit, e = intArg(p["count"], 1, 1, 5000)
		if e != nil {
			return nil, e
		}
		if p["seed"] != nil {
			seed, e := strconv.ParseUint(text(p["seed"]), 10, 64)
			if e != nil {
				return nil, fmt.Errorf("invalid seed")
			}
			r := rand.New(rand.NewPCG(seed, seed+1))
			r.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		} else {
			rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		}
	}
	out := []object{}
	for _, h := range list[:min(total, limit)] {
		out = append(out, c.songJSON(h))
	}
	criteria := object{}
	for k, v := range p {
		if k != "include_raw" && k != "debug" && k != "format" {
			criteria[k] = v
		}
	}
	result := object{"count": len(out), "total_matches": total, "criteria": criteria, "songs": out}
	if mode == "random_maimai_songs" {
		delete(result, "total_matches")
		result["total_candidates"] = total
	}
	if total > len(out) && mode != "random_maimai_songs" {
		result["truncated"] = true
	}
	return result, nil
}
