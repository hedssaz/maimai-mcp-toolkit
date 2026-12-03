package scores

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

type identityCache struct {
	Fetched               time.Time
	Users                 map[string]Args
	Friends, Groups, Rows int
}

func (c identityCache) stats() Args {
	return Args{"friendCount": c.Friends, "groupCount": c.Groups, "groupMemberRows": c.Rows, "uniqueUsers": len(c.Users)}
}
func (c identityCache) fresh() bool {
	return !c.Fetched.IsZero() && time.Since(c.Fetched) < 24*time.Hour
}
func (s *Service) statusLocked() Args {
	var age any
	if !s.identity.Fetched.IsZero() {
		age = int(time.Since(s.identity.Fetched).Seconds())
	}
	var job any
	if s.job != nil {
		job = clone(s.job)
	}
	return Args{"cacheExists": s.identity.Users != nil, "fresh": s.identity.fresh(), "ageSeconds": age, "dailyResetHourUtc": 0, "fetchedAt": expiry(s.identity.Fetched), "updatedAt": expiry(s.identity.Fetched), "stats": s.identity.stats(), "job": job}
}
func (s *Service) cacheStatus(_ context.Context, _ Args) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(), nil
}
func (s *Service) jobStatus(_ context.Context, _ Args) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cache := s.statusLocked()
	text := "当前没有 QQ 身份缓存刷新任务。"
	if s.job != nil {
		text = "QQ 身份缓存刷新任务状态: " + str(s.job["status"])
	}
	return Args{"job": cache["job"], "cache": cache, "text": text}, nil
}
func (s *Service) refreshIdentity(_ context.Context, a Args) (any, error) {
	if u := str(a["napcatBaseUrl"]); u != "" && strings.TrimRight(u, "/") != strings.TrimRight(s.c.NapCatURL, "/") {
		return nil, errors.New("仅允许部署者配置的 NapCat 地址")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job["status"] == "running" || (!yes(a, "forceRefresh") && s.identity.fresh()) {
		return Args{"started": false, "cache": s.statusLocked(), "job": s.statusLocked()["job"], "text": "QQ 身份缓存仍有效，或刷新正在进行。"}, nil
	}
	reason := "expired"
	if s.identity.Users == nil {
		reason = "missing"
	}
	if yes(a, "forceRefresh") {
		reason = "force"
	}
	s.job = Args{"status": "running", "startedAt": now(), "finishedAt": nil, "refreshReason": reason, "message": "正在刷新 QQ 身份缓存", "processedGroups": 0}
	go s.refresh(a)
	return Args{"started": true, "cache": s.statusLocked(), "job": clone(s.job), "text": "QQ 身份缓存刷新已启动。"}, nil
}
func (s *Service) nap(ctx context.Context, path string, a Args, ms int) ([]any, error) {
	d, e := endpoint(s.c.NapCatURL, path)
	if e != nil {
		return nil, e
	}
	h := map[string]string{}
	if s.c.NapCatToken != "" {
		h["Authorization"] = "Bearer " + s.c.NapCatToken
	}
	v, _, _, e := s.request(ctx, "POST", d, nil, a, h, ms)
	if e != nil {
		return nil, e
	}
	m := asMap(v)
	if (m["retcode"] != nil && num(m["retcode"]) != 0) || str(m["status"]) == "failed" {
		return nil, errors.New("NapCat 未完成身份查询")
	}
	o := asList(m["data"])
	if o == nil {
		return nil, errors.New("NapCat 身份响应格式不正确")
	}
	return o, nil
}
func identityNew(id string) Args {
	return Args{"qq": id, "qqNickname": nil, "friendNickname": nil, "preferredGroup": nil, "groups": []any{}, "waterfishNickname": nil, "waterfishUsername": nil, "waterfishRating": nil, "isFriend": false}
}
func (s *Service) refresh(a Args) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	finish := func(c identityCache, e error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if e == nil {
			e = s.save("go-qq-identity.json", c)
		}
		s.job["finishedAt"] = now()
		if e != nil {
			s.job["status"] = "failed"
			s.job["message"] = "QQ 身份缓存刷新失败，保留旧缓存"
			s.job["error"] = Args{"message": e.Error()}
			return
		}
		s.identity = c
		s.job["status"] = "completed"
		s.job["message"] = "QQ 身份缓存已刷新"
		s.job["stats"] = c.stats()
	}
	t := bounded(a, "timeoutMs", 10000, 1000, 60000)
	friends, e := s.nap(ctx, "get_friend_list", Args{}, t)
	if e != nil {
		finish(identityCache{}, e)
		return
	}
	gs, e := s.nap(ctx, "get_group_list", Args{}, t)
	if e != nil {
		finish(identityCache{}, e)
		return
	}
	limit := bounded(a, "maxGroups", len(gs), 1, len(gs)+1)
	if limit < len(gs) {
		gs = gs[:limit]
	}
	c := identityCache{Users: map[string]Args{}, Groups: len(gs)}
	user := func(id string) Args {
		p := c.Users[id]
		if p == nil {
			p = identityNew(id)
			c.Users[id] = p
		}
		return p
	}
	for _, f := range friends {
		m := asMap(f)
		id := str(m["user_id"])
		if !validQQ(id) {
			continue
		}
		p := user(id)
		p["friendNickname"] = m["nickname"]
		p["qqNickname"] = m["nickname"]
		p["isFriend"] = true
		c.Friends++
	}
	s.mu.Lock()
	s.job["totalGroups"] = len(gs)
	s.job["friendCount"] = c.Friends
	s.mu.Unlock()
	nc := true
	if x, ok := a["noCache"].(bool); ok {
		nc = x
	}
	delay := time.Duration(bounded(a, "groupDelayMs", 250, 0, 10000)) * time.Millisecond
	for i, x := range gs {
		if i > 0 && delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				finish(c, errors.New("NapCat 刷新超时"))
				return
			}
		}
		g := asMap(x)
		id := str(g["group_id"])
		if !validQQ(id) {
			continue
		}
		v, e := s.nap(ctx, "get_group_member_list", Args{"group_id": g["group_id"], "no_cache": nc}, t)
		if e != nil {
			finish(c, e)
			return
		}
		for _, y := range v {
			m := asMap(y)
			qid := str(m["user_id"])
			if !validQQ(qid) {
				continue
			}
			p := user(qid)
			if p["qqNickname"] == nil {
				p["qqNickname"] = m["nickname"]
			}
			p["groups"] = append(asList(p["groups"]), Args{"groupId": id, "groupName": g["group_name"], "groupNickname": first(str(m["card"]), str(m["nickname"])), "card": m["card"], "nickname": m["nickname"]})
			c.Rows++
		}
		s.mu.Lock()
		s.job["processedGroups"] = i + 1
		s.job["uniqueUsers"] = len(c.Users)
		s.mu.Unlock()
	}
	c.Fetched = time.Now().UTC()
	finish(c, nil)
}
func identityGroup(p Args, g string) Args {
	out := clone(p)
	for _, v := range asList(out["groups"]) {
		x := asMap(v)
		if str(x["groupId"]) == g {
			out["preferredGroup"] = x
			break
		}
	}
	return out
}
func (s *Service) identityFor(id, group string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.identity.Users[id]
	if p == nil {
		return nil
	}
	return identityGroup(p, group)
}
func (s *Service) getIdentity(_ context.Context, a Args) (any, error) {
	id := str(a["qq"])
	if !validQQ(id) {
		return nil, errors.New("QQ 必须是有效数字字符串")
	}
	return Args{"identity": s.identityFor(id, str(a["groupId"]))}, nil
}
func (s *Service) findIdentity(query, group string, limit int) []Args {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := strings.ToLower(query)
	out := []Args{}
	if q == "" {
		return out
	}
	for _, x := range s.identity.Users {
		fields := []string{}
		high := 0
		score := func(k, v string, exact int) {
			n := strings.ToLower(v)
			if n == "" {
				return
			}
			p := 0
			if n == q {
				p = exact
			} else if strings.HasPrefix(n, q) {
				p = exact / 2
			} else if strings.Contains(n, q) {
				p = exact / 3
			}
			if p > 0 {
				fields = append(fields, k)
				if p > high {
					high = p
				}
			}
		}
		if str(x["qq"]) == q {
			score("qq", q, 1000)
		}
		for _, k := range []string{"qqNickname", "friendNickname", "waterfishNickname", "waterfishUsername"} {
			score(k, str(x[k]), 100)
		}
		for _, gx := range asList(x["groups"]) {
			g := asMap(gx)
			p := 90
			if str(g["groupId"]) == group {
				p = 120
			}
			score("groupNickname", str(g["groupNickname"]), p)
		}
		if high > 0 {
			m := identityGroup(x, group)
			m["matchScore"] = high
			m["matchedFields"] = fields
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i]["matchScore"].(int), out[j]["matchScore"].(int)
		if a != b {
			return a > b
		}
		return str(out[i]["qq"]) < str(out[j]["qq"])
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
func (s *Service) resolveIdentity(_ context.Context, a Args) (any, error) {
	q := str(a["query"])
	if q == "" {
		return nil, errors.New("请提供身份查询内容")
	}
	group := str(a["groupId"])
	r := s.findIdentity(q, group, bounded(a, "maxResults", 10, 1, 20))
	s.mu.Lock()
	defer s.mu.Unlock()
	return Args{"query": q, "groupId": a["groupId"], "matches": r, "ambiguous": len(r) > 1 && r[0]["matchScore"] == r[1]["matchScore"], "cache": Args{"fetchedAt": expiry(s.identity.Fetched), "stats": s.identity.stats()}}, nil
}
