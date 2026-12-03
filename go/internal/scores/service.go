package scores

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	StateDir, DataDir                                                                                       string
	DivingFishURL, DivingFishAuthURL, DivingFishClientID, DivingFishClientSecret                            string
	LXNSAuthorizeURL, LXNSTokenURL, LXNSAPIURL, LXNSClientID, LXNSClientSecret, LXNSRedirectURI, LXNSScopes string
	NapCatURL, NapCatToken                                                                                  string
	Client                                                                                                  *http.Client
}
type Args = map[string]any
type Service struct {
	c            Config
	mu           sync.Mutex
	identity     identityCache
	job          Args
	grants       map[string]grant
	pending      map[string]pendingGrant
	bindings     map[string]token
	fishTokens   map[string]token
	catalog      []Args
	catalogStats Args
	aliases      map[string][]string
}

func first(ss ...string) string {
	for _, v := range ss {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
func New(c Config) *Service {
	c.DivingFishURL = first(c.DivingFishURL, os.Getenv("DIVING_FISH_API_BASE_URL"), "https://www.diving-fish.com/api/")
	c.DivingFishAuthURL = first(c.DivingFishAuthURL, os.Getenv("DIVING_FISH_OAUTH_TOKEN_URL"), "https://auth.diving-fish.com/oauth/token")
	c.DivingFishClientID = first(c.DivingFishClientID, os.Getenv("DIVING_FISH_CLIENT_ID"), os.Getenv("DIVING_FISH_OAUTH_CLIENT_ID"))
	c.DivingFishClientSecret = first(c.DivingFishClientSecret, os.Getenv("DIVING_FISH_CLIENT_SECRET"), os.Getenv("DIVING_FISH_OAUTH_CLIENT_SECRET"))
	c.LXNSAuthorizeURL = first(c.LXNSAuthorizeURL, os.Getenv("LXNS_OAUTH_AUTHORIZE_URL"), os.Getenv("LXNS_AUTHORIZE_URL"), "https://maimai.lxns.net/oauth/authorize")
	c.LXNSTokenURL = first(c.LXNSTokenURL, os.Getenv("LXNS_OAUTH_TOKEN_URL"), "https://maimai.lxns.net/api/v0/oauth/token")
	c.LXNSAPIURL = first(c.LXNSAPIURL, "https://maimai.lxns.net/api/v0/")
	c.LXNSClientID = first(c.LXNSClientID, os.Getenv("LXNS_OAUTH_CLIENT_ID"), os.Getenv("LXNS_CLIENT_ID"))
	c.LXNSClientSecret = first(c.LXNSClientSecret, os.Getenv("LXNS_OAUTH_CLIENT_SECRET"), os.Getenv("LXNS_CLIENT_SECRET"))
	c.LXNSRedirectURI = first(c.LXNSRedirectURI, os.Getenv("LXNS_OAUTH_REDIRECT_URI"), os.Getenv("LXNS_REDIRECT_URI"))
	c.LXNSScopes = first(c.LXNSScopes, os.Getenv("LXNS_OAUTH_SCOPES"), os.Getenv("LXNS_SCOPES"), "read_user_profile read_player")
	c.NapCatURL = first(c.NapCatURL, os.Getenv("NAPCAT_BASE_URL"), "http://napcat:3000/")
	c.NapCatToken = first(c.NapCatToken, os.Getenv("NAPCAT_ACCESS_TOKEN"), os.Getenv("NAPCAT_TOKEN"))
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	s := &Service{c: c, grants: map[string]grant{}, pending: map[string]pendingGrant{}, bindings: map[string]token{}, fishTokens: map[string]token{}}
	_ = s.read("go-qq-identity.json", &s.identity)
	_ = s.read("go-lxns-bindings.json", &s.bindings)
	if s.bindings == nil {
		s.bindings = map[string]token{}
	}
	_ = loadFile(filepath.Join(c.DataDir, "divingfish_song_list.json"), &s.catalog)
	_ = loadFile(filepath.Join(c.DataDir, "divingfish_chart_stats.json"), &s.catalogStats)
	s.aliases = map[string][]string{}
	aliases := Args{}
	_ = loadFile(filepath.Join(c.DataDir, "music_alias.json"), &aliases)
	for _, v := range asList(aliases["content"]) {
		m := asMap(v)
		id := str(m["SongID"])
		for _, word := range asList(m["Alias"]) {
			if w := str(word); id != "" && w != "" {
				s.aliases[id] = append(s.aliases[id], w)
			}
		}
	}
	return s
}

func (s *Service) Handlers() map[string]func(context.Context, json.RawMessage) (any, error) {
	h := map[string]func(context.Context, json.RawMessage) (any, error){}
	for k, f := range map[string]func(context.Context, Args) (any, error){
		"query_b50": s.queryB50, "query_b50_batch": s.queryBatch, "query_computed_b50": s.queryComputed,
		"query_maimai_song_score": s.querySong, "query_maimai_player_records": s.queryRecords, "query_maimai_score_by_song": s.querySongByName,
		"list_diving_fish_apis": s.listAPI, "diving_fish_api": s.callAPI,
		"bind_developer_token": s.retiredToken, "developer_token_status": s.retiredToken, "clear_developer_token": s.retiredToken,
		"refresh_qq_identity_cache": s.refreshIdentity, "qq_identity_cache_status": s.cacheStatus, "qq_identity_job_status": s.jobStatus, "resolve_qq_identity": s.resolveIdentity, "get_qq_identity": s.getIdentity,
		"maimai_lxns_oauth_url": s.authURL, "maimai_lxns_bind_code": s.bindCode, "maimai_lxns_prepare_poke": s.preparePoke, "maimai_lxns_confirm_poke": s.confirmPoke, "maimai_lxns_status": s.authStatus, "maimai_lxns_unbind": s.unbind,
	} {
		fn := f
		h[k] = func(ctx context.Context, raw json.RawMessage) (any, error) {
			a := Args{}
			if len(raw) > 0 {
				d := json.NewDecoder(bytes.NewReader(raw))
				d.UseNumber()
				if d.Decode(&a) != nil || a == nil {
					return nil, errors.New("参数必须是 JSON 对象")
				}
			}
			return fn(ctx, a)
		}
	}
	return h
}

func asMap(v any) Args   { m, _ := v.(map[string]any); return m }
func asList(v any) []any { l, _ := v.([]any); return l }
func str(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	}
	return ""
}
func num(v any) float64         { n, _ := strconv.ParseFloat(str(v), 64); return n }
func yes(a Args, k string) bool { v, _ := a[k].(bool); return v }
func bounded(a Args, k string, def, lo, hi int) int {
	r, ok := a[k]
	if !ok {
		return def
	}
	n := int(num(r))
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}
func now() string { return time.Now().UTC().Format(time.RFC3339) }
func parseURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("服务地址无效")
	}
	return u, nil
}
func allowsProtectedURL(raw string) bool {
	u, e := parseURL(raw)
	if e != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
func endpoint(base, path string) (string, error) {
	u, err := parseURL(base)
	if err != nil {
		return "", err
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + strings.TrimLeft(path, "/")
	return u.String(), nil
}
func values(a Args) url.Values {
	out := url.Values{}
	for k, v := range a {
		switch x := v.(type) {
		case []any:
			for _, i := range x {
				out.Add(k, str(i))
			}
		case bool:
			out.Set(k, strconv.FormatBool(x))
		default:
			out.Set(k, str(x))
		}
	}
	return out
}

type HTTPError struct {
	Status int
	Code   string
}

func (e *HTTPError) Error() string {
	if e.Code == "consent_required" {
		return "水鱼账号尚未授权给本应用（consent_required）"
	}
	return fmt.Sprintf("服务返回 HTTP %d", e.Status)
}
func (s *Service) request(ctx context.Context, method, target string, query url.Values, body any, headers map[string]string, ms int) (any, http.Header, int, error) {
	u, err := parseURL(target)
	if err != nil {
		return nil, nil, 0, err
	}
	q := u.Query()
	for k, vs := range query {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	u.RawQuery = q.Encode()
	if ms <= 0 {
		ms = 10000
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
	defer cancel()
	var data []byte
	var ct string
	switch b := body.(type) {
	case nil:
	case url.Values:
		data = []byte(b.Encode())
		ct = "application/x-www-form-urlencoded"
	case string:
		data = []byte(b)
		ct = "text/html"
	default:
		data, err = json.Marshal(b)
		ct = "application/json"
	}
	if err != nil {
		return nil, nil, 0, errors.New("无法编码请求")
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(data))
	if err != nil {
		return nil, nil, 0, errors.New("无法创建请求")
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	// Never follow redirects with credentials even when given a custom transport.
	client := *s.c.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, 0, errors.New("服务连接失败")
	}
	defer resp.Body.Close()
	const capBytes = 32 * 1024 * 1024
	output, err := io.ReadAll(io.LimitReader(resp.Body, capBytes+1))
	if err != nil || len(output) > capBytes {
		return nil, nil, resp.StatusCode, errors.New("服务响应读取失败或过大")
	}
	var decoded any
	if len(bytes.TrimSpace(output)) > 0 {
		d := json.NewDecoder(bytes.NewReader(output))
		d.UseNumber()
		if d.Decode(&decoded) != nil {
			decoded = nil
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == 304 {
			return nil, resp.Header.Clone(), resp.StatusCode, nil
		}
		return nil, nil, resp.StatusCode, &HTTPError{resp.StatusCode, str(asMap(decoded)["error"])}
	}
	if decoded == nil && len(bytes.TrimSpace(output)) > 0 {
		return nil, nil, resp.StatusCode, errors.New("服务返回无法识别的响应")
	}
	return decoded, resp.Header.Clone(), resp.StatusCode, nil
}
func loadFile(path string, d any) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	j := json.NewDecoder(io.LimitReader(f, 64<<20))
	j.UseNumber()
	return j.Decode(d)
}
func (s *Service) read(name string, d any) error {
	if s.c.StateDir == "" {
		return os.ErrNotExist
	}
	return loadFile(filepath.Join(s.c.StateDir, name), d)
}
func (s *Service) save(name string, v any) error {
	if s.c.StateDir == "" {
		return nil
	}
	if os.MkdirAll(s.c.StateDir, 0700) != nil {
		return errors.New("无法准备状态存储")
	}
	f, e := os.CreateTemp(s.c.StateDir, ".scores-*")
	if e != nil {
		return errors.New("无法创建状态文件")
	}
	defer os.Remove(f.Name())
	if e = json.NewEncoder(f).Encode(v); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), filepath.Join(s.c.StateDir, name))
	}
	if e != nil {
		return errors.New("无法保存状态")
	}
	return nil
}
func clone(m Args) Args {
	r := Args{}
	for k, v := range m {
		r[k] = v
	}
	return r
}
