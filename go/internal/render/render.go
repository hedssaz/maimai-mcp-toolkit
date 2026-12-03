// Package render implements the public image and progress tools without a subprocess.
package render

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/image/font/opentype"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

type Handler = func(context.Context, json.RawMessage) (any, error)

type Config struct {
	DataDir, OutputDir, StaticDir, CoverDir, FontPath string
	B50, ComputedB50, Records, Ranking                Handler
}
type Service struct {
	cfg      Config
	fontOnce sync.Once
	outputMu sync.Mutex
	fontData *opentype.Font
}
type fields = map[string]any

func New(cfg Config) *Service { return &Service{cfg: cfg} }

func (s *Service) Handlers() map[string]Handler {
	m := map[string]Handler{}
	for _, name := range []string{"b50", "plate", "plate_batch", "rating", "progress", "music_info", "music_info_batch", "music_score", "music_global_stats", "rise_score", "score_list", "rating_ranking", "plate_progress", "plate_progress_batch"} {
		m["render_maimai_"+name] = func(ctx context.Context, raw json.RawMessage) (any, error) {
			var args fields
			if err := json.Unmarshal(raw, &args); err != nil || args == nil {
				return nil, errors.New("参数必须为 JSON 对象")
			}
			switch name {
			case "music_info", "music_info_batch", "music_score", "music_global_stats":
				return s.music(ctx, name, args)
			case "plate", "plate_batch", "plate_progress", "plate_progress_batch":
				return s.plate(ctx, name, args)
			default:
				return s.player(ctx, name, args)
			}
		}
	}
	return m
}

func str(m fields, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if t := strings.TrimSpace(v); t != "" {
				return t
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case json.Number:
			return v.String()
		}
	}
	return ""
}
func number(m fields, keys ...string) float64 {
	v, _ := strconv.ParseFloat(str(m, keys...), 64)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
func truth(m fields, k string) bool { v, _ := m[k].(bool); return v }
func object(v any) fields           { m, _ := v.(map[string]any); return m }
func array(v any) []any             { a, _ := v.([]any); return a }
func hasPlayer(a fields) bool       { return str(a, "qq", "username") != "" }
func (s *Service) call(ctx context.Context, h Handler, a fields) (any, error) {
	if h == nil {
		return nil, errors.New("成绩服务尚未配置")
	}
	b, e := json.Marshal(a)
	if e != nil {
		return nil, e
	}
	v, e := h(ctx, b)
	if e != nil {
		return nil, e
	}
	if t, ok := v.(string); ok {
		b = []byte(t)
	} else if b, e = json.Marshal(v); e != nil {
		return nil, e
	}
	var norm any
	if e = json.Unmarshal(b, &norm); e != nil {
		return nil, errors.New("成绩服务未返回有效 JSON")
	}
	return norm, nil
}
func (s *Service) read(name string, into any) error {
	b, e := os.ReadFile(filepath.Join(s.cfg.DataDir, name))
	if e != nil {
		return fmt.Errorf("缺少本地数据 %s", name)
	}
	if e = json.Unmarshal(b, into); e != nil {
		return fmt.Errorf("无法读取本地数据 %s", name)
	}
	return nil
}
func batch(items, errors []fields, images bool) fields {
	if items == nil {
		items = []fields{}
	}
	out := fields{"results": items}
	if images && len(items) > 0 {
		out["images"] = items
	}
	if len(errors) > 0 {
		out["errors"] = errors
	}
	return out
}
