package rankings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Handler = func(context.Context, json.RawMessage) (any, error)
type Config struct {
	StateDir     string
	NapCatURL    string
	NapCatToken  string
	B50, Records Handler
}
type Service struct {
	cfg    Config
	client *http.Client
	mu     sync.Mutex
	jobs   map[string]*Job
	ctx    context.Context
}
type Job struct {
	Status      string    `json:"status"`
	StartedAt   time.Time `json:"startedAt"`
	MemberCount int       `json:"memberCount"`
	Processed   int       `json:"processedCount"`
	Error       string    `json:"error,omitempty"`
}
type Row struct {
	Rank         int      `json:"rank"`
	QQ           string   `json:"qq"`
	Name         string   `json:"displayName"`
	Rating       float64  `json:"rating"`
	Achievements float64  `json:"achievements"`
	DXScore      float64  `json:"dxScore"`
	Fit          *float64 `json:"fitIndex"`
	Data         any      `json:"data"`
}
type snapshot struct {
	FetchedAt   time.Time `json:"fetchedAt"`
	MemberCount int       `json:"memberCount"`
	Rows        []Row     `json:"rows"`
}
type args struct {
	Group       string          `json:"groupId"`
	QQ          string          `json:"qq"`
	Target      string          `json:"target"`
	Rank        int             `json:"rank"`
	Force       bool            `json:"forceRefresh"`
	NoCache     bool            `json:"noCache"`
	Sort        string          `json:"sortBy"`
	Order       string          `json:"sortOrder"`
	Mode        string          `json:"outputMode"`
	RatingMin   *float64        `json:"ratingMin"`
	RatingMax   *float64        `json:"ratingMax"`
	FitMin      *float64        `json:"fitIndexMin"`
	FitMax      *float64        `json:"fitIndexMax"`
	AchMin      *float64        `json:"achievementsMin"`
	AchMax      *float64        `json:"achievementsMax"`
	Limit       int             `json:"outputLimit"`
	Start       int             `json:"startRank"`
	End         int             `json:"endRank"`
	Context     int             `json:"contextSize"`
	Max         int             `json:"maxMembers"`
	Delay       *int            `json:"queryDelayMs"`
	SearchLimit int             `json:"searchLimit"`
	Timeout     *int            `json:"timeoutMs"`
	URL         string          `json:"napcatBaseUrl"`
	SongQuery   string          `json:"songQuery"`
	Music       json.RawMessage `json:"musicId"`
	Level       *int            `json:"levelIndex"`
	Type        string          `json:"songType"`
}

var id = regexp.MustCompile(`^[0-9]{1,20}$`)

const ttl = 24 * time.Hour

func New(ctx context.Context, cfg Config) *Service {
	if cfg.NapCatURL == "" {
		cfg.NapCatURL = "http://napcat:3000/"
	}
	return &Service{cfg: cfg, ctx: ctx, jobs: make(map[string]*Job), client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (s *Service) Handlers() map[string]Handler {
	handlers := map[string]Handler{}
	for _, t := range []struct{ name, ns, op string }{
		{"group_b50_report", "b50", "report"}, {"group_b50_cache_status", "b50", "cache"}, {"group_b50_job_status", "b50", "job"}, {"group_b50_member_rank", "b50", "member"}, {"group_b50_rank_at", "b50", "rank"}, {"clear_group_b50_cache", "b50", "clear"},
		{"group_song_score_report", "song_score", "report"}, {"group_song_score_member_rank", "song_score", "member"}, {"group_song_score_cache_status", "song_score", "cache"}, {"group_song_score_job_status", "song_score", "job"}, {"clear_group_song_score_cache", "song_score", "clear"},
	} {
		handlers[t.name] = func(ctx context.Context, raw json.RawMessage) (any, error) { return s.handle(ctx, t.ns, t.op, raw) }
	}
	return handlers
}

func (s *Service) path(ns, group string) string {
	return filepath.Join(s.cfg.StateDir, "rankings", ns+"-"+group+".json")
}
func read(path string) (map[string]snapshot, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]snapshot{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out map[string]snapshot
	if err = json.NewDecoder(io.LimitReader(f, 64<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]snapshot{}
	}
	return out, nil
}
func write(path string, v map[string]snapshot) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ranking-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(v); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (s *Service) handle(ctx context.Context, ns, op string, raw json.RawMessage) (any, error) {
	var a args
	if json.Unmarshal(raw, &a) != nil || !id.MatchString(a.Group) {
		return nil, errors.New("groupId 必须为数字字符串")
	}
	if a.URL != "" && strings.TrimRight(a.URL, "/") != strings.TrimRight(s.cfg.NapCatURL, "/") {
		return nil, errors.New("仅允许已配置的 NapCat 地址")
	}
	if a.Timeout != nil && (*a.Timeout < 1000 || *a.Timeout > 60000) {
		return nil, errors.New("timeoutMs 超出范围")
	}
	if a.Max < 0 || a.Max > 10000 || (a.Delay != nil && (*a.Delay < 0 || *a.Delay > 60000)) || a.Context < 0 || a.Context > 100 || a.Limit < 0 || a.Start < 0 || a.End < 0 || (a.End > 0 && a.Start > a.End) {
		return nil, errors.New("排行参数超出范围")
	}
	if op == "rank" && a.Rank < 1 {
		return nil, errors.New("rank 必须大于 0")
	}
	target := strings.TrimSpace(a.QQ)
	if target == "" {
		target = strings.TrimSpace(a.Target)
	}
	if op == "member" && !id.MatchString(target) {
		return nil, errors.New("需要明确的 QQ 号")
	}
	if a.Order != "" && a.Order != "asc" && a.Order != "desc" {
		return nil, errors.New("sortOrder 应为 asc 或 desc")
	}
	if a.Level != nil && (*a.Level < 0 || *a.Level > 4) {
		return nil, errors.New("levelIndex 必须在 0 到 4")
	}
	if ns == "b50" && a.Sort != "" && a.Sort != "rating" && a.Sort != "fitIndex" {
		return nil, errors.New("不支持的 sortBy")
	}
	if ns == "song_score" && a.Sort != "" && a.Sort != "achievements" && a.Sort != "ra" && a.Sort != "dxScore" {
		return nil, errors.New("不支持的 sortBy")
	}
	if a.Mode != "" && a.Mode != "rating" && a.Mode != "detail" {
		return nil, errors.New("outputMode 不受支持")
	}
	path := s.path(ns, a.Group)
	key := ns + ":" + a.Group
	candidateKey := "b50"
	if ns == "song_score" {
		candidateKey = "records"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snaps, err := read(path)
	if err != nil {
		return nil, errors.New("无法读取群排行榜缓存")
	}
	var snap snapshot
	if op == "job" || op == "cache" {
		for _, v := range snaps {
			if v.FetchedAt.After(snap.FetchedAt) {
				snap = v
			}
		}
	} else {
		snap = snaps[candidateKey]
	}
	exists := !snap.FetchedAt.IsZero()
	fresh := exists && time.Since(snap.FetchedAt) < ttl
	if a.Order == "" && ns == "b50" && (op == "report" || op == "job") {
		a.Order = "asc"
	}
	info := map[string]any{"groupId": a.Group, "feature": ns, "exists": exists, "cacheExists": exists, "fresh": fresh}
	if exists {
		info["fetchedAt"] = snap.FetchedAt
		info["memberCount"] = snap.MemberCount
		info["successCount"] = len(snap.Rows)
		info["skippedCount"] = snap.MemberCount - len(snap.Rows)
	}
	j := s.jobs[key]
	switch op {
	case "cache":
		return info, nil
	case "job":
		var job *Job
		if j != nil {
			copy := *j
			job = &copy
		}
		out := map[string]any{"groupId": a.Group, "feature": ns, "job": job, "cache": info}
		if exists {
			if ns == "song_score" {
				out["data"] = info
			} else {
				out["data"] = report(snap, a, ns, "report", target)
			}
		}
		return out, nil
	case "clear":
		if j != nil && j.Status == "running" {
			return nil, errors.New("后台任务仍在运行")
		}
		if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("无法清除排行缓存")
		}
		return map[string]any{"groupId": a.Group, "feature": ns, "cleared": len(snaps) > 0}, nil
	}
	if ns == "song_score" && len(a.Music) == 0 && a.SongQuery == "" && op == "member" {
		return nil, errors.New("需要 songQuery 或 musicId")
	}
	if !fresh || a.Force {
		if j == nil || j.Status != "running" {
			j = &Job{Status: "running", StartedAt: time.Now().UTC()}
			s.jobs[key] = j
			go s.refresh(candidateKey, path, ns, a, j)
		}
		copy := *j
		return map[string]any{"groupId": a.Group, "feature": ns, "job": copy, "cache": info, "text": "正在后台刷新，请用 job_status 查询进度。"}, nil
	}
	if ns == "song_score" && len(a.Music) == 0 && a.SongQuery == "" {
		return map[string]any{"groupId": a.Group, "cache": info, "cacheRefreshReason": "hit", "data": info}, nil
	}
	return report(snap, a, ns, op, target), nil
}

func canonicalChartID(v string) string {
	return strings.TrimLeft(strings.TrimSpace(v), "iIdD")
}
func canonicalSongType(v string) string {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "ST", "SD", "STANDARD":
		return "SD"
	case "DX", "DELUXE":
		return "DX"
	}
	return strings.ToUpper(strings.TrimSpace(v))
}
func field(obj map[string]any, names ...string) string {
	for _, n := range names {
		switch v := obj[n].(type) {
		case string:
			return v
		case json.Number:
			return v.String()
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}
func bestSong(data any, a args) (Row, bool) {
	raw, _ := json.Marshal(data)
	var doc struct {
		Records []map[string]any `json:"records"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if dec.Decode(&doc) != nil {
		return Row{}, false
	}
	var best Row
	found := false
	wanted := canonicalChartID(strings.Trim(string(a.Music), "\""))
	for _, record := range doc.Records {
		songID := canonicalChartID(field(record, "songId", "song_id", "musicId"))
		if wanted != "" && wanted != songID {
			continue
		}
		if wanted == "" && !strings.EqualFold(strings.TrimSpace(a.SongQuery), strings.TrimSpace(field(record, "title"))) {
			continue
		}
		if a.Level != nil && field(record, "levelIndex", "level_index") != strconv.Itoa(*a.Level) {
			continue
		}
		if a.Type != "" && canonicalSongType(a.Type) != canonicalSongType(field(record, "type", "songType")) {
			continue
		}
		row := extract(record)
		// Compare the selected metric for multi-chart queries, then achievements.
		value := func(r Row) float64 {
			switch a.Sort {
			case "dxScore":
				return r.DXScore
			case "ra":
				return r.Rating
			}
			return r.Achievements
		}
		if !found || value(row) > value(best) || (value(row) == value(best) && row.Achievements > best.Achievements) {
			best, found = row, true
		}
	}
	return best, found
}

type member struct {
	QQ   string
	Name string
}

func (s *Service) members(ctx context.Context, a args) ([]member, error) {
	u, err := url.Parse(s.cfg.NapCatURL)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("NapCat 地址无效")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/get_group_member_list"
	group, err := strconv.ParseInt(a.Group, 10, 64)
	if err != nil {
		return nil, errors.New("群号超出范围")
	}
	b, _ := json.Marshal(map[string]any{"group_id": group, "no_cache": a.NoCache})
	if a.Timeout != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*a.Timeout)*time.Millisecond)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(b)))
	if err != nil {
		return nil, errors.New("NapCat 请求无效")
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.NapCatToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.NapCatToken)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 NapCat")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("NapCat 返回错误状态")
	}
	var envelope struct {
		Retcode int
		Status  string
		Data    []struct {
			QQ       json.RawMessage `json:"user_id"`
			Card     string
			Nickname string
		}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&envelope) != nil || envelope.Retcode != 0 || envelope.Status != "ok" {
		return nil, errors.New("NapCat 群成员响应无效")
	}
	seen := map[string]bool{}
	out := []member{}
	for _, v := range envelope.Data {
		q := strings.Trim(string(v.QQ), "\"")
		if !id.MatchString(q) || seen[q] {
			continue
		}
		seen[q] = true
		name := v.Card
		if name == "" {
			name = v.Nickname
		}
		if name == "" {
			name = q
		}
		out = append(out, member{q, name})
		if len(out) >= 10000 || (a.Max > 0 && len(out) >= a.Max) {
			break
		}
	}
	return out, nil
}
func (s *Service) refresh(scope, path, ns string, a args, j *Job) {
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Minute)
	defer cancel()
	fail := func(err error) { s.mu.Lock(); defer s.mu.Unlock(); j.Status = "failed"; j.Error = err.Error() }
	members, err := s.members(ctx, a)
	if err != nil {
		fail(err)
		return
	}
	s.mu.Lock()
	j.MemberCount = len(members)
	s.mu.Unlock()
	rows := []Row{}
	successful := 0
	delay := 250
	if a.Delay != nil {
		delay = *a.Delay
	}
	for _, m := range members {
		if ctx.Err() != nil {
			fail(errors.New("刷新已中断"))
			return
		}
		f := s.cfg.B50
		params := map[string]any{"qq": m.QQ}
		if a.Timeout != nil {
			params["timeoutMs"] = *a.Timeout
		}
		if ns == "song_score" {
			f = s.cfg.Records
		}

		if f == nil {
			fail(errors.New("未配置成绩服务"))
			return
		}
		b, _ := json.Marshal(params)
		v, e := f(ctx, b)
		if e == nil {
			successful++
			rr := extract(v)
			rr.QQ = m.QQ
			rr.Name = m.Name
			if (ns == "b50" && rr.Rating > 0) || ns == "song_score" {
				rows = append(rows, rr)
			}
		}
		s.mu.Lock()
		j.Processed++
		s.mu.Unlock()
		if delay > 0 {
			timer := time.NewTimer(time.Duration(delay) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
	}
	if len(members) > 0 && successful == 0 {
		fail(errors.New("未取得任何成员成绩，保留原缓存"))
		return
	}

	if ctx.Err() != nil {
		fail(errors.New("刷新已中断"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snaps, err := read(path)
	if err == nil {
		if len(snaps) >= 100 {
			for k, v := range snaps {
				if time.Since(v.FetchedAt) >= ttl {
					delete(snaps, k)
				}
			}
		}
		if len(snaps) >= 100 {
			var oldest string
			var at time.Time
			for k, v := range snaps {
				if at.IsZero() || v.FetchedAt.Before(at) {
					oldest = k
					at = v.FetchedAt
				}
			}
			delete(snaps, oldest)
		}
		snaps[scope] = snapshot{time.Now().UTC(), len(members), rows}
		err = write(path, snaps)
	}
	if err != nil {
		j.Status = "failed"
		j.Error = "无法保存排行缓存"
		return
	}
	j.Status = "completed"
}
func extract(v any) Row {
	b, _ := json.Marshal(v)
	var d map[string]any
	_ = json.Unmarshal(b, &d)
	numeric := func(x any) (float64, bool) {
		switch n := x.(type) {
		case float64:
			return n, !math.IsNaN(n) && !math.IsInf(n, 0)
		case string:
			f, e := strconv.ParseFloat(n, 64)
			return f, e == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
		}
		return 0, false
	}
	var search func(any, ...string) (float64, bool)
	search = func(v any, keys ...string) (float64, bool) {
		switch m := v.(type) {
		case map[string]any:
			for _, k := range keys {
				if x, ok := numeric(m[k]); ok {
					return x, true
				}
			}
			for _, k := range []string{"data", "player", "record", "score", "result", "best"} {
				if x, ok := search(m[k], keys...); ok {
					return x, true
				}
			}
		case []any:
			for _, e := range m {
				if x, ok := search(e, keys...); ok {
					return x, true
				}
			}
		}
		return 0, false
	}
	rating, _ := search(d, "rating", "ra")
	ach, _ := search(d, "achievements", "achievement")
	dx, _ := search(d, "dxScore", "dx_score")
	fit, has := search(d, "fitIndex", "fit_index")
	row := Row{Rating: rating, Achievements: ach, DXScore: dx, Data: v}
	if has {
		row.Fit = &fit
	}
	return row
}
func report(snap snapshot, a args, ns, op, target string) any {
	entries := []Row{}
	for _, r := range snap.Rows {
		if ns == "song_score" {
			best, ok := bestSong(r.Data, a)
			if !ok {
				continue
			}
			best.QQ, best.Name = r.QQ, r.Name
			r = best
		}
		within := func(v float64, min, max *float64) bool { return (min == nil || v >= *min) && (max == nil || v <= *max) }
		if !within(r.Rating, a.RatingMin, a.RatingMax) || !within(r.Achievements, a.AchMin, a.AchMax) {
			continue
		}
		if a.FitMin != nil || a.FitMax != nil {
			if r.Fit == nil || !within(*r.Fit, a.FitMin, a.FitMax) {
				continue
			}
		}
		entries = append(entries, r)
	}
	metric := func(r Row) float64 {
		switch a.Sort {
		case "fitIndex", "fit_index":
			if r.Fit != nil {
				return *r.Fit
			}
			return 0
		case "ra":
			return r.Rating
		case "dxScore", "dx_score":
			return r.DXScore
		}
		if ns == "song_score" {
			return r.Achievements
		}
		return r.Rating
	}
	sort.SliceStable(entries, func(i, j int) bool {
		p, q := metric(entries[i]), metric(entries[j])
		if p == q {
			return entries[i].QQ < entries[j].QQ
		}
		if a.Order == "asc" {
			return p < q
		}
		return p > q
	})
	for i := range entries {
		entries[i].Rank = i + 1
		if a.Mode != "detail" {
			entries[i].Data = nil
		}
	}
	n := len(entries)
	first, last := 0, n
	if a.Start > 0 {
		first = min(n, a.Start-1)
	}
	if a.End > 0 {
		last = min(n, a.End)
	}
	if a.Limit > 0 {
		last = min(last, first+min(n, a.Limit))
	}
	if last < first {
		last = first
	}
	out := map[string]any{"groupId": a.Group, "feature": ns, "matchedCount": n, "fetchedAt": snap.FetchedAt}
	if op == "member" || op == "rank" {
		out["target"] = nil
		for i := range entries {
			if (op == "member" && entries[i].QQ == target) || (op == "rank" && entries[i].Rank == a.Rank) {
				out["target"] = entries[i]
				size := a.Context
				if size == 0 {
					size = 3
				}
				out["rows"] = entries[max(0, i-size):min(n, i+size+1)]
				return out
			}
		}
		out["rows"] = []Row{}
		return out
	}
	out["rows"] = entries[first:last]
	out["text"] = fmt.Sprintf("群 %s %s 排行：共 %d 条，展示 %d 条。", a.Group, ns, n, last-first)
	return out
}
