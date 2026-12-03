package catalog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

func atomicWrite(path string, b []byte) error {
	dir := filepath.Dir(path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".write-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func (c *Catalog) alias(p object, tool string) (object, error) {
	kind := text(p["kind"])
	switch kind {
	case "", "song":
		kind = "song"
	case "artist", "曲师":
		kind = "artist"
	case "charter", "谱师":
		kind = "charter"
	default:
		return nil, fmt.Errorf("unknown alias kind")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if tool == "list_maimai_aliases" {
		q := text(p["query"])
		if id := text(p["song_id"]); id != "" {
			q = id
		}
		if q == "" {
			q = text(p["title"])
		}
		if kind == "song" {
			limit, e := intArg(p["limit"], 20, 1, 200)
			if e != nil {
				return nil, e
			}
			set := []object{}
			total := 0
			for _, s := range c.songs {
				a := c.songAliases(s)
				if len(a) == 0 {
					continue
				}
				rank, _, _ := c.queryMatch(s, q)
				if rank < 0 {
					continue
				}
				total++
				if len(set) >= limit {
					continue
				}
				item := c.songJSON(hit{song: s})
				for _, k := range []string{"matched_charts", "levels", "ds", "regions", "image_name", "image_url", "source_fields", "bpm", "genre", "version", "is_new", "is_locked", "release_date", "available_chart_types", "primary_source"} {
					delete(item, k)
				}
				item["song_id"], item["alias_count"] = item["id"], len(a)
				set = append(set, item)
			}
			return object{"count": len(set), "total_matches": total, "truncated": len(set) < total, "criteria": object{"query": q, "limit": limit}, "songs": set}, nil
		}
		rows := map[string][]string{}
		for _, a := range c.aliases {
			if a.Kind == kind && (c.contains(a.Canonical, q) || c.contains(a.Alias, q)) {
				rows[a.Canonical] = append(rows[a.Canonical], a.Alias)
			}
		}
		names := []string{}
		for k := range rows {
			names = append(names, k)
		}
		sort.Strings(names)
		entries := []object{}
		for _, k := range names {
			slices.Sort(rows[k])
			entries = append(entries, object{"canonical": k, "count": len(rows[k]), "aliases": rows[k]})
		}
		return object{"kind": kind, "count": len(entries), "entries": entries, "document": "aliases.json"}, nil
	}
	if c.stateDir == "" {
		return nil, fmt.Errorf("alias storage is not configured")
	}
	needle := text(p["alias"])
	if c.norm(needle) == "" || len(needle) > 256 {
		return nil, fmt.Errorf("alias required and must be at most 256 bytes")
	}
	wanted := aliasEntry{Kind: kind, Canonical: text(p["canonical"]), Alias: needle}
	r := object{"kind": kind, "document": "aliases.json"}
	var matched *song
	if kind == "song" {
		id, title := text(p["song_id"]), text(p["title"])
		if id == "" && title == "" {
			return nil, fmt.Errorf("song_id or exact title is required")
		}
		for _, s := range c.songs {
			if id != "" && s.ID != strings.TrimPrefix(id, "id") {
				continue
			}
			if title != "" && c.norm(s.Title) != c.norm(title) {
				continue
			}
			if matched != nil {
				return nil, fmt.Errorf("multiple songs match; specify song_id")
			}
			matched = s
		}
		if matched == nil {
			return nil, fmt.Errorf("song not found")
		}
		wanted.Canonical, wanted.ID = matched.Title, matched.ID
		r["song_id"], r["title"] = idValue(matched.ID), matched.Title
	} else {
		if wanted.Canonical == "" || len(wanted.Canonical) > 256 {
			return nil, fmt.Errorf("canonical name is required")
		}
		r["canonical"] = wanted.Canonical
	}
	idx := slices.IndexFunc(c.aliases, func(a aliasEntry) bool {
		return a.Kind == kind && c.norm(a.Canonical) == c.norm(wanted.Canonical) && a.ID == wanted.ID && c.norm(a.Alias) == c.norm(wanted.Alias)
	})
	current := append([]aliasEntry{}, c.aliases...)
	if tool == "add_maimai_alias" {
		if idx < 0 {
			current = append(current, wanted)
		}
		r["alias"], r["existed"] = needle, idx >= 0
	} else {
		if idx < 0 {
			return nil, fmt.Errorf("custom alias does not exist")
		}
		current = slices.Delete(current, idx, idx+1)
		r["removed_alias"] = needle
	}
	b, e := json.MarshalIndent(current, "", "  ")
	if e != nil {
		return nil, e
	}
	if e = atomicWrite(filepath.Join(c.stateDir, "aliases.json"), b); e != nil {
		return nil, fmt.Errorf("cannot persist aliases")
	}
	c.aliases = current
	names := []string{}
	for _, a := range current {
		if a.Kind == kind && c.norm(a.Canonical) == c.norm(wanted.Canonical) && a.ID == wanted.ID {
			names = append(names, a.Alias)
		}
	}
	sort.Strings(names)
	if tool == "add_maimai_alias" {
		r["aliases"] = names
	} else {
		r["remaining_aliases"] = names
	}
	return r, nil
}

type endpoint struct{ file, url string }

var endpoints = map[string][]endpoint{
	"lxns":        {{"lxns_song_list.json", "https://maimai.lxns.net/api/v0/maimai/song/list"}, {"lxns_alias_list.json", "https://maimai.lxns.net/api/v0/maimai/alias/list"}},
	"yuzu":        {{"music_alias.json", "https://www.yuzuchan.moe/api/maimaidx/maimaidxalias"}},
	"divingfish":  {{"divingfish_song_list.json", "https://www.diving-fish.com/api/maimaidxprober/music_data"}},
	"chart_stats": {{"divingfish_chart_stats.json", "https://www.diving-fish.com/api/maimaidxprober/chart_stats"}},
	"plate":       {{"maimaidxplate.json", "https://www.yuzuchan.moe/api/maimaidx/maimaidxplate"}},
}

func (c *Catalog) refresh(ctx context.Context, p object) (object, error) {
	list := stringsOf(p["sources"])
	if len(list) == 0 {
		list = stringsOf(p["source"])
	}
	if len(list) == 0 || slices.Contains(list, "all") {
		list = []string{"lxns", "yuzu", "divingfish", "chart_stats", "plate"}
	}
	for _, s := range list {
		if _, ok := endpoints[s]; !ok {
			return nil, fmt.Errorf("unknown catalog source %q", s)
		}
	}
	slices.Sort(list)
	list = slices.Compact(list)
	ttl := 0.0208
	if p["ttl_days"] != nil {
		v, ok := val(p["ttl_days"])
		if !ok || v < 0 || v > 365 {
			return nil, fmt.Errorf("invalid ttl_days")
		}
		ttl = v
	}
	timeout, e := intArg(p["timeout_seconds"], 30, 1, 120)
	if e != nil {
		return nil, e
	}
	check, force, bg := p["check_only"] == true, p["force"] == true, p["background"] == true
	if check || (!bg && !force) {
		return c.refreshSelected(ctx, list, ttl, force, check, time.Duration(timeout)*time.Second)
	}
	var token [12]byte
	if _, e = rand.Read(token[:]); e != nil {
		return nil, fmt.Errorf("cannot create refresh job")
	}
	id := hex.EncodeToString(token[:])
	c.mu.Lock()
	if len(c.jobs) >= 128 {
		for key, j := range c.jobs {
			if j["status"] != "running" {
				delete(c.jobs, key)
				break
			}
		}
	}
	if len(c.jobs) >= 128 {
		c.mu.Unlock()
		return nil, fmt.Errorf("too many outstanding refresh jobs")
	}
	c.jobs[id] = object{"jobId": id, "status": "running"}
	c.mu.Unlock()
	go func() {
		bctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout+10)*time.Second)
		defer cancel()
		result, e := c.refreshSelected(bctx, list, ttl, force, false, time.Duration(timeout)*time.Second)
		info := object{"jobId": id, "status": "complete", "result": result}
		if e != nil {
			info["status"], info["error"] = "failed", e.Error()
		}
		c.mu.Lock()
		c.jobs[id] = info
		c.mu.Unlock()
	}()
	return object{"jobId": id, "status": "running"}, nil
}
func (c *Catalog) job(p object) (object, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v := c.jobs[text(p["jobId"])]
	if v == nil {
		return nil, fmt.Errorf("refresh job not found")
	}
	return v, nil
}
func fetchSource(ctx context.Context, client *http.Client, ep endpoint) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, ep.url, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", "maimai-mcp-toolkit Go catalog")
	resp, e := client.Do(req)
	if e != nil {
		return nil, fmt.Errorf("source request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("source HTTP %d", resp.StatusCode)
	}
	const maxBytes = 32 << 20
	b, e := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if e != nil || len(b) > maxBytes || !json.Valid(b) {
		return nil, fmt.Errorf("invalid or oversized source response")
	}
	return b, nil
}
func (c *Catalog) refreshSelected(ctx context.Context, list []string, ttl float64, force, check bool, timeout time.Duration) (object, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	c.mu.RLock()
	rows := []object{}
	selected := []endpoint{}
	for _, s := range list {
		status := "fresh"
		row := object{"source": s}
		var age float64
		for _, ep := range endpoints[s] {
			info, e := os.Stat(c.sourcePath(ep.file))
			if e != nil {
				status = "stale"
			} else {
				age = max(age, time.Since(info.ModTime()).Hours()/24)
				if age >= ttl {
					status = "stale"
				}
			}
		}
		if force || status == "stale" {
			selected = append(selected, endpoints[s]...)
		}
		row["status"], row["age_days"] = status, age
		rows = append(rows, row)
	}
	c.mu.RUnlock()
	result := object{"sources": rows, "check_only": check, "updated": false}
	if check || len(selected) == 0 {
		return result, nil
	}
	if c.stateDir == "" {
		return nil, fmt.Errorf("catalog refresh storage is not configured")
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	data := make([][]byte, len(selected))
	errs := make([]error, len(selected))
	var wg sync.WaitGroup
	for i, ep := range selected {
		wg.Add(1)
		go func() { defer wg.Done(); data[i], errs[i] = fetchSource(ctx, client, ep) }()
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			return nil, fmt.Errorf("%s: %w", selected[i].file, e)
		}
	}
	dir := filepath.Join(c.stateDir, "sources")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, fmt.Errorf("cannot prepare catalog source directory")
	}
	gen, e := os.MkdirTemp(dir, "generation-")
	if e != nil {
		return nil, fmt.Errorf("cannot prepare catalog generation")
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(gen)
		}
	}()
	for _, eps := range endpoints {
		for _, ep := range eps {
			b, e := os.ReadFile(c.sourcePath(ep.file))
			if e == nil {
				if e = os.WriteFile(filepath.Join(gen, ep.file), b, 0600); e != nil {
					return nil, fmt.Errorf("cannot copy catalog snapshot")
				}
			}
		}
	}
	for i, ep := range selected {
		if e = os.WriteFile(filepath.Join(gen, ep.file), data[i], 0600); e != nil {
			return nil, fmt.Errorf("cannot write catalog snapshot")
		}
	}
	candidate := &Catalog{dataDir: c.dataDir, stateDir: c.stateDir, generation: filepath.Base(gen)}
	if e = candidate.reload(); e != nil {
		return nil, fmt.Errorf("refreshed catalog snapshot is invalid")
	}
	if e = atomicWrite(filepath.Join(dir, "CURRENT"), []byte(candidate.generation)); e != nil {
		return nil, fmt.Errorf("cannot publish catalog snapshot")
	}
	c.mu.Lock()
	c.generation, c.songs, c.simplified, c.latestCN = candidate.generation, candidate.songs, candidate.simplified, candidate.latestCN
	c.mu.Unlock()
	keep = true
	// Retain old generations because another process may still be reading them.
	result["updated"] = true
	rows = append(rows, object{"status": "published", "files": len(selected)})
	result["sources"] = rows
	return result, nil
}
func validGeneration(s string) bool {
	return filepath.Base(s) == s && strings.HasPrefix(s, "generation-")
}
