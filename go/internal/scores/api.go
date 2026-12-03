package scores

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type operation struct {
	game, method, path, auth         string
	mutating, destructive, raw, http bool
}

var operations = map[string]operation{
	"maimai_login":                           {"maimaidxprober", "POST", "/login", "login_credentials", false, false, false, true},
	"maimai_player_agreement_get":            {"maimaidxprober", "GET", "/player/agreement", "login", false, false, false, true},
	"maimai_player_agreement_post":           {"maimaidxprober", "POST", "/player/agreement", "login", true, false, false, true},
	"maimai_player_profile_get":              {"maimaidxprober", "GET", "/player/profile", "login", false, false, false, true},
	"maimai_player_profile_post":             {"maimaidxprober", "POST", "/player/profile", "login", true, false, false, true},
	"maimai_player_import_token_put":         {"maimaidxprober", "PUT", "/player/import_token", "login", true, false, false, true},
	"maimai_music_data_get":                  {"maimaidxprober", "GET", "/music_data", "none", false, false, false, true},
	"maimai_player_records_get":              {"maimaidxprober", "GET", "/player/records", "login_or_import_token", false, false, false, true},
	"maimai_player_test_data_get":            {"maimaidxprober", "GET", "/player/test_data", "none", false, false, false, true},
	"maimai_dev_player_records_get":          {"maimaidxprober", "GET", "/player/records", "oauth", false, false, false, true},
	"maimai_dev_player_record_post":          {"maimaidxprober", "POST", "/player/record", "oauth", false, false, false, true},
	"maimai_query_player_post":               {"maimaidxprober", "POST", "/query/player", "none", false, false, false, true},
	"maimai_query_plate_post":                {"maimaidxprober", "POST", "/player/plate", "oauth", false, false, false, true},
	"maimai_cover_url":                       {"maimaidxprober", "GET", "*/covers", "none", false, false, false, false},
	"maimai_rating_ranking_get":              {"maimaidxprober", "GET", "/rating_ranking", "none", false, false, false, true},
	"maimai_player_update_records_post":      {"maimaidxprober", "POST", "/player/update_records", "login_or_import_token", true, false, false, true},
	"maimai_player_update_records_html_post": {"maimaidxprober", "POST", "/player/update_records_html", "login", true, false, true, true},
	"maimai_player_update_record_post":       {"maimaidxprober", "POST", "/player/update_record", "login_or_import_token", true, false, false, true},
	"maimai_player_delete_records_delete":    {"maimaidxprober", "DELETE", "/player/delete_records", "login_or_import_token", true, true, false, true},
	"maimai_chart_stats_get":                 {"maimaidxprober", "GET", "/chart_stats", "none", false, false, false, true},
	"chunithm_music_data_get":                {"chunithmprober", "GET", "/music_data", "none", false, false, false, true},
	"chunithm_latest_version_get":            {"chunithmprober", "GET", "/latest_version", "none", false, false, false, true},
	"chunithm_player_records_get":            {"chunithmprober", "GET", "/player/records", "login_or_import_token", false, false, false, true},
	"chunithm_player_test_data_get":          {"chunithmprober", "GET", "/player/test_data", "none", false, false, false, true},
	"chunithm_dev_player_records_get":        {"chunithmprober", "GET", "/player/records", "oauth", false, false, false, true},
	"chunithm_update_records_html_post":      {"chunithmprober", "POST", "/player/update_records_html", "login_or_import_token", true, false, true, true},
	"chunithm_delete_records_delete":         {"chunithmprober", "DELETE", "/player/delete_records", "login_or_import_token", true, true, false, true},
	"chunithm_query_player_post":             {"chunithmprober", "POST", "/query/player", "none", false, false, false, true},
	"public_count_view_get":                  {"maimaidxprober", "GET", "/count_view", "none", false, false, false, true},
	"public_alive_check_get":                 {"maimaidxprober", "GET", "/alive_check", "none", false, false, false, true},
	"public_message_get":                     {"maimaidxprober", "GET", "/message", "none", false, false, false, true},
	"public_message_post":                    {"maimaidxprober", "POST", "/message", "login", true, false, false, true},
	"public_advertisements_get":              {"maimaidxprober", "GET", "/advertisements", "none", false, false, false, true},
}

func opMeta(name string, x operation) Args {
	var key any = false
	var u any
	if x.http {
		u = "https://www.diving-fish.com/api/" + x.game + x.path
	}
	if x.auth == "oauth" {
		key = "OAuth"
	} else if x.auth == "developer_token" {
		key = "Developer-Token"
	} else if x.auth == "login_or_import_token" {
		key = "Import-Token 或登录 jwt_token"
	}
	return Args{"operation": name, "game": x.game, "method": x.method, "path": x.path, "url": u, "auth": x.auth, "keyRequired": key, "mutating": x.mutating, "destructive": x.destructive, "requiresConfirmation": x.mutating, "description": "", "queryHint": nil, "bodyHint": nil}
}
func (s *Service) listAPI(_ context.Context, a Args) (any, error) {
	apis := Args{}
	for name, p := range operations {
		if g := str(a["game"]); g != "" && p.game != g {
			continue
		}
		if auth := str(a["auth"]); auth != "" && p.auth != auth && !(auth == "developer_token" && p.auth == "oauth") {
			continue
		}
		if p.mutating && !yes(a, "includeMutating") {
			continue
		}
		apis[name] = opMeta(name, p)
	}
	return Args{"apis": apis}, nil
}
func (s *Service) callAPI(ctx context.Context, a Args) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout(a))*time.Millisecond)
	defer cancel()
	var bearer string
	name := str(a["operation"])
	p, ok := operations[name]
	if !ok {
		return nil, errors.New("未知的水鱼 operation")
	}
	if p.mutating && str(a["confirm"]) != name {
		return nil, errors.New("该操作会修改数据，confirm 必须精确匹配 operation")
	}
	if p.auth == "login_credentials" {
		return nil, errors.New("MCP 不接受明文登录凭据；请在水鱼网页完成登录")
	}
	q := clone(asMap(a["query"]))
	d, _ := s.fishURL(p.game, p.path)
	body := a["body"]
	hs := map[string]string{}
	for k, v := range asMap(a["headers"]) {
		switch strings.ToLower(k) {
		case "accept", "accept-language", "if-modified-since":
			hs[k] = str(v)
		default:
			return nil, errors.New("不支持该额外请求头")
		}
	}
	if v := str(a["ifNoneMatch"]); v != "" {
		hs["If-None-Match"] = v
	}
	if rb := str(a["rawBody"]); rb != "" {
		if !p.raw || body != nil {
			return nil, errors.New("此操作不允许 rawBody，或不能同时提交两种请求体")
		}
		body = rb
	}
	if !p.http {
		id := first(str(q["musicId"]), str(q["songId"]), str(q["id"]), str(asMap(body)["musicId"]))
		if id == "" {
			return nil, errors.New("请提供曲目 ID")
		}
		for _, c := range id {
			if c < '0' || c > '9' {
				return nil, errors.New("无效曲目 ID")
			}
		}
		if n, e := strconv.Atoi(id); e == nil && n > 10000 && n <= 11000 {
			id = strconv.Itoa(n - 10000)
		}
		if len(id) < 5 {
			id = strings.Repeat("0", 5-len(id)) + id
		}
		u := "https://www.diving-fish.com/covers/" + id + ".png"
		return Args{"operation": name, "endpoint": opMeta(name, p), "status": 200, "url": u, "data": Args{"url": u}, "headers": nil, "text": nil, "jwtToken": nil}, nil
	}
	switch p.auth {
	case "oauth":
		source := asMap(body)
		selectors := []string{}
		for _, payload := range []Args{q, source} {
			for _, key := range []string{"qq", "username"} {
				if val, present := payload[key]; present {
					id := str(val)
					if id == "" || (key == "qq" && !validQQ(id)) {
						return nil, errors.New("无效的 OAuth 查询标识")
					}
					selectors = append(selectors, id)
				}
			}
		}
		if len(selectors) != 1 {
			return nil, errors.New("必须且只能在 query 或 body 中指定一次已授权水鱼账号的 qq 或 username")
		}
		id := selectors[0]
		scope := "prober.records.read"
		if p.game == "chunithmprober" {
			scope = "chunithm.records.read"
		}
		delete(q, "qq")
		delete(q, "username")
		if p.method == "POST" {
			clean := clone(source)
			delete(clean, "qq")
			delete(clean, "username")
			body = clean
		} else {
			body = nil
		}

		t, e := s.fishToken(ctx, id, scope, timeout(a))
		if e != nil {
			return nil, e
		}
		bearer = t
		hs["Authorization"] = "Bearer " + t
	case "login", "login_or_import_token":
		if !allowsProtectedURL(s.c.DivingFishURL) {
			return nil, errors.New("认证端点仅允许 HTTPS 或本地测试地址")
		}
		jwt, imp := str(a["jwtToken"]), str(a["importToken"])
		if jwt == "" && (p.auth == "login" || imp == "") {
			return nil, errors.New("此操作缺少明确提供的凭据")
		}
		if jwt != "" {
			if strings.ContainsAny(jwt, ";\r\n") {
				return nil, errors.New("凭据格式无效")
			}
			hs["Cookie"] = "jwt_token=" + jwt
		} else {
			hs["Import-Token"] = imp
		}
	case "developer_token":
		return nil, errors.New("Developer-Token 已停用")
	}
	if p.method == "GET" && body != nil {
		return nil, errors.New("GET operation 不接受 body")
	}
	v, headers, status, e := s.request(ctx, p.method, d, values(q), body, hs, timeout(a))
	s.invalidateFishToken(bearer, e)
	if e != nil {
		return nil, e
	}
	secrets := []string{bearer, str(a["jwtToken"]), str(a["importToken"]), str(a["developerToken"]), s.c.DivingFishClientSecret}
	var h any
	if yes(a, "includeHeaders") {
		safe := Args{}
		for _, k := range []string{"Content-Type", "ETag", "Last-Modified", "Cache-Control", "Date"} {
			if x := headers.Get(k); x != "" {
				safe[strings.ToLower(k)] = redact(x, secrets...)
			}
		}
		h = safe
	}
	if u, e := url.Parse(d); e == nil {
		d = u.Scheme + "://" + u.Host + u.Path
	}
	return Args{"operation": name, "endpoint": opMeta(name, p), "status": status, "url": d, "headers": h, "data": redact(v, secrets...), "text": nil, "jwtToken": nil}, nil
}
func redact(v any, secrets ...string) any {
	switch x := v.(type) {
	case string:
		for _, secret := range secrets {
			if secret != "" {
				x = strings.ReplaceAll(x, secret, "[REDACTED]")
			}
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, r := range x {
			out[i] = redact(r, secrets...)
		}
		return out
	case map[string]any:
		out := Args{}
		for k, r := range x {
			n := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(k))
			if strings.Contains(n, "token") || strings.Contains(n, "password") || strings.Contains(n, "secret") || strings.Contains(n, "cookie") {
				continue
			}
			out[redact(k, secrets...).(string)] = redact(r, secrets...)
		}
		return out
	}
	return v
}
func (s *Service) retiredToken(_ context.Context, _ Args) (any, error) {
	return Args{"ok": false, "bound": false, "configured": s.c.DivingFishClientID != "" && s.c.DivingFishClientSecret != "", "auth": "oauth", "message": "Developer-Token 已停用，请使用水鱼 OAuth"}, nil
}
