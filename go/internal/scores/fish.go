package scores

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (s *Service) fishURL(game, path string) (string, error) {
	return endpoint(s.c.DivingFishURL, game+"/"+strings.TrimLeft(path, "/"))
}
func (s *Service) fishToken(ctx context.Context, id, scope string, ms int) (string, error) {
	if s.c.DivingFishClientID == "" || s.c.DivingFishClientSecret == "" {
		return "", errors.New("请配置 DIVING_FISH_CLIENT_ID 和 DIVING_FISH_CLIENT_SECRET 后使用已授权的水鱼账号")
	}
	if !allowsProtectedURL(s.c.DivingFishAuthURL) || !allowsProtectedURL(s.c.DivingFishURL) {
		return "", errors.New("水鱼 OAuth 仅允许 HTTPS 或本地测试地址")
	}
	hash := sha256.Sum256([]byte(s.c.DivingFishClientID + ":" + id))
	ref := fmt.Sprintf("ref:%x", hash)
	key := scope + ":" + ref
	s.mu.Lock()
	t := s.fishTokens[key]
	s.mu.Unlock()
	if t.Access != "" && time.Until(t.Expires) > 10*time.Second {
		return t.Access, nil
	}
	data, _, _, e := s.request(ctx, "POST", s.c.DivingFishAuthURL, nil, url.Values{"grant_type": {"urn:diving-fish:params:oauth:grant-type:on-behalf-of"}, "client_id": {s.c.DivingFishClientID}, "client_secret": {s.c.DivingFishClientSecret}, "scope": {scope}, "subject": {ref}}, nil, ms)
	if e != nil {
		return "", e
	}
	t, e = decodeToken(data)
	if e != nil {
		return "", e
	}
	s.mu.Lock()
	s.fishTokens[key] = t
	s.mu.Unlock()
	return t.Access, nil
}
func (s *Service) invalidateFishToken(sent string, e error) {
	var response *HTTPError
	if sent == "" || !errors.As(e, &response) || response.Status != 401 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, t := range s.fishTokens {
		if t.Access == sent {
			delete(s.fishTokens, k)
		}
	}
}
func (s *Service) lookup(a Args) (Args, error) {
	q, u, t := str(a["qq"]), str(a["username"]), str(a["target"])
	if (b(q != "") + b(u != "") + b(t != "")) != 1 {
		return nil, errors.New("请提供 qq、username 或 target 之一")
	}
	if t != "" {
		if validQQ(t) {
			q = t
		} else {
			matches := s.findIdentity(t, str(a["groupId"]), 2)
			if len(matches) > 1 && matches[0]["matchScore"] == matches[1]["matchScore"] {
				return nil, errors.New("QQ 昵称匹配多个帐号，请明确 QQ")
			}
			if len(matches) >= 1 {
				q = str(matches[0]["qq"])
			} else {
				u = t
			}
		}
	}
	if q != "" {
		if !validQQ(q) {
			return nil, errors.New("QQ 必须是有效数字字符串")
		}
		return Args{"qq": q}, nil
	}
	return Args{"username": u}, nil
}
func b(v bool) int {
	if v {
		return 1
	}
	return 0
}
func validQQ(id string) bool {
	if id == "" || len(id) > 20 {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
func timeout(a Args) int { return bounded(a, "timeoutMs", 10000, 1000, 30000) }
func one(a Args, ks ...string) any {
	for _, k := range ks {
		if v, ok := a[k]; ok && v != nil {
			return v
		}
	}
	return nil
}
func player(p Args) Args {
	rating := p["rating"]
	return Args{"nickname": p["nickname"], "username": p["username"], "rating": rating, "actualRating": rating, "additionalRating": one(p, "additional_rating", "additionalRating"), "plate": p["plate"]}
}
func sourcePreference(l Args) Args {
	return Args{"qq": l["qq"], "preferredSource": "sy", "preferredSourceLabel": "水鱼", "usedSource": "sy", "usedSourceLabel": "水鱼", "explicitSource": false}
}
func difficulty(v any) string {
	switch strings.ToLower(strings.TrimSpace(str(v))) {
	case "0", "绿", "basic":
		return "Basic"
	case "1", "黄", "advanced":
		return "Advanced"
	case "2", "红", "expert":
		return "Expert"
	case "3", "紫", "master":
		return "Master"
	case "4", "白", "re:master", "remaster", "re:master+":
		return "Re:MASTER"
	case "5", "宴", "utage", "宴会場":
		return "Utage"
	}
	return str(v)
}
func chartType(v any) string {
	switch strings.ToLower(str(v)) {
	case "sd", "standard":
		return "SD"
	case "宴", "宴会場", "utage":
		return "Utage"
	case "dx", "deluxe":
		return "DX"
	}
	return str(v)
}
func (s *Service) song(id string) Args {
	for _, p := range s.catalog {
		if str(p["id"]) == id {
			return p
		}
	}
	return nil
}
func (s *Service) chart(raw Args, meta bool) Args {
	id := one(raw, "song_id", "songId", "music_id", "musicId", "id")
	song := s.song(str(id))
	idx := one(raw, "level_index", "levelIndex", "difficulty", "level_idx")
	diff := difficulty(one(raw, "level_label", "levelLabel"))
	if diff == "" {
		diff = difficulty(idx)
	}
	gen := chartType(one(raw, "type", "chart_type", "chartType"))
	if gen == "" {
		gen = chartType(song["type"])
	}
	if gen == "Utage" || diff == "Utage" {
		gen = "DX"
		diff = "Utage"
		idx = nil
	}
	bi := asMap(song["basic_info"])
	title := one(raw, "title")
	if title == nil {
		title = song["title"]
	}
	out := Args{"title": title, "type": gen, "level": raw["level"], "levelLabel": diff, "levelIndex": idx, "ds": raw["ds"], "achievements": one(raw, "achievements", "achievement"), "dxScore": one(raw, "dxScore", "dx_score"), "fc": raw["fc"], "fs": raw["fs"], "ra": raw["ra"], "rate": raw["rate"], "songId": id, "version": first(str(raw["version"]), str(bi["from"])), "isNew": bi["is_new"] == true}
	if idx != nil {
		i := int(num(idx))
		ds := asList(song["ds"])
		levels := asList(song["level"])
		if i >= 0 && i < len(ds) && out["ds"] == nil {
			out["ds"] = ds[i]
		}
		if i >= 0 && i < len(levels) && out["level"] == nil {
			out["level"] = levels[i]
		}
		if meta {
			lst := asList(asMap(s.catalogStats["charts"])[str(id)])
			out["fitDiff"] = nil
			out["fitDelta"] = nil
			out["fitLabel"] = nil
			if i >= 0 && i < len(lst) {
				if fd := asMap(lst[i])["fit_diff"]; fd != nil {
					fit := math.Round(num(fd)*100) / 100
					out["fitDiff"] = fit
					if out["ds"] != nil {
						d := math.Round((num(out["ds"])-fit)*100) / 100
						out["fitDelta"] = d
						label := "持平"
						if d > 0 {
							label = "虚高"
						} else if d < 0 {
							label = "虚低"
						}
						out["fitLabel"] = label
					}
				}
			}
		}
	} else if meta {
		out["fitDiff"] = nil
		out["fitDelta"] = nil
		out["fitLabel"] = nil
	}
	return out
}
func (s *Service) charts(r []any, meta bool) []Args {
	out := make([]Args, 0, len(r))
	for _, v := range r {
		if m := asMap(v); m != nil {
			out = append(out, s.chart(m, meta))
		}
	}
	return out
}
func sumRA(s []Args) int {
	r := 0
	for _, m := range s {
		r += int(num(m["ra"]))
	}
	return r
}
func (s *Service) b50Result(a, l, p Args, sd, dx []Args, meta bool, ep string) Args {
	n := len(sd) + len(dx)
	matched := 0
	for _, list := range [][]Args{sd, dx} {
		for _, x := range list {
			if x["fitDiff"] != nil {
				matched++
			}
		}
	}
	metaInfo := Args{"source": "catalog", "available": meta, "matched": matched, "missing": n - matched}
	if meta {
		metaInfo["requested"] = n
	} else {
		metaInfo["skipped"] = true
	}
	r := Args{"source": "diving-fish", "endpoint": ep, "requestedAt": now(), "lookup": l, "player": p, "identity": s.identityFor(str(l["qq"]), str(a["groupId"])), "counts": Args{"sd": len(sd), "dx": len(dx), "total": n}, "ratingBreakdown": Args{"sd": sumRA(sd), "dx": sumRA(dx), "total": sumRA(sd) + sumRA(dx)}, "charts": Args{"sd": sd, "dx": dx}, "chartMetadata": metaInfo, "sourcePreference": sourcePreference(l)}
	if meta {
		r["fitIndex"] = fitIndex(sd, dx)
	}
	return r
}
func fitSection(rows []Args) Args {
	out := Args{"virtualRating": nil, "virtualRatio": nil, "weightedAvgFitDelta": nil, "counted": 0, "missing": len(rows), "totalRa": nil}
	var count, total, vr int
	weighted := 0.0
	for _, r := range rows {
		actual := one(r, "originalRa", "ra")
		if actual == nil || num(r["ds"]) == 0 || r["fitDiff"] == nil || r["achievements"] == nil || r["levelLabel"] == "Utage" {
			continue
		}
		ar := int(num(actual))
		total += ar
		vr += ar - fitRA(num(r["fitDiff"]), num(r["achievements"]))
		weighted += num(r["fitDelta"]) * float64(ar)
		count++
	}
	if count > 0 {
		out["virtualRating"] = vr
		out["totalRa"] = total
	}
	if total > 0 {
		out["virtualRatio"] = float64(vr) * 100 / float64(total)
		out["weightedAvgFitDelta"] = weighted / float64(total)
	}
	out["counted"] = count
	out["missing"] = len(rows) - count
	return out
}
func fitIndex(sd, dx []Args) Args {
	all := fitSection(append(append([]Args{}, sd...), dx...))
	var label any
	if ratio, ok := all["virtualRatio"].(float64); ok {
		switch {
		case ratio > 1:
			label = "明显虚高（水）"
		case ratio > 0.2:
			label = "略微虚高"
		case ratio < -1:
			label = "明显虚低（硬实力）"
		case ratio < -0.2:
			label = "略微虚低"
		default:
			label = "基本持平"
		}
	}
	return Args{"available": label != nil, "label": label, "b50": all, "b35": fitSection(sd), "b15": fitSection(dx)}
}
func metadata(a Args) bool {
	if v, ok := a["includeChartMetadata"].(bool); ok {
		return v
	}
	return true
}
func (s *Service) queryB50(ctx context.Context, a Args) (any, error) {
	l, e := s.lookup(a)
	if e != nil {
		return nil, e
	}
	dest, _ := s.fishURL("maimaidxprober", "/query/player")
	body := clone(l)
	body["b50"] = true
	raw, _, _, e := s.request(ctx, "POST", dest, nil, body, nil, timeout(a))
	if e != nil {
		return nil, e
	}
	p := asMap(raw)
	c := asMap(p["charts"])
	sd, dx := asList(c["sd"]), asList(c["dx"])
	if sd == nil || dx == nil {
		return nil, errors.New("水鱼 B50 响应缺少谱面列表")
	}
	sdRows, dxRows := s.charts(sd, metadata(a)), s.charts(dx, metadata(a))
	for _, rows := range [][]Args{sdRows, dxRows} {
		sortCharts(rows)
	}
	if len(sdRows) > 35 {
		sdRows = sdRows[:35]
	}
	if len(dxRows) > 15 {
		dxRows = dxRows[:15]
	}
	out := s.b50Result(a, l, player(p), sdRows, dxRows, metadata(a), "/query/player")
	if yes(a, "includeRaw") {
		out["raw"] = redact(p)
	}
	return out, nil
}
func sortCharts(rows []Args) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		for _, k := range []string{"ra", "achievements", "fitDiff", "ds"} {
			if num(a[k]) != num(b[k]) {
				return num(a[k]) > num(b[k])
			}
		}
		return str(a["songId"])+":"+str(a["levelIndex"]) < str(b["songId"])+":"+str(b["levelIndex"])
	})
}
func (s *Service) queryBatch(ctx context.Context, a Args) (any, error) {
	q := asList(a["qqs"])
	if len(q) == 0 || len(q) > 500 {
		return nil, errors.New("qqs 必须包含 1 到 500 个 QQ")
	}
	for _, id := range q {
		if !validQQ(str(id)) {
			return nil, errors.New("qqs 包含无效 QQ")
		}
	}
	results := make([]Args, len(q))
	sem := make(chan struct{}, bounded(a, "maxConcurrency", 1, 1, 20))
	var wg sync.WaitGroup
	delay := time.Duration(bounded(a, "queryDelayMs", 250, 0, 10000)) * time.Millisecond
	for i, id := range q {
		if i != 0 && delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				wg.Wait()
				return nil, ctx.Err()
			}
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return nil, ctx.Err()
		}
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			defer func() { <-sem }()
			params := clone(a)
			params["qq"] = id
			if _, ok := params["includeChartMetadata"]; !ok {
				params["includeChartMetadata"] = yes(a, "includeSummaries") || hasFilters(a)
			}
			v, e := s.queryB50(ctx, params)
			item := Args{"qq": id, "ok": e == nil, "player": nil, "rating": nil, "b50Rating": nil, "fitIndex": nil, "result": v, "summary": nil, "error": nil}
			if e != nil {
				item["error"] = Args{"message": e.Error()}
			} else {
				value := asMap(v)
				item["player"] = value["player"]
				item["rating"] = asMap(value["player"])["rating"]
				item["b50Rating"] = asMap(value["ratingBreakdown"])["total"]
				if fit := asMap(value["fitIndex"]); fit != nil {
					section := asMap(fit["b50"])
					label := fit["label"]
					if label == nil {
						label = "数据不足"
					}
					item["fitIndex"] = Args{"available": fit["available"], "label": label, "virtualRating": section["virtualRating"], "virtualRatio": section["virtualRatio"], "counted": section["counted"], "missing": section["missing"]}
				}
				if yes(a, "includeSummaries") {
					item["summary"] = summary(value, params)
				}
			}
			results[i] = item
		}(i, str(id))
	}
	wg.Wait()
	n := 0
	for _, r := range results {
		if r["ok"] == true {
			n++
		}
	}
	return Args{"source": "diving-fish", "endpoint": "/query/player", "requestedAt": now(), "counts": Args{"requested": len(q), "success": n, "failure": len(q) - n}, "results": results}, nil
}

var ranges = []string{"ds", "achievement", "ra", "fitDiff", "fitDelta"}

func hasFilters(a Args) bool {
	for _, k := range []string{"level", "difficulty", "fitLabel", "sortBy", "sortOrder"} {
		if str(a[k]) != "" {
			return true
		}
	}
	for _, k := range ranges {
		if a[k+"Min"] != nil || a[k+"Max"] != nil {
			return true
		}
	}
	return false
}
func filterChart(c, a Args) bool {
	if v := str(a["level"]); v != "" && str(c["level"]) != v {
		return false
	}
	if v := str(a["difficulty"]); v != "" && str(c["levelLabel"]) != difficulty(v) {
		return false
	}
	if v := str(a["fitLabel"]); v != "" && str(c["fitLabel"]) != v {
		return false
	}
	for _, k := range ranges {
		target := k
		if k == "achievement" {
			target = "achievements"
		}
		for _, suffix := range []string{"Min", "Max"} {
			if n := a[k+suffix]; n != nil && (c[target] == nil || (suffix == "Min" && num(c[target]) < num(n)) || (suffix == "Max" && num(c[target]) > num(n))) {
				return false
			}
		}
	}
	return true
}
func summary(r, a Args) string {
	c := asMap(r["charts"])
	var rows []Args
	switch str(a["section"]) {
	case "b35", "sd", "old":
		rows = append(rows, c["sd"].([]Args)...)
	case "b15", "dx", "new":
		rows = append(rows, c["dx"].([]Args)...)
	default:
		rows = append(rows, c["sd"].([]Args)...)
		rows = append(rows, c["dx"].([]Args)...)
	}
	field := first(str(a["sortBy"]), "ra")
	if field == "default" {
		field = "ra"
	}
	if field == "achievement" {
		field = "achievements"
	}
	asc := str(a["sortOrder"]) == "asc"
	sort.SliceStable(rows, func(i, j int) bool {
		if !asc {
			i, j = j, i
		}
		if field == "title" {
			return str(rows[i][field]) < str(rows[j][field])
		}
		return num(rows[i][field]) < num(rows[j][field])
	})
	n := bounded(a, "topN", 50, 0, 50)
	p := asMap(r["player"])
	lines := []string{fmt.Sprintf("%s B50 | Rating %v", first(str(p["nickname"]), str(p["username"])), asMap(r["ratingBreakdown"])["total"])}
	for _, v := range rows {
		if n == 0 {
			break
		}
		if filterChart(v, a) {
			lines = append(lines, fmt.Sprintf("%s %s %s %s%% RA %s", str(v["title"]), str(v["type"]), str(v["levelLabel"]), str(v["achievements"]), str(v["ra"])))
			n--
		}
	}
	return strings.Join(lines, "\n")
}
func (s *Service) records(ctx context.Context, a, l Args, path string, q url.Values) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout(a))*time.Millisecond)
	defer cancel()
	id := first(str(l["qq"]), str(l["username"]))
	token, e := s.fishToken(ctx, id, "prober.records.read", timeout(a))
	if e != nil {
		return nil, e
	}
	d, _ := s.fishURL("maimaidxprober", path)
	method := "GET"
	var body any
	if path == "/player/plate" {
		method = "POST"
		body = Args{"version": q["version"]}
		q = nil
	}
	v, _, _, e := s.request(ctx, method, d, q, body, map[string]string{"Authorization": "Bearer " + token}, timeout(a))
	s.invalidateFishToken(token, e)
	return v, e
}
func recordList(raw any) []any {
	if l := asList(raw); l != nil {
		return l
	}
	p := asMap(raw)
	if d := p["data"]; d != nil {
		if l := recordList(d); l != nil {
			return l
		}
	}
	return asList(one(p, "records", "verlist", "scores"))
}
func (s *Service) queryRecords(ctx context.Context, a Args) (any, error) {
	l, e := s.lookup(a)
	if e != nil {
		return nil, e
	}
	path := "/player/records"
	raw, e := s.records(ctx, a, l, path, nil)
	if e != nil {
		return nil, e
	}
	return s.formatRecords(a, l, path, raw)
}
func (s *Service) formatRecords(a, l Args, path string, raw any) (Args, error) {
	records := recordList(raw)
	if records == nil {
		return nil, errors.New("水鱼响应缺少成绩列表")
	}
	rows := s.charts(records, true)
	out := make([]Args, 0, len(rows))
	var plate map[string]bool
	if name := str(a["plate"]); name != "" {
		plate = s.plate(name)
		if len(plate) == 0 {
			return nil, errors.New("未找到该牌子")
		}
	}
	versions := map[string]bool{}
	for _, v := range asList(a["version"]) {
		versions[str(v)] = true
	}
	for _, c := range rows {
		if len(plate) > 0 && !plate[str(c["songId"])] {
			continue
		}
		if len(versions) > 0 && !versions[str(c["version"])] {
			continue
		}
		if id := str(a["musicId"]); id != "" && str(c["songId"]) != id {
			continue
		}
		if lv := str(a["level"]); lv != "" && str(c["level"]) != lv {
			continue
		}
		out = append(out, c)
	}
	r := Args{"source": "diving-fish", "endpoint": path, "requestedAt": now(), "lookup": l, "player": player(asMap(raw)), "identity": s.identityFor(str(l["qq"]), str(a["groupId"])), "counts": Args{"total": len(rows), "filtered": len(out)}, "records": out, "sourcePreference": sourcePreference(l)}
	if len(plate) > 0 {
		r["plate"] = Args{"name": str(a["plate"]), "server": "cn", "songCount": len(plate)}
	}
	if yes(a, "includeRaw") {
		r["raw"] = redact(raw)
	}
	return r, nil
}
func (s *Service) plate(n string) map[string]bool {
	p := Args{}
	_ = loadFile(filepathFor(s.c.DataDir, "maimaidxplate.json"), &p)
	m := map[string]bool{}
	for k, v := range asMap(p["content"]) {
		for _, name := range strings.Split(k, "&") {
			if name == n {
				for _, i := range asList(v) {
					m[str(i)] = true
				}
			}
		}
	}
	return m
}
func filepathFor(base, n string) string { return strings.TrimRight(base, "/") + "/" + n }
func fitRA(ds, ach float64) int {
	borders := []float64{100.5, 100, 99.5, 99, 98, 97, 94, 90, 80, 75, 70, 60, 50, 40, 30, 20, 10, 0}
	weights := []float64{22.4, 21.6, 21.1, 20.8, 20.3, 20, 16.8, 15.2, 13.6, 12, 11.2, 9.6, 8, 6.4, 4.8, 3.2, 1.6, 0}
	for i, b := range borders {
		if ach >= b {
			return int(math.Floor(ds*math.Min(ach, 100.5)*weights[i]/100 + 1e-9))
		}
	}
	return 0
}
func (s *Service) queryComputed(ctx context.Context, a Args) (any, error) {
	l, e := s.lookup(a)
	if e != nil {
		return nil, e
	}
	raw, e := s.records(ctx, a, l, "/player/records", nil)
	if e != nil {
		return nil, e
	}
	rec := recordList(raw)
	if rec == nil {
		return nil, errors.New("水鱼响应缺少成绩列表")
	}
	charts := s.charts(rec, true)
	skipped := Args{"nonScoreType": 0, "missingRating": 0, "missingFitDiff": 0, "duplicateLowerRa": 0}
	latest := ""
	for _, song := range s.catalog {
		bi := asMap(song["basic_info"])
		if bi["is_new"] == true {
			latest = str(bi["from"])
		}
	}
	best := map[string]Args{}
	for _, c := range charts {
		if str(c["levelLabel"]) == "Utage" {
			skipped["nonScoreType"] = skipped["nonScoreType"].(int) + 1
			continue
		}
		if c["ra"] == nil || c["achievements"] == nil {
			skipped["missingRating"] = skipped["missingRating"].(int) + 1
			continue
		}
		if c["fitDiff"] == nil {
			skipped["missingFitDiff"] = skipped["missingFitDiff"].(int) + 1
			continue
		}
		c["originalRa"] = c["ra"]
		c["ra"] = fitRA(num(c["fitDiff"]), num(c["achievements"]))
		c["fittedRa"] = c["ra"]
		c["ratingBase"] = "fitDiff"
		k := str(c["songId"]) + ":" + str(c["levelIndex"]) + ":" + str(c["type"])
		if p, ok := best[k]; ok {
			skipped["duplicateLowerRa"] = skipped["duplicateLowerRa"].(int) + 1
			if num(p["ra"]) >= num(c["ra"]) {
				continue
			}
		}
		best[k] = c
	}
	sd, dx := []Args{}, []Args{}
	for _, c := range best {
		if c["isNew"] == true || latest != "" && c["version"] == latest {
			dx = append(dx, c)
		} else {
			sd = append(sd, c)
		}
	}
	for _, p := range [][]Args{sd, dx} {
		sort.Slice(p, func(i, j int) bool {
			if num(p[i]["ra"]) != num(p[j]["ra"]) {
				return num(p[i]["ra"]) > num(p[j]["ra"])
			}
			return str(p[i]["songId"])+":"+str(p[i]["levelIndex"]) < str(p[j]["songId"])+":"+str(p[j]["levelIndex"])
		})
	}
	if len(sd) > 35 {
		sd = sd[:35]
	}
	if len(dx) > 15 {
		dx = dx[:15]
	}
	p := player(asMap(raw))
	p["actualRating"] = p["rating"]
	p["rating"] = sumRA(sd) + sumRA(dx)
	o := s.b50Result(a, l, p, sd, dx, true, "/player/records")
	cv := []string{}
	if latest != "" && len(dx) > 0 {
		cv = append(cv, latest)
	}
	o["computedB50"] = Args{"source": "playerRecords", "ratingSource": "catalog fitDiff", "versionSource": "latest diving-fish basic_info.from", "currentVersions": cv, "recordCount": len(rec), "eligibleCount": len(best), "sdCandidateCount": len(sd), "dxCandidateCount": len(dx), "skipped": skipped, "actualRating": p["actualRating"], "computedRating": p["rating"]}
	if yes(a, "includeRaw") {
		o["raw"] = redact(raw)
	}
	return o, nil
}
func (s *Service) lookupSongs(q, t, d string) []Args {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	best := 0
	var out []Args
	for _, v := range s.catalog {
		typ := chartType(v["type"])
		if t != "" && typ != chartType(t) {
			continue
		}
		if d != "" {
			idx := -1
			for i, name := range []string{"Basic", "Advanced", "Expert", "Master", "Re:MASTER", "Utage"} {
				if name == difficulty(d) {
					idx = i
				}
			}
			if idx >= 0 && idx != 5 && len(asList(v["level"])) <= idx {
				continue
			}
			if idx == 5 && str(asMap(v["basic_info"])["genre"]) != "宴会場" {
				continue
			}
		}
		title := strings.ToLower(str(v["title"]))
		rank := 0
		if str(v["id"]) == q || title == q {
			rank = 2
		} else if strings.Contains(title, q) {
			rank = 1
		}
		for _, a := range s.aliases[str(v["id"])] {
			if strings.EqualFold(a, q) && rank < 2 {
				rank = 2
			}
		}
		if rank == 0 || rank < best {
			continue
		}
		if rank > best {
			out = nil
			best = rank
		}
		out = append(out, v)
	}
	return out
}
func (s *Service) songResult(a, l Args, id any, raw any) (Args, error) {
	rec := recordList(raw)
	if rec == nil {
		return nil, errors.New("水鱼响应缺少成绩列表")
	}
	rows := []Args{}
	for _, c := range s.charts(rec, true) {
		if str(c["songId"]) == str(id) && (str(a["difficulty"]) == "" || str(c["levelLabel"]) == difficulty(a["difficulty"])) {
			rows = append(rows, c)
		}
	}
	var first any
	if len(rows) > 0 {
		first = rows[0]
	}
	o := Args{"source": "diving-fish", "operation": "maimai_dev_player_records_get", "endpoint": "/player/records", "status": 200, "url": nil, "lookup": l, "identity": s.identityFor(str(l["qq"]), str(a["groupId"])), "player": player(asMap(raw)), "musicId": id, "requestedAt": now(), "record": first, "records": rows}
	if yes(a, "includeRaw") {
		o["raw"] = redact(raw)
	}
	return o, nil
}
func (s *Service) querySong(ctx context.Context, a Args) (any, error) {
	l, e := s.lookup(a)
	if e != nil {
		return nil, e
	}
	id := a["musicId"]
	if str(id) == "" {
		songs := s.lookupSongs(str(a["songQuery"]), str(a["songType"]), str(a["difficulty"]))
		if len(songs) != 1 {
			return nil, errors.New("曲目未找到或有多个结果，请明确 musicId")
		}
		id = songs[0]["id"]
	}
	raw, e := s.records(ctx, a, l, "/player/records", nil)
	if e != nil {
		return nil, e
	}
	return s.songResult(a, l, id, raw)
}
func (s *Service) querySongByName(ctx context.Context, a Args) (any, error) {
	l, e := s.lookup(a)
	if e != nil {
		return nil, e
	}
	q := str(a["songQuery"])
	songs := s.lookupSongs(q, str(a["songType"]), str(a["difficulty"]))
	if len(songs) == 0 {
		return nil, errors.New("曲库未找到该曲")
	}
	title := str(songs[0]["title"])
	for _, x := range songs {
		if str(x["title"]) != title {
			return nil, errors.New("查询匹配多首曲目，请提供完整曲名或 ID")
		}
	}
	raw, e := s.records(ctx, a, l, "/player/records", nil)
	if e != nil {
		return nil, e
	}
	items := []Args{}
	ids := []any{}
	types := []string{}
	args := clone(a)
	delete(args, "includeRaw")
	for _, x := range songs {
		id := x["id"]
		if n, e := strconv.Atoi(str(id)); e == nil {
			id = n
		}
		v, e := s.songResult(args, l, id, raw)
		if e != nil {
			return nil, e
		}
		v["sourcePreference"] = sourcePreference(l)
		ids = append(ids, id)
		types = append(types, strings.ToLower(str(x["type"])))
		items = append(items, Args{"musicId": id, "ok": true, "result": v, "error": nil, "text": nil})
	}
	requested := l
	if a["target"] != nil {
		requested = Args{"target": a["target"]}
	}
	r := Args{"source": "maimai-score-query", "requestedAt": now(), "lookup": requested, "songQuery": q, "selectedSong": Args{"id": ids[0], "sourceId": ids[0], "title": title, "artist": asMap(songs[0]["basic_info"])["artist"], "source": "diving-fish", "availableChartTypes": types, "aliases": s.aliases[str(songs[0]["id"])]}, "selection": Args{"method": "exact"}, "musicIds": ids, "counts": Args{"requested": len(ids), "success": len(ids), "failure": 0}, "scores": items}
	if yes(a, "includeRaw") {
		r["raw"] = redact(raw)
	}
	return r, nil
}
