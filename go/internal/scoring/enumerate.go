package scoring

import (
	"context"
	"fmt"
	"math/big"
	"sort"
)

func ordered[T any](m map[int64]T) []int64 {
	list := make([]int64, 0, len(m))
	for k := range m {
		list = append(list, k)
	}
	sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	return list
}

// enumerate uses a memoized bounded composition, retaining exact counts but only
// the requested number of sample assignments for each score.
func enumerate(ctx context.Context, total int64, floor, cap, weights [8]int64, samples int, limit int64, budget *int) (map[int64]*bucket, error) {
	mins, maxs := [9]int64{}, [9]int64{}
	for j := 7; j >= 0; j-- {
		mins[j] = mins[j+1] + floor[j]
		maxs[j] = maxs[j+1] + cap[j]
	}
	if total < mins[0] || total > maxs[0] {
		return nil, fmt.Errorf("judgment constraints cannot fill note total")
	}
	memo := map[state]map[int64]*bucket{}
	var scan func(int, int64, int64) (map[int64]*bucket, error)
	scan = func(j int, left, room int64) (map[int64]*bucket, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		k := state{j: j, left: left, sum: room}
		if r, ok := memo[k]; ok {
			return r, nil
		}
		if room < 0 {
			return nil, nil
		}
		if j == 8 {
			b := &bucket{n: *big.NewInt(1)}
			if samples > 0 {
				b.samples = []sample{{}}
			}
			return map[int64]*bucket{0: b}, nil
		}
		out := map[int64]*bucket{}
		upper := min(cap[j], left-mins[j+1])
		if weights[j] > 0 {
			upper = min(upper, room/weights[j])
		}
		for v := max(floor[j], left-maxs[j+1]); v <= upper; v++ {
			*budget--
			if *budget < 0 {
				return nil, fmt.Errorf("score search exceeded max_states")
			}
			r, e := scan(j+1, left-v, room-weights[j]*v)
			if e != nil {
				return nil, e
			}
			for _, s := range ordered(r) {
				*budget--
				if *budget < 0 {
					return nil, fmt.Errorf("score search exceeded max_states")
				}
				w := s + weights[j]*v
				z := out[w]
				if z == nil {
					z = &bucket{}
					out[w] = z
				}
				z.n.Add(&z.n, &r[s].n)
				for _, a := range r[s].samples {
					if len(z.samples) >= samples {
						break
					}
					a[j] = v
					z.samples = append(z.samples, a)
				}
			}
		}
		memo[k] = out
		return out, nil
	}
	return scan(0, total, limit)
}
