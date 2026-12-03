package rankings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRankingJobCachesFiltersAndClears(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/get_group_member_list" {
			t.Error("unexpected NapCat request")
			http.NotFound(w, r)
			return
		}
		var q map[string]any
		if json.NewDecoder(r.Body).Decode(&q) != nil || q["group_id"] != float64(12345) {
			t.Error("wrong group")
		}
		w.Write([]byte(`{"status":"ok","retcode":0,"data":[{"user_id":10001,"nickname":"A"},{"user_id":"10002","card":"B"},{"user_id":10003,"nickname":"C"}]}`))
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := Config{StateDir: t.TempDir(), NapCatURL: server.URL, B50: func(_ context.Context, raw json.RawMessage) (any, error) {
		var q map[string]string
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err
		}
		switch q["qq"] {
		case "10001":
			return map[string]any{"player": map[string]any{"rating": 9000}}, nil
		case "10002":
			return map[string]any{"rating": 15000}, nil
		}
		return nil, errors.New("private")
	}}
	s := New(ctx, cfg)
	call := func(s *Service, name, raw string) map[string]any {
		t.Helper()
		out, err := s.Handlers()[name](ctx, json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)
	}
	started := call(s, "group_b50_report", `{"groupId":"12345"}`)
	if started["job"].(Job).Status != "running" {
		t.Fatal(started)
	}
	var done bool
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); {
		j := call(s, "group_b50_job_status", `{"groupId":"12345"}`)["job"].(*Job)
		if j.Status == "completed" {
			done = true
			break
		}
		if j.Status == "failed" {
			t.Fatal(j.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !done {
		t.Fatal("job did not complete")
	}
	reopened := New(ctx, cfg)
	report := call(reopened, "group_b50_report", `{"groupId":"12345","ratingMin":10000,"outputLimit":1}`)
	rows := report["rows"].([]Row)
	if len(rows) != 1 || rows[0].QQ != "10002" || rows[0].Rank != 1 {
		t.Fatal(report)
	}
	member := call(reopened, "group_b50_member_rank", `{"groupId":"12345","qq":"10001"}`)
	if member["target"].(Row).Rank != 2 {
		t.Fatal(member)
	}
	cleared := call(reopened, "clear_group_b50_cache", `{"groupId":"12345"}`)
	if cleared["cleared"] != true {
		t.Fatal(cleared)
	}
	cache := call(reopened, "group_b50_cache_status", `{"groupId":"12345"}`)
	if cache["exists"] != false {
		t.Fatal(cache)
	}
}

func TestOnlyConfiguredNapCat(t *testing.T) {
	ctx := context.Background()
	svc := New(ctx, Config{StateDir: t.TempDir()})
	for _, raw := range []string{`{"groupId":"../x"}`, `{"groupId":"12345","napcatBaseUrl":"http://other.invalid"}`, `{"groupId":"12345","timeoutMs":0}`} {
		if _, err := svc.Handlers()["group_b50_report"](ctx, json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestSongQueriesShareOneFullGroupSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"ok","data":[{"user_id":10001,"nickname":"Test"}]}`))
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fetched atomic.Int32
	state := t.TempDir()
	service := New(ctx, Config{StateDir: state, NapCatURL: server.URL, Records: func(_ context.Context, q json.RawMessage) (any, error) {
		fetched.Add(1)
		return map[string]any{"records": []map[string]any{
			{"songId": 101, "title": "One", "type": "SD", "levelIndex": 3, "achievements": 100.02, "ra": 300},
			{"songId": 202, "title": "Two", "type": "DX", "levelIndex": 4, "achievements": 99.89, "ra": 275},
		}}, nil
	}})
	call := func(s *Service, name, raw string) map[string]any {
		t.Helper()
		v, err := s.Handlers()[name](ctx, json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return v.(map[string]any)
	}
	call(service, "group_song_score_report", `{"groupId":"4321","queryDelayMs":0}`)
	done := false
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); {
		v := call(service, "group_song_score_job_status", `{"groupId":"4321"}`)["job"].(*Job)
		if v.Status == "completed" {
			done = true
			break
		}
		if v.Status == "failed" {
			t.Fatal(v.Error)
		}
		time.Sleep(time.Millisecond * 10)
	}
	if !done {
		t.Fatal("song refresh did not complete")
	}
	reopen := New(ctx, Config{StateDir: state})
	for _, probe := range []struct {
		args string
		want float64
	}{
		{`{"groupId":"4321","musicId":101,"songType":"Standard","levelIndex":3}`, 100.02},
		{`{"groupId":"4321","songQuery":"two","levelIndex":4}`, 99.89},
	} {
		ret := call(reopen, "group_song_score_report", probe.args)
		rows := ret["rows"].([]Row)
		if len(rows) != 1 || rows[0].Achievements != probe.want {
			t.Fatal(ret)
		}
	}
	if n := fetched.Load(); n != 1 {
		t.Fatalf("expected one full-score fetch, got %d", n)
	}
}
