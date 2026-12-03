package scores

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type token struct {
	Access   string    `json:"accessToken"`
	Refresh  string    `json:"refreshToken,omitempty"`
	Expires  time.Time `json:"expiresAt"`
	Revision uint64    `json:"revision"`
}
type oauthContext struct{ Subject, Adapter, Conversation, Bot string }
type grant struct {
	C        oauthContext
	Verifier string
	Expires  time.Time
}
type pendingGrant struct {
	C       oauthContext
	Token   token
	Expires time.Time
	State   string
}

func contextArgs(a Args) oauthContext {
	return oauthContext{first(str(a["qq"]), str(a["subject"])), first(str(a["adapterId"]), str(a["adapter"])), first(str(a["groupId"]), str(a["conversation"])), first(str(a["botQq"]), str(a["bot"]))}
}
func (c oauthContext) full() bool {
	return c.Subject != "" && c.Adapter != "" && c.Conversation != "" && c.Bot != ""
}
func oauthID(s string) bool {
	return s != "" && len(s) <= 2048 && strings.IndexFunc(s, unicode.IsControl) < 0
}
func randomForm() (string, error) {
	var x [32]byte
	if _, e := rand.Read(x[:]); e != nil {
		return "", errors.New("无法生成 OAuth 随机值")
	}
	return base64.RawURLEncoding.EncodeToString(x[:]), nil
}
func decodeToken(v any) (token, error) {
	p := asMap(v)
	if p["success"] == false {
		return token{}, errors.New("OAuth 服务拒绝请求")
	}
	if d := asMap(p["data"]); d != nil {
		p = d
	}
	a := str(one(p, "access_token", "accessToken"))
	r := str(one(p, "refresh_token", "refreshToken"))
	if !oauthID(a) || strings.ContainsAny(a, " \t") {
		return token{}, errors.New("OAuth 响应缺少有效 access token")
	}
	sec := num(one(p, "expires_in", "expiresIn"))
	var exp time.Time
	if sec > 0 && sec <= 31536000 {
		exp = time.Now().UTC().Add(time.Duration(sec) * time.Second)
	}
	return token{Access: a, Refresh: r, Expires: exp}, nil
}
func expiry(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}
func (s *Service) authURL(_ context.Context, a Args) (any, error) {
	c := contextArgs(a)
	if !oauthID(c.Subject) {
		return nil, errors.New("缺少有效 OAuth subject")
	}
	if !allowsProtectedURL(s.c.LXNSAuthorizeURL) || !allowsProtectedURL(s.c.LXNSTokenURL) {
		return nil, errors.New("落雪 OAuth 仅允许 HTTPS 或本地测试地址")
	}
	if s.c.LXNSClientID == "" {
		return nil, errors.New("请配置 LXNS_OAUTH_CLIENT_ID")
	}
	u, e := parseURL(s.c.LXNSAuthorizeURL)
	if e != nil {
		return nil, e
	}
	v, e := randomForm()
	if e != nil {
		return nil, e
	}
	state := str(a["state"])
	if state == "" {
		state, e = randomForm()
		if e != nil {
			return nil, e
		}
	}
	if !oauthID(state) {
		return nil, errors.New("OAuth state 格式不正确")
	}
	expires := time.Now().UTC().Add(time.Duration(bounded(a, "ttlSeconds", 600, 1, 3600)) * time.Second)
	q := u.Query()
	q.Set("client_id", s.c.LXNSClientID)
	q.Set("response_type", "code")
	q.Set("state", state)
	q.Set("scope", first(str(a["scopes"]), s.c.LXNSScopes))
	h := sha256.Sum256([]byte(v))
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(h[:]))
	q.Set("code_challenge_method", "S256")
	if s.c.LXNSRedirectURI != "" {
		q.Set("redirect_uri", s.c.LXNSRedirectURI)
	}
	u.RawQuery = q.Encode()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, g := range s.grants {
		if time.Now().After(g.Expires) {
			delete(s.grants, k)
		}
	}
	if _, ok := s.grants[state]; ok || len(s.grants) >= 2048 {
		return nil, errors.New("OAuth state 已占用或仍待确认的授权过多")
	}
	s.grants[state] = grant{c, v, expires}
	return Args{"ok": true, "authorizationUrl": u.String(), "expiresAt": expiry(expires)}, nil
}
func parseCode(raw, state string) (string, string, error) {
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, e := url.Parse(raw)
		if e != nil {
			return "", "", errors.New("无效 OAuth 回调")
		}
		raw = u.RawQuery
	}
	if strings.HasPrefix(raw, "code=") || strings.HasPrefix(raw, "state=") {
		q, e := url.ParseQuery(raw)
		if e != nil {
			return "", "", errors.New("无效 OAuth 回调")
		}
		raw = q.Get("code")
		in := q.Get("state")
		if in != "" && state != "" && in != state {
			return "", "", errors.New("OAuth state 不匹配")
		}
		state = first(in, state)
	}
	if !oauthID(raw) {
		return "", "", errors.New("OAuth 回调缺少有效 code")
	}
	return raw, state, nil
}
func (s *Service) exchange(ctx context.Context, a Args) (token, string, error) {
	c := contextArgs(a)
	if !oauthID(c.Subject) {
		return token{}, "", errors.New("缺少有效 OAuth subject")
	}
	if !allowsProtectedURL(s.c.LXNSTokenURL) {
		return token{}, "", errors.New("落雪 OAuth 仅允许 HTTPS 或本地测试地址")
	}
	code, state, e := parseCode(str(a["code"]), str(a["state"]))
	if e != nil {
		return token{}, "", e
	}
	s.mu.Lock()
	if state == "" {
		for k, g := range s.grants {
			if g.C == c && time.Now().Before(g.Expires) {
				if state != "" {
					s.mu.Unlock()
					return token{}, "", errors.New("存在多个授权，请提交带 state 的回调")
				}
				state = k
			}
		}
	}
	g, ok := s.grants[state]
	if !ok || g.C != c || time.Now().After(g.Expires) {
		s.mu.Unlock()
		return token{}, "", errors.New("没有匹配或有效的 OAuth state")
	}
	delete(s.grants, state)
	s.mu.Unlock()
	q := url.Values{"grant_type": {"authorization_code"}, "client_id": {s.c.LXNSClientID}, "code": {code}, "code_verifier": {g.Verifier}}
	if s.c.LXNSClientSecret != "" {
		q.Set("client_secret", s.c.LXNSClientSecret)
	}
	if s.c.LXNSRedirectURI != "" {
		q.Set("redirect_uri", s.c.LXNSRedirectURI)
	}
	v, _, _, e := s.request(ctx, "POST", s.c.LXNSTokenURL, nil, q, nil, 10000)
	if e != nil {
		return token{}, "", e
	}
	t, e := decodeToken(v)
	if e != nil {
		return token{}, "", e
	}
	if t.Refresh == "" {
		return token{}, "", errors.New("OAuth 响应缺少 refresh token")
	}
	return t, state, nil
}
func (s *Service) bind(subject string, t token) (token, error) {
	// Caller holds the state lock. Never expose or persist grants on a failed write.
	prev, ok := s.bindings[subject]
	t.Revision = prev.Revision + 1
	s.bindings[subject] = t
	if e := s.save("go-lxns-bindings.json", s.bindings); e != nil {
		if ok {
			s.bindings[subject] = prev
		} else {
			delete(s.bindings, subject)
		}
		return token{}, e
	}
	return t, nil
}
func boundResult(t token) Args {
	return Args{"ok": true, "bound": true, "hasRefreshToken": t.Refresh != "", "expiresAt": expiry(t.Expires), "revision": t.Revision}
}
func (s *Service) bindCode(ctx context.Context, a Args) (any, error) {
	t, _, e := s.exchange(ctx, a)
	if e != nil {
		return nil, e
	}
	c := contextArgs(a)
	s.mu.Lock()
	defer s.mu.Unlock()
	t, e = s.bind(c.Subject, t)
	if e != nil {
		return nil, e
	}
	delete(s.pending, c.Subject)
	return boundResult(t), nil
}
func (s *Service) preparePoke(ctx context.Context, a Args) (any, error) {
	c := contextArgs(a)
	if !c.full() {
		return nil, errors.New("拍一拍确认需要用户、适配器、会话和机器人标识")
	}
	t, state, e := s.exchange(ctx, a)
	if e != nil {
		return nil, e
	}
	expires := time.Now().UTC().Add(time.Duration(bounded(a, "ttlSeconds", 300, 1, 1800)) * time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, p := range s.pending {
		if time.Now().After(p.Expires) {
			delete(s.pending, k)
		}
	}
	s.pending[c.Subject] = pendingGrant{c, t, expires, state}
	return Args{"ok": true, "pending": true, "confirmationExpiresAt": expiry(expires)}, nil
}
func (s *Service) confirmPoke(_ context.Context, a Args) (any, error) {
	c := contextArgs(a)
	if !c.full() {
		return nil, errors.New("拍一拍确认需要用户、适配器、会话和机器人标识")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[c.Subject]
	status := "not_found"
	if ok {
		if time.Now().After(p.Expires) {
			status = "expired"
			delete(s.pending, c.Subject)
		} else if p.C != c || (str(a["state"]) != "" && str(a["state"]) != p.State) {
			status = "context_mismatch"
		} else {
			t, e := s.bind(c.Subject, p.Token)
			if e != nil {
				return nil, e
			}
			delete(s.pending, c.Subject)
			r := boundResult(t)
			r["confirmed"] = true
			r["status"] = "confirmed"
			return r, nil
		}
	}
	return Args{"ok": false, "confirmed": false, "status": status}, nil
}
func (s *Service) authStatus(_ context.Context, a Args) (any, error) {
	c := contextArgs(a)
	if !oauthID(c.Subject) {
		return nil, errors.New("缺少有效 OAuth subject")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.bindings[c.Subject]
	p, pok := s.pending[c.Subject]
	if pok && time.Now().After(p.Expires) {
		pok = false
		delete(s.pending, c.Subject)
	}
	var pendingExpiry any
	if pok {
		pendingExpiry = expiry(p.Expires)
	}
	return Args{"ok": true, "bound": ok, "pending": pok, "expiresAt": expiry(t.Expires), "confirmationExpiresAt": pendingExpiry, "revision": t.Revision}, nil
}
func (s *Service) unbind(_ context.Context, a Args) (any, error) {
	c := contextArgs(a)
	if !oauthID(c.Subject) {
		return nil, errors.New("缺少有效 OAuth subject")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.bindings[c.Subject]
	_, pending := s.pending[c.Subject]
	if ok {
		delete(s.bindings, c.Subject)
		if e := s.save("go-lxns-bindings.json", s.bindings); e != nil {
			s.bindings[c.Subject] = t
			return nil, e
		}
	}
	delete(s.pending, c.Subject)
	for k, g := range s.grants {
		if g.C.Subject == c.Subject {
			delete(s.grants, k)
		}
	}
	return Args{"ok": true, "changed": ok || pending, "bound": false, "pending": false}, nil
}
