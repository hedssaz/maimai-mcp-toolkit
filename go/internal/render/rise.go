package render

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
)

var riseTargets = []float64{99, 99.5, 100, 100.5}
var riseCoefficients = []float64{20.8, 21.1, 21.6, 22.4}

type riseChart struct {
	id                   int
	index, group, bucket int
	title                string
	ds, old, rating      float64
}
type risePick struct {
	chart                     riseChart
	target, gain, ra, quality float64
}

func (s *Service) rise(ctx context.Context, a fields, level string) (any, error) {
	algorithm := str(a, "algorithm")
	if algorithm != "" && algorithm != "legacy" && algorithm != "expected" {
		return nil, errors.New("未知的上分推荐算法")
	}
	records, e := s.records(ctx, a)
	if e != nil {
		return nil, e
	}
	songs, e := s.songs()
	if e != nil {
		return nil, e
	}
	hist, fit := indexRecords(records), s.stats()
	var best [2][]float64
	var observed [4][]float64
	var charts []riseChart
	for _, v := range songs {
		id, e := strconv.Atoi(v.ID)
		if e != nil {
			continue
		}
		for i, lv := range v.Level {
			if i >= len(v.DS) || i >= len(levels) {
				break
			}
			g := 0
			if v.Info.New {
				g = 1
			}
			ds := v.DS[i]
			old := achievement(hist[v.ID+":"+strconv.Itoa(i)])
			ra := rating(ds, old)
			if old > 0 {
				best[g] = append(best[g], ra)
				for j, target := range riseTargets {
					if old >= target {
						observed[j] = append(observed[j], ds)
					}
				}
			}
			if level != "" && lv != level {
				continue
			}
			bucket := 4
			if i < len(fit[v.ID]) && fit[v.ID][i].Fit > 0 {
				delta := ds - fit[v.ID][i].Fit
				switch {
				case delta > .2:
					bucket = 0
				case delta >= 0:
					bucket = 1
				case delta >= -.2:
					bucket = 2
				default:
					bucket = 3
				}
			}
			charts = append(charts, riseChart{id: id, index: i, group: g, bucket: bucket, title: v.Title, ds: ds, old: old, rating: ra})
		}
	}
	for i := range observed {
		sort.Float64s(observed[i])
	}
	var replacement, last [2]float64
	for g, capacity := range []int{35, 15} {
		sort.Slice(best[g], func(i, j int) bool { return best[g][i] > best[g][j] })
		if len(best[g]) > 0 {
			last[g] = best[g][min(capacity, len(best[g]))-1]
		}
		if len(best[g]) >= capacity {
			replacement[g] = last[g]
		}
	}
	var rows []row
	for g := range 2 {
		base := replacement[g]
		floor := base
		if floor == 0 {
			floor = max(250, last[0], last[1])
		}
		gate := floor
		if algorithm == "expected" && base == 0 {
			gate = max(0, gate-18)
		}
		var candidates []risePick
		var abilities [4]float64
		for j, target := range riseTargets {
			vals := observed[j]
			obs := 0.0
			switch n := len(vals); {
			case n >= 8:
				obs = percentile(vals, .82)
			case n >= 3:
				obs = percentile(vals, .70)
			case n >= 1:
				obs = vals[n-1] - .2
			}
			abilities[j] = max(obs, floor*100/(target*riseCoefficients[j]))
		}
		for _, ch := range charts {
			if ch.group != g || ch.old >= 100.5 {
				continue
			}
			var top *risePick
			for j, target := range riseTargets {
				ra := rating(ch.ds, target)
				if ra <= gate || ra <= ch.rating || number(a, "score") > 0 && ra < floor+number(a, "score") {
					continue
				}
				gain := ra - max(ch.rating, base)
				pick := risePick{chart: ch, target: target, gain: gain, ra: ra}
				if algorithm != "expected" {
					top = &pick
					break
				}
				if (ch.old == 0 && target > 100) || (ch.old > 0 && ch.old < 97 && target > 99.5) || (ch.old < 99.5 && target > 100) {
					continue
				}
				ability := abilities[j]
				margin := []float64{.75, .55, .35, .25}[j]
				if ch.old == 0 {
					margin = []float64{.25, 0, .15, 0}[j]
				} else if ch.old+.8 >= target {
					margin += .15
				}
				if ch.ds > ability+margin {
					continue
				}
				p := .62 + (ability-ch.ds)*.95
				if target >= 100.5 {
					p -= .05
				} else if target <= 99 {
					p += .06
				}
				if ch.old > 0 {
					switch gap := target - ch.old; {
					case gap <= .1:
						p += .18
					case gap <= .6:
						p += .10
					case gap <= 1.5:
						p += .04
					}
				}
				fill := .85
				if base == 0 && floor > 0 {
					fill = .24
				}
				under, over := max(0, ability-ch.ds-.45), max(0, ch.ds-ability-.55)
				pick.quality = gain*min(.98, max(.05, p))*fill + (ra-gate)*5.5 + []float64{24, 12, 0, -18, -8}[ch.bucket] - under*72 - over*110
				if top == nil || pick.quality > top.quality || pick.quality == top.quality && pick.gain >= top.gain {
					top = &pick
				}
			}
			if top != nil {
				candidates = append(candidates, *top)
			}
		}
		selected := riseSelect(candidates, algorithm)
		if len(selected) == 0 {
			continue
		}
		sort.SliceStable(selected, func(i, j int) bool {
			if selected[i].chart.id == selected[j].chart.id {
				return selected[i].chart.index > selected[j].chart.index
			}
			return selected[i].chart.id > selected[j].chart.id
		})
		heading := []string{"B35", "B15"}[g]
		rows = append(rows, row{key: heading, value: fmt.Sprintf("替换基线 %.0f", base), tint: aqua})
		for _, v := range selected {
			rows = append(rows, row{key: fmt.Sprintf("%s · %s %.1f", v.chart.title, levels[v.chart.index], v.chart.ds), value: fmt.Sprintf("目标 %.1f%%  ·  RA %.0f  ·  +%.0f", v.target, v.ra, v.gain)})
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("没有符合条件的上分推荐")
	}
	if algorithm == "" {
		algorithm = "legacy"
	}
	return s.image("上分推荐  "+level, algorithm, rows, nil, aqua)
}
func percentile(v []float64, f float64) float64 {
	p := float64(len(v)-1) * f
	lo := int(p)
	return v[lo]*(1-(p-float64(lo))) + v[min(lo+1, len(v)-1)]*(p-float64(lo))
}
func riseSelect(v []risePick, algorithm string) []risePick {
	var out []risePick
	if algorithm != "expected" {
		for b := range 5 {
			var candidates []risePick
			for _, p := range v {
				if p.chart.bucket == b {
					candidates = append(candidates, p)
				}
			}
			rand.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
			out = append(out, candidates[:min(len(candidates), 5-len(out))]...)
			if len(out) == 5 {
				break
			}
		}
		return out
	}
	sort.SliceStable(v, func(i, j int) bool {
		if v[i].quality == v[j].quality {
			return v[i].gain > v[j].gain
		}
		return v[i].quality > v[j].quality
	})
	if len(v) <= 5 {
		return v
	}
	v = v[:min(len(v), 40)]
	type weighted struct {
		p risePick
		w float64
	}
	w := make([]weighted, len(v))
	for i, p := range v {
		w[i] = weighted{p, .28 + math.Pow(float64(len(v)-i)/float64(len(v)), 1.15)}
	}
	for len(out) < 5 {
		sum := 0.0
		for _, c := range w {
			sum += c.w
		}
		d := rand.Float64() * sum
		i := 0
		for i < len(w)-1 && d >= w[i].w {
			d -= w[i].w
			i++
		}
		out = append(out, w[i].p)
		w = append(w[:i], w[i+1:]...)
	}
	return out
}
