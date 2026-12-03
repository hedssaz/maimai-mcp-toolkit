package scoring

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

type searchArgs struct {
	NoteTotals    map[string]int64            `json:"note_totals"`
	TargetScore   json.RawMessage             `json:"target_score"`
	MinScore      json.RawMessage             `json:"min_score"`
	MaxScore      json.RawMessage             `json:"max_score"`
	TargetAcc     json.RawMessage             `json:"target_acc"`
	MinAcc        json.RawMessage             `json:"min_acc"`
	MaxAcc        json.RawMessage             `json:"max_acc"`
	ScoreMode     string                      `json:"score_mode"`
	DisplayMode   string                      `json:"display_mode"`
	Digits        *int                        `json:"display_digits"`
	MaxSolutions  *int                        `json:"max_solutions"`
	MaxStates     *int                        `json:"max_states"`
	Allowed       map[string]json.RawMessage  `json:"allowed_judgments"`
	Disallowed    map[string]json.RawMessage  `json:"disallowed_judgments"`
	Fixed         map[string]map[string]int64 `json:"fixed_counts"`
	Min           map[string]map[string]int64 `json:"min_counts"`
	Max           map[string]map[string]int64 `json:"max_counts"`
	FCP           bool                        `json:"fc_plus_only"`
	NoMissGood    bool                        `json:"no_miss_good"`
	AllNoMissGood bool                        `json:"all_notes_no_miss_good"`
	BreakMax      *int64                      `json:"break_max_non_critical"`
	MaxBreak      *int64                      `json:"max_break_non_critical"`
	BreakBelow    *int64                      `json:"break_max_perfect_or_below"`
}

func rawSet(b json.RawMessage) bool { return len(b) > 0 && string(b) != "null" }
func pick(a, b json.RawMessage) json.RawMessage {
	if rawSet(a) {
		return a
	}
	return b
}
func target(b json.RawMessage, mode string, d int, percentageField bool) (*big.Rat, error) {
	var s string
	if len(b) > 0 && b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, err
		}
	} else {
		s = string(b)
	}
	s = strings.TrimSpace(s)
	hasPct := strings.HasSuffix(s, "%")
	s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	if s == "" || strings.Contains(s, "/") {
		return nil, fmt.Errorf("invalid score target")
	}
	if (mode == "oldacc" || mode == "dxacc") && !percentageField && !hasPct && !strings.ContainsAny(s, ".eE") {
		v, e := strconv.ParseInt(s, 10, 64)
		if e == nil && v >= 0 {
			return big.NewRat(v, pow10(d)), nil
		}
	}
	q, ok := new(big.Rat).SetString(s)
	if !ok || q.Sign() < 0 || q.Cmp(big.NewRat(1_000_000_000_000_000_000, 1)) > 0 {
		return nil, fmt.Errorf("invalid score target")
	}
	if mode != "oldacc" && mode != "dxacc" && (!q.IsInt() || hasPct) {
		return nil, fmt.Errorf("raw score targets must be integers")
	}
	return q, nil
}
func gcd(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
func readAllowed(in map[string]json.RawMessage, out *[5]uint8, remove bool) error {
	for k, raw := range in {
		n := note(k)
		if n < 0 {
			return fmt.Errorf("unknown note type %q", k)
		}
		var list []string
		if len(raw) > 0 && raw[0] == '"' {
			var s string
			if e := json.Unmarshal(raw, &s); e != nil {
				return e
			}
			list = []string{s}
		} else if e := json.Unmarshal(raw, &list); e != nil {
			return e
		}
		m := uint8(0)
		for _, s := range list {
			v := mask(s)
			if v == 0 {
				return fmt.Errorf("unknown judgment/group %q", s)
			}
			m |= v
		}
		if remove {
			out[n] &^= m
		} else {
			out[n] = m
		}
	}
	return nil
}

type bounds [5][8]int64

func applyCounts(dst *bounds, in map[string]map[string]int64, replace bool) error {
	for nk, row := range in {
		n := note(nk)
		if n < 0 {
			return fmt.Errorf("unknown note type %q", nk)
		}
		for jk, v := range row {
			j := judgment(jk, n)
			if j < 0 {
				return fmt.Errorf("unknown or ambiguous judgment %q for %s", jk, notes[n])
			}
			if v < 0 || v > 100_000 {
				return fmt.Errorf("invalid count for %s/%s", notes[n], jk)
			}
			if replace {
				(*dst)[n][j] = v
			} else {
				(*dst)[n][j] += v
			}
		}
	}
	return nil
}

type state struct {
	j         int
	left, sum int64
}
type sample [8]int64
type bucket struct {
	n       big.Int
	samples []sample
}
type combination struct {
	n       big.Int
	samples []counts
}
type metricPlan struct {
	weights                        [5][8]int64
	max, denom, minScore, maxScore int64
	rangeValue, details            object
	achievement                    bool
}

func buildMetric(in searchArgs, nt [5]int64, d int) (metricPlan, error) {
	p := metricPlan{rangeValue: object{}, details: object{}}
	kind := -1
	for i, m := range modes {
		if m == in.ScoreMode {
			kind = i
		}
	}
	p.achievement = in.ScoreMode == "oldacc" || in.ScoreMode == "dxacc"
	if !p.achievement && kind < 0 {
		return p, fmt.Errorf("unknown score_mode %q", in.ScoreMode)
	}
	exact, lo, hi := in.TargetScore, in.MinScore, in.MaxScore
	if p.achievement {
		exact = pick(in.TargetAcc, exact)
		lo = pick(in.MinAcc, lo)
		hi = pick(in.MaxAcc, hi)
	}
	if !rawSet(exact) && !rawSet(lo) && !rawSet(hi) {
		return p, fmt.Errorf("target_score, target_acc, or min_score/max_score is required")
	}
	var err error
	low, high := big.NewRat(0, 1), big.NewRat(1_000_000_000_000_000_000, 1)
	if p.achievement {
		high = big.NewRat(1_000_000_000, 1)
	}
	if rawSet(lo) {
		low, err = target(lo, in.ScoreMode, d, rawSet(in.MinAcc))
		if err != nil {
			return p, err
		}
	}
	if rawSet(hi) {
		high, err = target(hi, in.ScoreMode, d, rawSet(in.MaxAcc))
		if err != nil {
			return p, err
		}
	}
	var exclusive bool
	modeDetail := "raw " + in.ScoreMode + " in inclusive min/max range"
	if rawSet(exact) {
		q, e := target(exact, in.ScoreMode, d, rawSet(in.TargetAcc))
		if e != nil {
			return p, e
		}
		low, high = q, q
		if p.achievement {
			unit := big.NewRat(1, pow10(d))
			switch in.DisplayMode {
			case "floor":
				high = new(big.Rat).Add(q, unit)
				exclusive = true
				modeDetail = "raw " + in.ScoreMode + " in [target, target + display unit)"
			case "half_up":
				half := new(big.Rat).Quo(unit, big.NewRat(2, 1))
				low = new(big.Rat).Sub(q, half)
				high = new(big.Rat).Add(q, half)
				exclusive = true
				modeDetail = "raw " + in.ScoreMode + " rounds half-up to target"
			case "exact":
				modeDetail = "raw " + in.ScoreMode + " exactly equals target"
			}
		}
	}
	if low.Cmp(high) > 0 {
		return p, fmt.Errorf("minimum score cannot be greater than maximum score")
	}
	if !p.achievement {
		p.minScore = low.Num().Int64()
		p.maxScore = high.Num().Int64()
		for n := range notes {
			for j := range judgments {
				p.weights[n][j] = per(n, j)[kind]
			}
			p.max += p.weights[n][7] * nt[n]
		}
		p.rangeValue = object{"min_score": p.minScore, "max_score": p.maxScore}
		return p, nil
	}
	var base int64
	for n, total := range nt {
		base += maxBase[n] * total
	}
	if base <= 0 {
		return p, fmt.Errorf("%s requires at least one scoring note", in.ScoreMode)
	}
	bonus := nt[4] * 100
	p.denom = base
	p.details["max_base"] = base
	if in.ScoreMode == "dxacc" {
		if bonus > 0 {
			p.denom = base / gcd(base, bonus) * bonus
		}
		bw, bb := p.denom/base*100, int64(0)
		if bonus > 0 {
			bb = p.denom / bonus
		}
		p.details["max_break_bonus"], p.details["base_weight"], p.details["break_bonus_weight"] = bonus, bw, bb
		for n := range notes {
			for j := range judgments {
				v := per(n, j)
				p.weights[n][j] = v[0]*bw + v[1]*bb
			}
		}
	} else {
		p.details["max_old"] = base + bonus
		for n := range notes {
			for j := range judgments {
				p.weights[n][j] = per(n, j)[2] * 100
			}
		}
	}
	for n, total := range nt {
		p.max += p.weights[n][7] * total
	}
	p.details["denominator"], p.details["max_metric"] = p.denom, p.max
	scaledLow := new(big.Rat).Mul(low, big.NewRat(p.denom, 1))
	scaledHigh := new(big.Rat).Mul(high, big.NewRat(p.denom, 1))
	lower, upper := floor(scaledLow), floor(scaledHigh)
	if !scaledLow.IsInt() {
		lower.Add(lower, big.NewInt(1))
	}
	if exclusive && scaledHigh.IsInt() {
		upper.Sub(upper, big.NewInt(1))
	}
	if in.DisplayMode == "exact" && rawSet(exact) && !scaledLow.IsInt() {
		modeDetail = "exact target is not representable for this chart denominator"
	}
	maxValue, maxExclusive := any(dstr(high)), any(nil)
	if exclusive {
		maxValue = nil
		maxExclusive = dstr(high)
	}
	p.rangeValue = object{"min": dstr(low), "max": maxValue, "max_exclusive": maxExclusive, "mode_detail": modeDetail}
	clip := func(x *big.Int) int64 {
		if !x.IsInt64() {
			if x.Sign() > 0 {
				return 1 << 62
			}
			return -1 << 62
		}
		return x.Int64()
	}
	p.minScore, p.maxScore = clip(lower), clip(upper)
	p.details["loss_range"] = object{"min": max(0, p.max-p.maxScore), "max": p.max - p.minScore}
	if p.minScore > p.maxScore && modeDetail == "exact target is not representable for this chart denominator" {
		p.details["loss_range"] = object{"min": 1, "max": 0}
	}
	return p, nil
}
func find(ctx context.Context, b json.RawMessage) (any, error) {
	var in searchArgs
	if e := json.Unmarshal(b, &in); e != nil {
		return nil, e
	}
	if in.NoteTotals == nil {
		return nil, fmt.Errorf("note_totals or query/song_id/title is required")
	}
	if in.ScoreMode == "" {
		in.ScoreMode = "oldscore"
	}
	if in.DisplayMode == "" {
		in.DisplayMode = "floor"
	}
	if in.DisplayMode != "floor" && in.DisplayMode != "half_up" && in.DisplayMode != "exact" {
		return nil, fmt.Errorf("invalid display_mode")
	}
	d, e := digits(in.Digits)
	if e != nil {
		return nil, e
	}
	solutions, budget := 10, 200000
	if in.MaxSolutions != nil {
		solutions = *in.MaxSolutions
	}
	if in.MaxStates != nil {
		budget = *in.MaxStates
	}
	if solutions < 0 || solutions > 100 || budget < 1 || budget > 2_000_000 {
		return nil, fmt.Errorf("invalid search limits")
	}
	var nt [5]int64
	noteValues := object{}
	for k, v := range in.NoteTotals {
		i := note(k)
		if i < 0 {
			return nil, fmt.Errorf("unknown note type %q", k)
		}
		if v < 0 || v > 100_000 {
			return nil, fmt.Errorf("invalid note total")
		}
		nt[i] += v
		if nt[i] > 100_000 {
			return nil, fmt.Errorf("note total too large")
		}
	}
	for n, k := range notes {
		noteValues[k] = nt[n]
	}
	metric, err := buildMetric(in, nt, d)
	if err != nil {
		return nil, err
	}
	out := object{"found": false, "score_mode": in.ScoreMode, "target_range": metric.rangeValue, "solutions": []any{}, "judgment_groups": groups()}
	if metric.achievement {
		out["target_type"], out["display_mode"], out["display_digits"], out["note_totals"] = in.ScoreMode, in.DisplayMode, d, noteValues
		out[in.ScoreMode+"_range"], out[in.ScoreMode+"_metric"] = metric.rangeValue, metric.details
		if metric.minScore > min(metric.max, metric.maxScore) {
			return out, nil
		}
	}
	masks := [5]uint8{255, 255, 255, 255, 255}
	if e := readAllowed(in.Allowed, &masks, false); e != nil {
		return nil, e
	}
	if e := readAllowed(in.Disallowed, &masks, true); e != nil {
		return nil, e
	}
	shortcut := object{}
	if in.NoMissGood || in.FCP || in.AllNoMissGood {
		shortcut["no_miss_good"] = true
		for n := range notes {
			masks[n] &= 252
		}
	}
	var minimum, maximum, fixed bounds
	for n := range notes {
		for j := range judgments {
			maximum[n][j] = nt[n]
			fixed[n][j] = -1
		}
	}
	if e := applyCounts(&minimum, in.Min, true); e != nil {
		return nil, e
	}
	if e := applyCounts(&maximum, in.Max, true); e != nil {
		return nil, e
	}
	if e := applyCounts(&fixed, in.Fixed, true); e != nil {
		return nil, e
	}
	cap := in.BreakBelow
	if cap == nil {
		cap = in.BreakMax
	}
	if cap == nil {
		cap = in.MaxBreak
	}
	if cap != nil {
		if *cap < 0 {
			return nil, fmt.Errorf("invalid Break cap")
		}
		required := max(0, nt[4]-*cap)
		minimum[4][7] = max(required, minimum[4][7])
		shortcut["break_max_perfect_or_below"], shortcut["break_min_critical"] = *cap, required
	}
	if len(shortcut) > 0 {
		out["shortcut_constraints"] = shortcut
	}
	for n := range notes {
		for j := range judgments {
			if nt[n] == 0 {
				minimum[n][j], maximum[n][j] = 0, 0
				continue
			}
			if masks[n]&(1<<j) == 0 {
				if minimum[n][j] > 0 || fixed[n][j] >= 0 || maximum[n][j] != nt[n] {
					return nil, fmt.Errorf("%s/%s is constrained but not allowed", notes[n], judgments[j])
				}
				maximum[n][j] = 0
			}
			if minimum[n][j] > maximum[n][j] {
				return nil, fmt.Errorf("minimum is above maximum")
			}
			if f := fixed[n][j]; f >= 0 {
				if f < minimum[n][j] || f > maximum[n][j] {
					return nil, fmt.Errorf("fixed count outside range")
				}
				minimum[n][j], maximum[n][j] = f, f
			}
		}
	}
	searchMin, searchMax := metric.minScore, metric.maxScore
	weights := metric.weights
	if metric.achievement {
		searchMin, searchMax = max(0, metric.max-metric.maxScore), metric.max-metric.minScore
		for n := range notes {
			for j := range judgments {
				weights[n][j] = metric.weights[n][7] - metric.weights[n][j]
			}
		}
	}
	if searchMax < 0 {
		return out, nil
	}
	global := map[int64]*combination{0: {n: *big.NewInt(1), samples: []counts{{}}}}
	summaries := []object{}
	type weightedBuckets struct {
		n        int
		values   map[int64]*bucket
		min, max int64
	}
	bundles := []weightedBuckets{}
	for n := range notes {
		buckets, e := enumerate(ctx, nt[n], minimum[n], maximum[n], weights[n], solutions, searchMax, &budget)
		if e != nil {
			return nil, fmt.Errorf("%s: %w", notes[n], e)
		}
		stats := object{"note_type": notes[n], "allowed_judgments": allowedNames(n, masks[n])}
		minV, maxV, total, sampleCount := int64(1<<62), int64(-1), new(big.Int), 0
		for v, b := range buckets {
			minV = min(minV, v)
			maxV = max(maxV, v)
			total.Add(total, &b.n)
			sampleCount += len(b.samples)
		}
		if len(buckets) == 0 {
			minV, maxV = 0, 0
		}
		tag := "score"
		if metric.achievement {
			tag = "loss"
		}
		stats["possible_"+tag+"_count"], stats["combination_count"], stats["sample_combination_count"] = len(buckets), total, sampleCount
		stats["min_possible_"+tag], stats["max_possible_"+tag] = minV, maxV
		if !metric.achievement || nt[n] > 0 {
			summaries = append(summaries, stats)
		}
		bundles = append(bundles, weightedBuckets{n, buckets, minV, maxV})
	}
	sort.SliceStable(bundles, func(i, j int) bool { return len(bundles[i].values) < len(bundles[j].values) })
	remainingMin, remainingMax := int64(0), int64(0)
	for _, bundle := range bundles {
		remainingMin += bundle.min
		remainingMax += bundle.max
	}
	for _, bundle := range bundles {
		n, buckets := bundle.n, bundle.values
		remainingMin -= bundle.min
		remainingMax -= bundle.max
		next := map[int64]*combination{}
		right := ordered(buckets)
		for _, a := range ordered(global) {
			idx := sort.Search(len(right), func(i int) bool { return right[i] >= searchMin-remainingMax-a })
			for _, v := range right[idx:] {
				if a+v > searchMax-remainingMin {
					break
				}
				budget--
				if budget < 0 {
					return nil, fmt.Errorf("score search exceeded max_states")
				}
				prev, b := global[a], buckets[v]
				z := next[a+v]
				if z == nil {
					z = &combination{}
					next[a+v] = z
				}
				var mul big.Int
				z.n.Add(&z.n, mul.Mul(&prev.n, &b.n))
				for _, left := range prev.samples {
					if len(z.samples) >= solutions {
						break
					}
					for _, right := range b.samples {
						if len(z.samples) >= solutions {
							break
						}
						c := left
						c[n] = right
						z.samples = append(z.samples, c)
					}
				}
			}
		}
		global = next
	}
	allCount := new(big.Int)
	matches := 0
	result := []object{}
	for _, weighted := range ordered(global) {
		if weighted < searchMin || weighted > searchMax {
			continue
		}
		score := weighted
		if metric.achievement {
			score = metric.max - weighted
		}
		z := global[weighted]
		matches++
		allCount.Add(allCount, &z.n)
		for _, c := range z.samples {
			if len(result) >= solutions {
				break
			}
			totals, _, _ := calculate(c, d, false)
			countFields := object{}
			for n, k := range notes {
				row := map[string]int64{}
				for j, v := range c[n] {
					if v > 0 {
						row[name(n, j)] += v
					}
				}
				countFields[k] = row
			}
			s := object{"counts": countFields, "totals": totals}
			if metric.achievement {
				s[in.ScoreMode] = pct(big.NewRat(score, metric.denom), d)
				s[in.ScoreMode+"_metric"], s["loss_metric"] = score, metric.max-score
				totals["selected_mode"] = s[in.ScoreMode]
			} else {
				s["score"] = score
				totals["selected_mode"] = score
			}
			result = append(result, s)
		}
	}
	countKey := "matching_score_count"
	if metric.achievement {
		countKey = "matching_" + in.ScoreMode + "_count"
	}
	out["found"], out[countKey], out["matching_combination_count"], out["matching_combination_count_is_exact"] = matches > 0, matches, allCount, true
	out["returned_solution_count"], out["truncated"], out["solutions"], out["per_type_summary"] = len(result), allCount.Cmp(big.NewInt(int64(len(result)))) > 0, result, summaries
	return out, nil
}
