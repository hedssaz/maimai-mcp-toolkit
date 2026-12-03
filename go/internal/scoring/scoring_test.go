package scoring

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCountGolden(t *testing.T) {
	v, e := scoreCounts(context.Background(), json.RawMessage(`{"counts":{"tap":{"great":2},"break":{"perfect_high":1,"critical":1}}}`))
	if e != nil {
		t.Fatal(e)
	}
	got, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	golden, e := os.ReadFile(filepath.Join("..", "..", "..", "crates", "maimai-mcp", "src", "scoring", "golden", "score_counts.json"))
	if e != nil {
		t.Fatal(e)
	}
	var a, b any
	if e = json.Unmarshal(got, &a); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(golden, &b); e != nil {
		t.Fatal(e)
	}
	aa, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if !bytes.Equal(aa, bb) {
		t.Fatalf("count differs from Rust golden\ngot: %s\nwant: %s", aa, bb)
	}
}
func TestFindExactAndGroupConstraints(t *testing.T) {
	r, e := find(context.Background(), json.RawMessage(`{"note_totals":{"tap":2,"break":1},"score_mode":"dxacc","target_acc":"100.5000","allowed_judgments":{"tap":"ap","break":"ap"},"max_solutions":0}`))
	if e != nil {
		t.Fatal(e)
	}
	out := r.(object)
	if out["found"] != true || out["returned_solution_count"] != 0 || out["truncated"] != true {
		t.Fatal(r)
	}
}
func TestBoundedSolver(t *testing.T) {
	_, e := find(context.Background(), json.RawMessage(`{"note_totals":{"tap":1000},"target_score":10000,"max_states":10}`))
	if e == nil {
		t.Fatal("state budget unenforced")
	}
}

func TestDXAchievementSearchGolden(t *testing.T) {
	v, e := find(context.Background(), json.RawMessage(`{"note_totals":{"tap":2,"break":1},"score_mode":"dxacc","target_acc":"100.5000%","display_mode":"floor","max_solutions":0}`))
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join("..", "..", "..", "crates", "maimai-mcp", "src", "scoring", "golden", "dxacc_count_only.json"))
	if e != nil {
		t.Fatal(e)
	}
	got, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	var a, b any
	if e = json.Unmarshal(got, &a); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &b); e != nil {
		t.Fatal(e)
	}
	aa, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if !bytes.Equal(aa, bb) {
		t.Fatalf("search differs from Rust golden\ngot: %s\nwant: %s", aa, bb)
	}
}
