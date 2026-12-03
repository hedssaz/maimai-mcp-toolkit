// maimai-public serves the public MCP in a single Go process.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"maimai-mcp-toolkit-go/internal/catalog"
	"maimai-mcp-toolkit-go/internal/mcp"
	"maimai-mcp-toolkit-go/internal/rankings"
	"maimai-mcp-toolkit-go/internal/render"
	"maimai-mcp-toolkit-go/internal/scores"
)

//go:generate cp ../../../contracts/public/catalog.json ../../../contracts/public/identity.json ../../../contracts/public/oauth.json ../../../contracts/public/rankings.json ../../../contracts/public/render.json ../../../contracts/public/score_query.json ../../../contracts/public/scores.json frozen/
//go:embed frozen/*.json
var contracts embed.FS

type tool = func(context.Context, json.RawMessage) (any, error)

func env(fallback string, keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return fallback
}

func run(ctx context.Context, in io.Reader, out io.Writer) error {
	list, err := mcp.LoadPublic(contracts, "frozen", "0.1.0")
	if err != nil {
		return errors.New("公开工具契约无效")
	}
	data := env("data", "MAIMAI_DATA_DIR")
	// Do not open or mutate the Rust SQLite database: this preview has its own state.
	state := env(filepath.Join(data, "go-state"), "MAIMAI_GO_STATE_DIR")
	library, err := catalog.Open(data, state)
	if err != nil {
		return errors.New("无法加载公开曲库，请检查 MAIMAI_DATA_DIR")
	}
	score := scores.New(scores.Config{DataDir: data, StateDir: state}).Handlers()
	rank := rankings.New(ctx, rankings.Config{StateDir: state,
		NapCatURL: env("", "NAPCAT_BASE_URL"), NapCatToken: env("", "NAPCAT_ACCESS_TOKEN", "NAPCAT_TOKEN"),
		B50: score["query_b50"], Records: score["query_maimai_player_records"],
	}).Handlers()
	drawing := render.New(render.Config{DataDir: data,
		StaticDir: env("maimaidx_render_mcp/static", "MAIMAIDX_STATIC_DIR", "B50_IMAGE_YUZU_STATIC_DIR", "B50_IMAGE_STATIC_DIR"),
		OutputDir: env("maimai-images", "MAIMAIDX_RENDER_OUTPUT_DIR", "B50_IMAGE_OUTPUT_DIR"),
		CoverDir:  env("cover_cache", "MAIMAIDX_COVER_CACHE_DIR", "B50_IMAGE_COVER_CACHE_DIR"),
		B50:       score["query_b50"], ComputedB50: score["query_computed_b50"], Records: score["query_maimai_player_records"], Ranking: ratingRanking(score["diving_fish_api"]),
	}).Handlers()
	all := map[string]mcp.Handler{}
	for _, group := range []map[string]tool{library.Handlers(), score, rank, drawing} {
		for name, handler := range group {
			if all[name] != nil {
				return fmt.Errorf("重复的公开工具：%s", name)
			}
			if handler == nil {
				return fmt.Errorf("未实现的公开工具：%s", name)
			}
			_, isScore := score[name]
			all[name] = toolResult(name, handler, isScore)
		}
	}
	server, err := mcp.New(list, all)
	if err != nil {
		return err
	}
	return server.Serve(ctx, in, out)
}

// A domain failure is a tool result, not a broken JSON-RPC connection.
func toolResult(name string, call tool, score bool) mcp.Handler {
	return func(ctx context.Context, raw json.RawMessage) (mcp.Result, error) {
		v, err := call(ctx, raw)
		if err != nil {
			var rpc *mcp.RPCError
			if errors.As(err, &rpc) {
				return mcp.Result{}, rpc
			}
			code, message := "TOOL_ERROR", "工具执行失败，请检查参数与运行配置。"
			var status any
			var remote *scores.HTTPError
			if errors.As(err, &remote) {
				code, message, status = "PROVIDER_ERROR", "查分服务请求失败。", remote.Status
				if remote.Code == "consent_required" {
					code, message = "AUTH_REQUIRED", "请先在水鱼授权这个应用。"
				}
			} else if errors.Is(err, context.DeadlineExceeded) {
				code, message = "TIMEOUT", "查询超时。"
			}
			result := mcp.ToolError(message)
			result.StructuredContent = map[string]any{"error": map[string]any{"code": code, "message": message, "status": status, "body": nil}}
			return result, nil
		}
		if r, ok := v.(mcp.Result); ok {
			return r, nil
		}
		if s, ok := v.(string); ok {
			return mcp.Text(s), nil
		}
		result, err := mcp.JSON(v)
		if err == nil && score {
			if human := scores.Text(name, raw, v); human != "" {
				result.Content = mcp.Text(human).Content
			}
		}
		return result, err
	}
}

// A rating ranking render uses the public provider ranking, not a group's B50 cache.
func ratingRanking(api tool) tool {
	if api == nil {
		return nil
	}
	return func(ctx context.Context, _ json.RawMessage) (any, error) {
		result, err := api(ctx, json.RawMessage(`{"operation":"maimai_rating_ranking_get"}`))
		if err != nil {
			return nil, err
		}
		if p, ok := result.(map[string]any); ok {
			for _, k := range []string{"data", "body"} {
				if value := p[k]; value != nil {
					return value, nil
				}
			}
		}
		return result, nil
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "maimai-public:", err)
		os.Exit(1)
	}
}
