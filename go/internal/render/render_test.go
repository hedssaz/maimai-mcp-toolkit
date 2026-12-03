package render

import (
	"context"
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fake(_ context.Context, _ json.RawMessage) (any, error) {
	entry := fields{"songId": "8", "title": "True Love Song", "levelIndex": 3, "achievements": 100.5, "dxScore": 900, "ra": 279, "fc": "app"}
	return fields{"player": fields{"username": "fixture"}, "records": []fields{entry}, "charts": fields{"sd": []fields{entry}, "dx": []fields{}}, "data": []fields{{"username": "fixture", "rating": 15300}}}, nil
}

func TestPublicRenderHandlers(t *testing.T) {
	out := t.TempDir()
	s := New(Config{DataDir: filepath.Join("..", "..", "..", "data"), OutputDir: out, StaticDir: filepath.Join("..", "..", "..", "maimaidx_render_mcp", "static"),
		B50: fake, ComputedB50: fake, Records: fake, Ranking: fake})
	h := s.Handlers()
	if len(h) != 14 {
		t.Fatalf("handlers: %d", len(h))
	}
	for _, v := range []struct {
		name, raw string
		shape     string
	}{
		{"b50", `{"qq":"42","style":"legacy"}`, "image"},
		{"b50", `{"qq":"42","source":"fitted"}`, "image"},
		{"music_info", `{"music_id":"383","songType":"standard"}`, "image"},
		{"music_info", `{"query":"true love song","songType":"standard"}`, "image"},
		{"music_info_batch", `{"items":["8","no-such-track-fixture"],"songType":"standard"}`, "batch"},
		{"music_global_stats", `{"music_id":"8","songType":"standard","level_index":3}`, "image"},
		{"music_score", `{"qq":"42","music_id":"8","songType":"standard"}`, "image"},
		{"plate", `{"qq":"42","version":"真","plan":"将"}`, "image"},
		{"plate_batch", `{"qq":"42","versions":["真","超"],"plan":"神"}`, "batch"},
		{"plate_progress", `{"qq":"42","version":"真","plan":"将"}`, "text"},
		{"plate_progress_batch", `{"qq":"42","versions":["真","超"],"plan":"神"}`, "textBatch"},
		{"rating", `{"qq":"42","rating":"12"}`, "image"},
		{"progress", `{"qq":"42","level":"12","plan":"ap","category":"completed"}`, "image"},
		{"rise_score", `{"qq":"42","level":"12","algorithm":"expected"}`, "image"},
		{"score_list", `{"qq":"42","ds":12.4}`, "image"},
		{"rating_ranking", `{"qq":"42"}`, "image"},
	} {
		t.Run(v.name+"/"+v.raw, func(t *testing.T) {
			res, e := h["render_maimai_"+v.name](context.Background(), json.RawMessage(v.raw))
			if e != nil {
				t.Fatal(e)
			}
			switch v.shape {
			case "text":
				if x, ok := res.(string); !ok || !strings.Contains(x, "Master") {
					t.Fatalf("bad progress: %T %v", res, res)
				}
			case "textBatch":
				if got, _ := object(res)["results"].([]fields); len(got) != 2 || str(got[0], "text") == "" {
					t.Fatalf("bad results: %v", res)
				}
			case "image":
				assertPNG(t, object(res), out)
			case "batch":
				got, _ := object(res)["images"].([]fields)
				if len(got) == 0 {
					t.Fatalf("bad results %v", res)
				}
				for _, im := range got {
					assertPNG(t, im, out)
				}
			}
		})
	}
}
func assertPNG(t *testing.T, m fields, dir string) {
	t.Helper()
	path := str(m, "imagePath")
	if filepath.Dir(path) != dir || str(m, "mimeType") != "image/png" {
		t.Fatalf("bad PNG descriptor: %v", m)
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	img, format, e := image.DecodeConfig(f)
	if e != nil || format != "png" || img.Width != m["width"] || img.Height != m["height"] {
		t.Fatalf("bad PNG: %v %s %v", img, format, e)
	}
}
func TestRatingUsesIntegerFloor(t *testing.T) {
	if v := rating(12.4, 100.5); v != 279 {
		t.Fatalf("got %.0f", v)
	}
}
func TestRejectInvalidDifficultyAndUnconfiguredRecords(t *testing.T) {
	s := New(Config{DataDir: filepath.Join("..", "..", "..", "data")})
	h := s.Handlers()
	for k, v := range map[string]string{
		"render_maimai_music_global_stats": `{"music_id":"8","level_index":8}`,
		"render_maimai_music_score":        `{"qq":"42","music_id":"8"}`,
		"render_maimai_b50":                `[]`,
	} {
		if res, err := h[k](context.Background(), json.RawMessage(v)); err == nil {
			t.Fatalf("%s unexpected success: %v", k, res)
		}
	}
}

func TestCustomPlateRichMembers(t *testing.T) {
	data := t.TempDir()
	original, e := os.ReadFile(filepath.Join("..", "..", "..", "data", "divingfish_song_list.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(data, "divingfish_song_list.json"), original, 0600); e != nil {
		t.Fatal(e)
	}
	custom := `{"plates":{"自定义":{"songs":[8,{"id":"external-fixture","title":"外部曲","type":"DX","levels":["12"],"constants":[12.1]}]}}}`
	if e = os.WriteFile(filepath.Join(data, "custom_plates.json"), []byte(custom), 0600); e != nil {
		t.Fatal(e)
	}
	s := New(Config{DataDir: data, OutputDir: t.TempDir(), Records: fake})
	out, e := s.Handlers()["render_maimai_plate_progress"](context.Background(), json.RawMessage(`{"qq":"42","version":"自定义","plan":"将","server":"custom"}`))
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(out.(string), "外部曲") {
		t.Fatalf("custom defined chart omitted: %v", out)
	}
}
func TestCleanupPNGsOnlyOwnOutput(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "maimai-12.png")
	foreign := filepath.Join(dir, "foreign.png")
	link := filepath.Join(dir, "maimai-13.png")
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour)
	for _, p := range []string{stale, foreign} {
		if e := os.WriteFile(p, []byte("x"), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Chtimes(p, old, old); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(foreign, link); e != nil {
		t.Skip(e)
	}
	cleanupPNGs(dir, "", now)
	if _, e := os.Lstat(stale); !os.IsNotExist(e) {
		t.Fatalf("stale image still present: %v", e)
	}
	for _, p := range []string{foreign, link} {
		if _, e := os.Lstat(p); e != nil {
			t.Fatal(e)
		}
	}
}
