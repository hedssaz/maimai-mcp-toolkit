package scores

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// An HTTP transport fixture exercises real URL, method, headers and body
// composition, without contacting Water Fish, LXNS, or a QQ account.
type transportFixture func(*http.Request) *http.Response

func (f transportFixture) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }
func reply(code int, data string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(data))}
}
func clientFixture(f transportFixture) *http.Client { return &http.Client{Transport: f} }
func call(t *testing.T, s *Service, name, args string) Args {
	t.Helper()
	v, e := s.Handlers()[name](context.Background(), json.RawMessage(args))
	if e != nil {
		t.Fatal(e)
	}
	r, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%T %v", v, v)
	}
	return r
}
func TestWaterFishOAuthDoesNotAffectPublicB50(t *testing.T) {
	var requests []string
	s := New(Config{DataDir: "../../../data", DivingFishClientID: "fixture-id", DivingFishClientSecret: "fixture-only", Client: clientFixture(func(r *http.Request) *http.Response {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/oauth/token" {
			if e := r.ParseForm(); e != nil {
				t.Fatal(e)
			}
			want := fmt.Sprintf("ref:%x", sha256.Sum256([]byte("fixture-id:12345")))
			if r.Form.Get("subject") != want || r.Form.Get("scope") != "prober.records.read" || r.Form.Get("client_secret") != "fixture-only" {
				t.Fatalf("incorrect grant form")
			}
			return reply(200, `{"access_token":"fixture-access","expires_in":300}`)
		}
		if r.URL.Path == "/api/maimaidxprober/query/player" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Developer-Token") != "" {
				t.Error("credentials were forwarded to public B50")
			}
			return reply(200, `{"nickname":"Fixture","rating":120,"charts":{"sd":[{"song_id":8,"type":"SD","level_index":0,"achievements":100,"ra":108}],"dx":[]}}`)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-access" || r.Header.Get("Developer-Token") != "" || r.URL.Query().Has("qq") {
			t.Errorf("incorrect private score credential/selector routing")
		}
		if r.URL.Path == "/api/maimaidxprober/player/plate" {
			var p Args
			_ = json.NewDecoder(r.Body).Decode(&p)
			if r.Method != "POST" || p["qq"] != nil || len(asList(p["version"])) != 1 {
				t.Error("incorrect forwarding for plate")
			}
			return reply(200, `{"verlist":[]}`)
		}
		return reply(200, `{"records":[{"song_id":8,"type":"SD","level_index":0,"achievements":100,"ra":108},{"song_id":9,"type":"SD","level_index":0,"achievements":99,"ra":100}]}`)
	})})
	b50 := call(t, s, "query_b50", `{"qq":"12345","includeChartMetadata":false}`)
	if asMap(b50["counts"])["total"] != 1 {
		t.Fatal(b50)
	}
	records := call(t, s, "query_maimai_player_records", `{"qq":"12345","musicId":8}`)
	if v := records["records"].([]Args); len(v) != 1 || str(v[0]["songId"]) != "8" {
		t.Fatal(v)
	}
	song := call(t, s, "query_maimai_song_score", `{"qq":"12345","songQuery":"真爱歌","developerToken":"legacy-ignore"}`)
	if str(asMap(song["record"])["songId"]) != "8" {
		t.Fatal(song)
	}
	call(t, s, "diving_fish_api", `{"operation":"maimai_query_plate_post","body":{"qq":"12345","version":["maimai"]},"developerToken":"legacy-ignore"}`)
	if got := strings.Join(requests, ","); got != "POST /api/maimaidxprober/query/player,POST /oauth/token,GET /api/maimaidxprober/player/records,GET /api/maimaidxprober/player/records,POST /api/maimaidxprober/player/plate" {
		t.Fatal(got)
	}
}

func TestNoRecordsRequestBeforeConsent(t *testing.T) {
	n := 0
	s := New(Config{DivingFishClientID: "id", DivingFishClientSecret: "secret", Client: clientFixture(func(r *http.Request) *http.Response {
		n++
		if r.URL.Path != "/oauth/token" {
			t.Error("requested records despite failed consent")
		}
		return reply(403, `{"error":"consent_required","detail":"fixture-not-for-log"}`)
	})})
	v, e := s.Handlers()["query_maimai_player_records"](context.Background(), json.RawMessage(`{"qq":"12345"}`))
	if n != 1 || v != nil || e == nil || !strings.Contains(e.Error(), "consent_required") || strings.Contains(e.Error(), "fixture-not-for-log") {
		t.Fatalf("unexpected failed consent response: %v %v", v, e)
	}
}

func TestLXNSPKCEContextAndDurability(t *testing.T) {
	dir := t.TempDir()
	var challenge string
	config := Config{StateDir: dir, LXNSClientID: "fixture-app", LXNSClientSecret: "fixture-secret", LXNSRedirectURI: "https://example.invalid/callback", Client: clientFixture(func(r *http.Request) *http.Response {
		if e := r.ParseForm(); e != nil {
			t.Fatal(e)
		}
		if r.Method != "POST" || r.Form.Get("code") != "device-code" || r.Form.Get("grant_type") != "authorization_code" {
			t.Error("incorrect token exchange")
		}
		verifier := r.Form.Get("code_verifier")
		h := sha256.Sum256([]byte(verifier))
		if !strings.HasSuffix(challenge, base64.RawURLEncoding.EncodeToString(h[:])) {
			t.Error("PKCE challenge mismatch")
		}
		return reply(200, `{"success":true,"data":{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":500}}`)
	})}
	s := New(config)
	r := call(t, s, "maimai_lxns_oauth_url", `{"qq":"12345","adapterId":"onebot","groupId":"group-1","botQq":"bot-1","state":"opaque"}`)
	u, e := url.Parse(str(r["authorizationUrl"]))
	if e != nil {
		t.Fatal(e)
	}
	challenge = u.Query().Get("code_challenge")
	if u.Query().Get("state") != "opaque" || u.Query().Get("code_challenge_method") != "S256" || len(challenge) != 43 {
		t.Fatal(u)
	}
	if v := call(t, s, "maimai_lxns_prepare_poke", `{"qq":"12345","adapterId":"onebot","groupId":"group-1","botQq":"bot-1","code":"code=device-code&state=opaque"}`); v["pending"] != true {
		t.Fatal(v)
	}
	if v := call(t, s, "maimai_lxns_confirm_poke", `{"qq":"12345","adapterId":"onebot","groupId":"wrong","botQq":"bot-1"}`); v["status"] != "context_mismatch" {
		t.Fatal(v)
	}
	v := call(t, s, "maimai_lxns_confirm_poke", `{"qq":"12345","adapterId":"onebot","groupId":"group-1","botQq":"bot-1"}`)
	if v["confirmed"] != true || v["accessToken"] != nil || v["refreshToken"] != nil {
		t.Fatal(v)
	}
	st, e := os.Stat(filepath.Join(dir, "go-lxns-bindings.json"))
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("binding file permissions: %v %v", st, e)
	}
	after := New(config)
	if v := call(t, after, "maimai_lxns_status", `{"qq":"12345"}`); v["bound"] != true {
		t.Fatal(v)
	}
	call(t, after, "maimai_lxns_unbind", `{"qq":"12345"}`)
	if v := call(t, New(config), "maimai_lxns_status", `{"qq":"12345"}`); v["bound"] != false {
		t.Fatal(v)
	}
}

func TestIdentityRefreshPersistsAndIgnoresRemarks(t *testing.T) {
	var mu sync.Mutex
	var touched []string
	config := Config{StateDir: t.TempDir(), NapCatURL: "http://napcat.test", NapCatToken: "fixture-nap", Client: clientFixture(func(r *http.Request) *http.Response {
		if r.Header.Get("Authorization") != "Bearer fixture-nap" {
			t.Error("NapCat authorization mismatch")
		}
		mu.Lock()
		touched = append(touched, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/get_friend_list":
			return reply(200, `{"status":"ok","retcode":0,"data":[{"user_id":12345,"nickname":"QQ Name","remark":"should-not-persist"}]}`)
		case "/get_group_list":
			return reply(200, `{"status":"ok","retcode":0,"data":[{"group_id":100,"group_name":"Example Group"}]}`)
		default:
			return reply(200, `{"status":"ok","retcode":0,"data":[{"user_id":12345,"nickname":"QQ Name","card":"Group Name"}]}`)
		}
	})}
	s := New(config)
	if v := call(t, s, "refresh_qq_identity_cache", `{"groupDelayMs":0}`); v["started"] != true {
		t.Fatal(v)
	}
	deadline := time.Now().Add(time.Second)
	for {
		v := call(t, s, "qq_identity_job_status", `{}`)
		status := asMap(v["job"])["status"]
		if status == "completed" {
			break
		}
		if status == "failed" || time.Now().After(deadline) {
			t.Fatal(v)
		}
		time.Sleep(time.Millisecond)
	}
	r := call(t, New(config), "resolve_qq_identity", `{"query":"Group Name","groupId":"100"}`)
	v := r["matches"].([]Args)
	if len(v) != 1 || v[0]["qq"] != "12345" || asMap(v[0]["preferredGroup"])["groupNickname"] != "Group Name" {
		t.Fatal(r)
	}
	stored, e := os.ReadFile(filepath.Join(config.StateDir, "go-qq-identity.json"))
	if e != nil || strings.Contains(string(stored), "should-not-persist") {
		t.Fatal("identity snapshot contains a friend remark")
	}
	if _, e := s.Handlers()["refresh_qq_identity_cache"](context.Background(), json.RawMessage(`{"napcatBaseUrl":"https://untrusted.invalid"}`)); e == nil {
		t.Fatal("arbitrary NapCat endpoint override accepted")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(touched) != 3 {
		t.Fatal(touched)
	}
}

func TestGenericOAuthRejectsAmbiguityAndRedactsEchoedSecrets(t *testing.T) {
	n := 0
	s := New(Config{DivingFishClientID: "fixture-id", DivingFishClientSecret: "fixture-only", Client: clientFixture(func(r *http.Request) *http.Response {
		n++
		if r.URL.Path == "/oauth/token" {
			return reply(200, `{"access_token":"fixture-access","expires_in":300}`)
		}
		return reply(200, `{"echo":"prefix fixture-access fixture-only ignored-token suffix","access_token":"fixture-access"}`)
	})})
	h := s.Handlers()["diving_fish_api"]
	for _, a := range []string{
		`{"operation":"maimai_dev_player_records_get","query":{"qq":"12345","username":"another"}}`,
		`{"operation":"maimai_query_plate_post","query":{"qq":"12345"},"body":{"qq":"12345","version":["maimai"]}}`,
	} {
		if _, e := h(context.Background(), json.RawMessage(a)); e == nil {
			t.Fatalf("accepted ambiguous OAuth request: %s", a)
		}
	}
	if n != 0 {
		t.Fatal("ambiguous request caused network traffic")
	}
	out := call(t, s, "diving_fish_api", `{"operation":"maimai_dev_player_records_get","query":{"qq":"12345"},"developerToken":"ignored-token"}`)
	data, _ := json.Marshal(out)
	for _, secret := range []string{"fixture-access", "fixture-only", "ignored-token"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("generic response leaked a credential")
		}
	}
	if n != 2 {
		t.Fatalf("expected authenticated read, got %d requests", n)
	}
}
