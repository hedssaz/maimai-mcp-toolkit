// Package scoring implements the public maimai judgment calculators.
package scoring

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

type Handler = func(context.Context, json.RawMessage) (any, error)
type object = map[string]any
type counts [5][8]int64

var notes = [...]string{"tap", "touch", "hold", "slide", "break"}
var judgments = [...]string{"miss", "good", "great_low", "great_mid", "great_high", "perfect_low", "perfect_high", "critical"}
var modes = [...]string{"base", "break_bonus", "oldscore", "dxscore"}
var maxBase = [...]int64{500, 500, 1000, 1500, 2500}

func Handlers() map[string]Handler {
	return map[string]Handler{"score_counts": scoreCounts, "find_score_combinations": find}
}
func clean(s string) string {
	return strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(strings.TrimSpace(s)))
}
func note(s string) int {
	switch clean(s) {
	case "tap":
		return 0
	case "touch", "tch", "touch_note":
		return 1
	case "hold", "touchhold", "touch_hold", "touchh", "touch_hold_note", "thold":
		return 2
	case "slide":
		return 3
	case "break", "brk", "break_note":
		return 4
	}
	return -1
}
func judgment(s string, n int) int {
	switch clean(s) {
	case "m", "miss":
		return 0
	case "g", "good":
		return 1
	case "great":
		if n != 4 {
			return 3
		}
	case "perfect":
		if n != 4 {
			return 6
		}
	case "critical_perfect", "cp":
		return 7
	default:
		for j, k := range judgments {
			if clean(s) == k {
				return j
			}
		}
	}
	return -1
}
func name(n, j int) string {
	if n != 4 && j >= 2 && j <= 4 {
		return "great"
	}
	if n != 4 && j >= 5 && j <= 6 {
		return "perfect"
	}
	return judgments[j]
}
func mask(s string) uint8 {
	switch clean(s) {
	case "all", "any":
		return 255
	case "not_miss", "no_miss", "fc":
		return 254
	case "fc_plus":
		return 252
	case "ap", "perfect_or_critical":
		return 224
	case "perfect":
		return 96
	case "great":
		return 28
	default:
		j := judgment(s, 4)
		if j >= 0 {
			return 1 << j
		}
	}
	return 0
}
func groups() map[string][]string {
	r := map[string][]string{}
	for _, g := range []string{"all", "any", "ap", "fc", "fc_plus", "great", "no_miss", "not_miss", "perfect", "perfect_or_critical"} {
		r[g] = allowedNames(4, mask(g))
	}
	return r
}
func allowedNames(n int, m uint8) []string {
	a := []string{}
	s := map[string]bool{}
	for j := range judgments {
		if m&(1<<j) != 0 && !s[name(n, j)] {
			k := name(n, j)
			s[k] = true
			a = append(a, k)
		}
	}
	sort.Strings(a)
	return a
}
func per(n, j int) [4]int64 {
	dx := [8]int64{0, 0, 1, 1, 1, 2, 2, 3}
	if n == 4 {
		return [4]int64{[8]int64{0, 1000, 1250, 1500, 2000, 2500, 2500, 2500}[j], [8]int64{0, 30, 40, 40, 40, 50, 75, 100}[j], [8]int64{0, 1000, 1250, 1500, 2000, 2500, 2550, 2600}[j], dx[j]}
	}
	b := maxBase[n] * [8]int64{0, 5, 8, 8, 8, 10, 10, 10}[j] / 10
	return [4]int64{b, 0, b, dx[j]}
}
func modeFields(a [4]int64) object {
	r := object{}
	for i, k := range modes {
		r[k] = a[i]
	}
	return r
}
func readCounts(in map[string]map[string]int64) (counts, error) {
	var out counts
	for k, row := range in {
		n := note(k)
		if n < 0 {
			return out, fmt.Errorf("unknown note type %q", k)
		}
		for k, v := range row {
			j := judgment(k, n)
			if j < 0 {
				return out, fmt.Errorf("unknown or ambiguous judgment %q for %s", k, notes[n])
			}
			if v < 0 || v > 4294967295-out[n][j] {
				return out, fmt.Errorf("invalid count for %s/%s", notes[n], k)
			}
			out[n][j] += v
		}
		total := int64(0)
		for _, v := range out[n] {
			total += v
		}
		if total > 4294967295 {
			return out, fmt.Errorf("too many %s notes", notes[n])
		}
	}
	return out, nil
}
func pow10(d int) int64 {
	s := int64(1)
	for range d {
		s *= 10
	}
	return s
}
func floor(x *big.Rat) *big.Int { return new(big.Int).Div(x.Num(), x.Denom()) }
func dstr(q *big.Rat) string {
	s := q.FloatString(12)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}
func displayInt(x *big.Int, d int) string {
	s := x.String()
	for len(s) <= d {
		s = "0" + s
	}
	return s[:len(s)-d] + "." + s[len(s)-d:]
}
func pct(q *big.Rat, d int) object {
	a := new(big.Rat).Mul(q, big.NewRat(pow10(d), 1))
	f := floor(a)
	h := floor(new(big.Rat).Add(a, big.NewRat(1, 2)))
	return object{"raw": dstr(q), "display_floor": displayInt(f, d), "display_half_up": displayInt(h, d), "scaled_floor": f, "scaled_half_up": h}
}
func digits(d *int) (int, error) {
	if d == nil {
		return 4, nil
	}
	if *d < 1 || *d > 8 {
		return 0, fmt.Errorf("display_digits must be 1–8")
	}
	return *d, nil
}
func calculate(c counts, d int, zero bool) (object, object, []object) {
	result := [4]int64{}
	mt, bn := int64(0), int64(0)
	nt := object{}
	rows := []object{}
	for n, k := range notes {
		var total int64
		seen := map[string]object{}
		for j, v := range c[n] {
			p := per(n, j)
			values := [4]int64{}
			for i, w := range p {
				values[i] = w * v
				result[i] += values[i]
			}
			total += v
			if v == 0 && !zero {
				continue
			}
			label := name(n, j)
			if row, ok := seen[label]; ok {
				row["count"] = row["count"].(int64) + v
				m := row["contribution"].(object)
				for i, k := range modes {
					m[k] = m[k].(int64) + values[i]
				}
			} else {
				row := object{"note_type": k, "judgment": label, "count": v, "per_note": modeFields(p), "contribution": modeFields(values)}
				rows = append(rows, row)
				seen[label] = row
			}
		}
		mt += maxBase[n] * total
		nt[k] = total
		if n == 4 {
			bn = total
		}
	}
	out := modeFields(result)
	out["oldacc"] = nil
	out["dxacc"] = nil
	if mt > 0 {
		out["oldacc"] = pct(big.NewRat(result[2]*100, mt), d)
		dx := big.NewRat(result[0]*100, mt)
		if bn > 0 {
			dx.Add(dx, big.NewRat(result[1], bn*100))
		}
		out["dxacc"] = pct(dx, d)
	}
	return out, nt, rows
}
func scoreCounts(_ context.Context, b json.RawMessage) (any, error) {
	var in struct {
		Counts map[string]map[string]int64
		Digits *int `json:"display_digits"`
		Zero   bool `json:"include_zero"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("invalid score counts: %w", err)
	}
	d, err := digits(in.Digits)
	if err != nil {
		return nil, err
	}
	c, err := readCounts(in.Counts)
	if err != nil {
		return nil, err
	}
	totals, nt, rows := calculate(c, d, in.Zero)
	return object{"display_digits": d, "note_totals": nt, "rows": rows, "totals": totals, "judgment_groups": groups()}, nil
}
