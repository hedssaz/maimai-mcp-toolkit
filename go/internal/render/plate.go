package render

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type plateSpec struct{ version, plan, server string }

func parsePlate(a fields, defaults plateSpec) plateSpec {
	if v := str(a, "version"); v != "" {
		defaults.version = v
	}
	if v := str(a, "plan"); v != "" {
		defaults.plan = v
	}
	if v := str(a, "server"); v != "" {
		defaults.server = strings.ToLower(v)
	}
	if defaults.server == "" {
		defaults.server = "cn"
	}
	switch defaults.plan {
	case "fc":
		defaults.plan = "极"
	case "sss":
		defaults.plan = "将"
	case "ap":
		defaults.plan = "神"
	case "fsd":
		defaults.plan = "舞舞"
	}
	return defaults
}
func (s *Service) plate(ctx context.Context, name string, a fields) (any, error) {
	many := strings.HasSuffix(name, "_batch")
	progress := strings.Contains(name, "progress")
	def := parsePlate(a, plateSpec{})
	queue := []plateSpec{def}
	if many {
		items := array(a["items"])
		if len(items) == 0 {
			for _, v := range array(a["versions"]) {
				items = append(items, fields{"version": v})
			}
		}
		if len(items) == 0 || len(items) > 50 {
			return nil, errors.New("牌子批量数量必须为 1 至 50")
		}
		queue = nil
		for _, v := range items {
			queue = append(queue, parsePlate(object(v), def))
		}
	}
	songs, e := s.songs()
	if e != nil {
		return nil, e
	}
	byID := map[string]song{}
	for _, v := range songs {
		byID[v.ID] = v
	}
	scores, e := s.records(ctx, a)
	if e != nil {
		return nil, e
	}
	hist := indexRecords(scores)
	data := map[string]fields{}
	player := str(a, "username")
	if player == "" {
		player = "您"
	}
	var results, images, fail []fields
	for j, p := range queue {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		label := p.version + p.plan
		im, txt, e := s.renderPlate(p, progress, data, songs, byID, hist, player)
		if e != nil {
			if !many {
				return nil, e
			}
			fail = append(fail, fields{"index": strconv.Itoa(j + 1), "label": label, "message": e.Error()})
			continue
		}
		if !many {
			if im != nil {
				return im, nil
			}
			return txt, nil
		}
		if im == nil {
			im = fields{"text": txt}
		} else {
			images = append(images, im)
		}
		im["index"], im["version"], im["plan"], im["server"], im["label"] = j+1, p.version, p.plan, p.server, label
		results = append(results, im)
	}
	out := batch(results, fail, false)
	if len(images) > 0 {
		out["images"] = images
	}
	return out, nil
}

func (s *Service) renderPlate(p plateSpec, progress bool, data map[string]fields, all []song, songs map[string]song, hist map[string]fields, player string) (fields, string, error) {
	if p.version == "" {
		return nil, "", errors.New("需要提供牌子版本")
	}
	switch p.plan {
	case "极", "将", "神", "舞舞":
	default:
		return nil, "", errors.New("牌子目标必须为 极、将、神 或 舞舞")
	}
	var file string
	switch p.server {
	case "cn":
		file = "maimaidxplate.json"
	case "custom":
		file = "custom_plates.json"
	default:
		return nil, "", errors.New("仅支持国服与自定义牌子")
	}
	if data[file] == nil {
		var doc fields
		if e := s.read(file, &doc); e != nil {
			return nil, "", e
		}
		data[file] = doc
		for _, k := range []string{"content", "plates"} {
			if group := object(doc[k]); group != nil {
				data[file] = group
				break
			}
		}
	}
	members := array(data[file][p.version])
	if def := object(data[file][p.version]); def != nil {
		for _, k := range []string{"songs", "music", "musicIds", "music_ids", "ids"} {
			if a := array(def[k]); a != nil {
				members = a
				break
			}
		}
	}
	remaster := map[string]bool{}
	if p.server == "cn" && p.version == "舞" {
		for _, i := range array(data[file]["舞ReMASTER"]) {
			remaster[str(fields{"id": i}, "id")] = true
		}
	}
	if len(members) == 0 || p.version == "舞ReMASTER" {
		return nil, "", fmt.Errorf("未找到牌子：%s", p.version)
	}

	counts, totals := [5]int{}, [5]int{}
	type pending struct {
		ds   float64
		line string
	}
	var residual []pending
	seen := map[string]bool{}
	for _, member := range members {
		si := str(fields{"id": member}, "id")
		v, found := songs[si]
		if !found {
			if p.server != "custom" {
				continue
			}
			var err error
			v, err = s.customSong(member, all, songs)
			if err != nil {
				return nil, "", err
			}
			si = v.ID
		}
		if seen[si+":"+v.Type] {
			continue
		}
		seen[si+":"+v.Type] = true
		song := v

		for idx, lv := range song.Level {
			if idx >= len(levels) || idx >= len(song.DS) {
				break
			}
			if idx == 4 && !remaster[si] {
				continue
			}
			totals[idx]++
			if !achieved(hist[si+":"+strconv.Itoa(idx)], p.plan) {
				counts[idx]++
				residual = append(residual, pending{song.DS[idx], fmt.Sprintf("%s %s %s %.1f", song.Title, levels[idx], lv, song.DS[idx])})
			}
		}
	}
	title := fmt.Sprintf("%s的「%s%s」剩余进度如下：", player, p.version, p.plan)
	lines := []string{title}
	rows := []row{}
	for i, n := range counts {
		if totals[i] == 0 && i == 4 {
			continue
		}
		lv := levels[i]
		if i == 4 {
			lv = "Re:Master"
		}
		lines = append(lines, fmt.Sprintf("%s剩余「%d」首", lv, n))
		ratio := float64(0)
		if totals[i] > 0 {
			ratio = float64(totals[i]-n) / float64(totals[i])
		}
		rows = append(rows, row{key: lv, value: fmt.Sprintf("已完成 %d / %d  ·  剩余 %d", totals[i]-n, totals[i], n), ratio: ratio})
	}
	sort.SliceStable(residual, func(i, j int) bool { return residual[i].ds > residual[j].ds })
	if progress {
		if len(residual) == 0 {
			return nil, fmt.Sprintf("已经没有剩余的的曲目了，恭喜%s完成「%s%s」！", player, p.version, p.plan), nil
		}
		limit := 0
		for limit < len(residual) && residual[limit].ds > 13.6 {
			limit++
		}
		if limit > 0 {
			if limit < 60 {
				lines = append(lines, "剩余定数大于13.6的曲目：")
			} else {
				lines = append(lines, fmt.Sprintf("还有%d首大于13.6定数的曲目，加油推分捏！", limit))
				limit = 0
			}
		} else {
			if len(residual) < 60 {
				lines = append(lines, "剩余曲目：")
				limit = len(residual)
			} else {
				lines = append(lines, "已经没有定数大于13.6的曲目了，加油清谱捏！")
			}
		}
		for _, r := range residual[:limit] {
			lines = append(lines, r.line)
		}
		return nil, strings.Join(lines, "\n"), nil
	}
	for _, v := range residual[:min(65, len(residual))] {
		rows = append(rows, row{key: v.line, value: "未达成", tint: pink})
	}
	im, e := s.image("牌子完成表 · "+p.version+p.plan, fmt.Sprintf("%s  /  %s  /  %d 个谱面未达成", player, p.server, len(residual)), rows, nil, aqua)
	return im, "", e
}

func (s *Service) customSong(member any, all []song, songs map[string]song) (song, error) {
	a := object(member)
	if a == nil {
		a = fields{"id": member}
	}
	id := str(a, "id", "songId", "song_id", "musicId", "music_id", "df_id")
	q := str(a, "query", "title", "name")
	if q == "" {
		q = id
	}
	rawType := strings.ToLower(str(a, "type", "songType"))
	mode := ""
	switch rawType {
	case "":
	case "st", "standard", "sd":
		mode = "standard"
	case "dx", "deluxe":
		mode = "dx"
	default:
		return song{}, errors.New("自定义牌子的谱面类型无效")
	}
	if found, ok := songs[id]; ok && (mode == "" || mode == "dx" && chartType(found.Type) == "DX" || mode == "standard" && chartType(found.Type) == "ST") {
		return found, nil
	}
	ls, ds := array(a["levels"]), array(a["constants"])
	if ls == nil {
		ls = array(a["level_values"])
	}
	if ls == nil {
		ls = array(a["level"])
	}
	if ds == nil {
		ds = array(a["ds"])
	}
	if len(ls) > 0 || len(ds) > 0 {
		if mode == "" || q == "" || len(ls) != len(ds) || len(ls) > 5 {
			return song{}, errors.New("自定义曲目需要名称、类型及匹配的等级与定数")
		}
		if id == "" {
			id = "custom:" + q
		}
		v := song{ID: id, Title: q, Type: mode}
		for i, lv := range ls {
			l, ok := lv.(string)
			d := number(fields{"ds": ds[i]}, "ds")
			if !ok || l == "" || d <= 0 || d > 20 {
				return song{}, errors.New("自定义曲目的等级或定数无效")
			}
			v.Level = append(v.Level, l)
			v.DS = append(v.DS, d)
		}
		return v, nil
	}
	matches, _, e := s.resolve(all, fields{"query": q, "songType": mode})
	if e != nil {
		return song{}, e
	}
	if len(matches) != 1 {
		return song{}, fmt.Errorf("自定义牌子匹配到多个同名谱面：%s", q)
	}
	return matches[0], nil
}
