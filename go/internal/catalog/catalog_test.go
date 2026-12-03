package catalog

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func bundled(t *testing.T) (*Catalog, string) {
	t.Helper()
	d := t.TempDir()
	c, e := Open(filepath.Join("..", "..", "..", "data"), d)
	if e != nil {
		t.Fatal(e)
	}
	return c, d
}
func call(t *testing.T, c *Catalog, name, args string) any {
	t.Helper()
	v, e := c.Handlers()[name](context.Background(), json.RawMessage(args))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestBundledSearchAndScoringLookup(t *testing.T) {
	c, _ := bundled(t)
	v := call(t, c, "search_maimai_songs", `{"query":"真爱歌","difficulty":"红","format":"json"}`).(object)
	if v["count"] != 1 {
		t.Fatalf("unexpected search result count %v", v["count"])
	}
	s := v["songs"].([]object)[0]
	if s["id"] != 8 || s["title"] != "True Love Song" {
		t.Fatalf("wrong song")
	}
	for _, ch := range s["matched_charts"].([]object) {
		if ch["difficulty_index"] != 2 {
			t.Fatal(ch)
		}
	}
	r := call(t, c, "find_score_combinations", `{"song_id":8,"difficulty":"Basic","target_score":0,"allowed_judgments":{"tap":"miss","hold":"miss","slide":"miss","break":"miss"},"max_states":200000,"format":"json"}`).(object)
	if r["calculated"] != true || r["found"] != true {
		t.Fatalf("lookup did not resolve: reason=%v found=%v", r["reason"], r["found"])
	}
}
func TestAliasPersistence(t *testing.T) {
	c, state := bundled(t)
	call(t, c, "add_maimai_alias", `{"song_id":8,"alias":"fictional unique alias 123","format":"json"}`)
	fresh, e := Open(c.dataDir, state)
	if e != nil {
		t.Fatal(e)
	}
	v := call(t, fresh, "search_maimai_songs", `{"query":"fictional unique alias 123","format":"json"}`).(object)
	if v["count"] != 1 {
		t.Fatal("new alias not restored")
	}
	call(t, fresh, "delete_maimai_alias", `{"song_id":8,"alias":"fictional unique alias 123","format":"json"}`)
	v = call(t, fresh, "search_maimai_songs", `{"query":"fictional unique alias 123","format":"json"}`).(object)
	if v["count"] != 0 {
		t.Fatal("deleted alias still found")
	}
}
func TestTodayDeterministic(t *testing.T) {
	c, _ := bundled(t)
	p := object{"qq": "123456789", "offset": "-500"}
	d := time.Date(2026, 2, 4, 12, 0, 0, 0, time.UTC)
	a, e := c.today(p, d)
	if e != nil {
		t.Fatal(e)
	}
	b, e := c.today(p, d)
	if e != nil {
		t.Fatal(e)
	}
	if a["text"] != b["text"] || a["rp"] != b["rp"] {
		t.Fatalf("unstable today result")
	}
}
func TestRefreshOnlyDoesNotPublish(t *testing.T) {
	c, _ := bundled(t)
	v := call(t, c, "refresh_maimai_sources", `{"sources":["divingfish","chart_stats"],"ttl_days":0,"check_only":true,"format":"json"}`).(object)
	if v["updated"] != false || len(v["sources"].([]object)) != 2 || c.generation != "" {
		t.Fatal(v)
	}
}
