package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/config"
)

func TestWeComClientGetUserIDCachesToken(t *testing.T) {
	var tokenCalls, infoCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			tokenCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "tok", "expires_in": 7200})
		case "/cgi-bin/auth/getuserinfo":
			infoCalls++
			if r.URL.Query().Get("code") != "code-1" || r.URL.Query().Get("access_token") != "tok" {
				t.Errorf("bad query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "UserId": "Alice"})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := NewWeComClient(&config.WeComAuthConfig{CorpID: "ww1", Secret: "s", APIBaseURL: srv.URL})
	for i := 0; i < 2; i++ {
		uid, err := c.GetUserID(context.Background(), "code-1")
		if err != nil || uid != "Alice" {
			t.Fatalf("GetUserID = %q, %v", uid, err)
		}
	}
	if tokenCalls != 1 || infoCalls != 2 {
		t.Fatalf("tokenCalls=%d infoCalls=%d", tokenCalls, infoCalls)
	}
}

func TestWeComClientGetUserIDErrors(t *testing.T) {
	cases := map[string]map[string]any{
		"errcode":   {"errcode": 40014, "errmsg": "invalid access_token"},
		"no userid": {"errcode": 0, "OpenId": "o1"},
	}
	for name, payload := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/cgi-bin/gettoken" {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "tok", "expires_in": 7200})
				return
			}
			_ = json.NewEncoder(w).Encode(payload)
		}))
		c := NewWeComClient(&config.WeComAuthConfig{CorpID: "ww1", Secret: "s", APIBaseURL: srv.URL})
		if _, err := c.GetUserID(context.Background(), "code"); err == nil {
			t.Errorf("%s: expected error", name)
		}
		srv.Close()
	}
}

func TestBuildWeComLoginURL(t *testing.T) {
	cfg := &config.WeComAuthConfig{CorpID: "ww1", AgentID: "1000002", RedirectURI: "https://kb.example.com/login"}
	qr, err := BuildWeComLoginURL(cfg, "qr", "st1")
	if err != nil || !strings.HasPrefix(qr, "https://login.work.weixin.qq.com/wwlogin/sso/login?") ||
		!strings.Contains(qr, "login_type=CorpApp") || !strings.Contains(qr, "appid=ww1") ||
		!strings.Contains(qr, "agentid=1000002") || !strings.Contains(qr, "state=st1") ||
		!strings.Contains(qr, "redirect_uri=https%3A%2F%2Fkb.example.com%2Flogin") {
		t.Fatalf("qr url = %q, %v", qr, err)
	}
	oauth, err := BuildWeComLoginURL(cfg, "oauth", "st1")
	if err != nil || !strings.HasPrefix(oauth, "https://open.weixin.qq.com/connect/oauth2/authorize?") ||
		!strings.Contains(oauth, "scope=snsapi_base") || !strings.Contains(oauth, "agentid=1000002") ||
		!strings.HasSuffix(oauth, "#wechat_redirect") {
		t.Fatalf("oauth url = %q, %v", oauth, err)
	}
	if _, err := BuildWeComLoginURL(cfg, "sms", "st1"); err == nil {
		t.Fatal("expected error for unknown mode")
	}
}

func TestWeComClientGetUserIDRetriesRejectedToken(t *testing.T) {
	for _, errCode := range []int{40014, 40001, 42001} {
		t.Run(fmt.Sprintf("%d", errCode), func(t *testing.T) {
			var tokenCalls, infoCalls int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/cgi-bin/gettoken":
					tokenCalls++
					_ = json.NewEncoder(w).Encode(map[string]any{
						"errcode":      0,
						"access_token": fmt.Sprintf("tok-%d", tokenCalls),
						"expires_in":   7200,
					})
				case "/cgi-bin/auth/getuserinfo":
					infoCalls++
					if got := r.URL.Query().Get("code"); got != "code-1" {
						t.Errorf("code = %q, want code-1", got)
					}
					if infoCalls == 1 {
						_ = json.NewEncoder(w).Encode(map[string]any{"errcode": errCode, "errmsg": "invalid access_token"})
						return
					}
					if got := r.URL.Query().Get("access_token"); got != "tok-2" {
						t.Errorf("retry used access_token %q, want the freshly fetched tok-2", got)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "UserId": "Alice"})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer srv.Close()

			c := NewWeComClient(&config.WeComAuthConfig{CorpID: "ww1", Secret: "s", APIBaseURL: srv.URL})
			uid, err := c.GetUserID(context.Background(), "code-1")
			if err != nil || uid != "Alice" {
				t.Fatalf("GetUserID = %q, %v; want Alice, nil", uid, err)
			}
			if tokenCalls != 2 || infoCalls != 2 {
				t.Fatalf("tokenCalls=%d infoCalls=%d, want 2 and 2", tokenCalls, infoCalls)
			}
		})
	}
}

func TestWeComStateStoreCap(t *testing.T) {
	store := newWeComStateStore(time.Hour)
	var first string
	for i := 0; i < wecomStateStoreMaxEntries; i++ {
		state, err := store.Issue()
		if err != nil {
			t.Fatalf("Issue %d: %v", i, err)
		}
		if i == 0 {
			first = state
		}
	}
	if _, err := store.Issue(); !errors.Is(err, ErrWeComStateStoreFull) {
		t.Fatalf("Issue at the cap err = %v, want ErrWeComStateStoreFull", err)
	}
	if len(store.states) != wecomStateStoreMaxEntries {
		t.Fatalf("store holds %d states, want %d", len(store.states), wecomStateStoreMaxEntries)
	}
	if !store.Consume(first) {
		t.Fatal("an existing state must still be consumable at the cap")
	}

	// Once the entries expire the purge frees room and Issue works again.
	expired := time.Now().Add(-time.Minute)
	for state := range store.states {
		store.states[state] = expired
	}
	if _, err := store.Issue(); err != nil {
		t.Fatalf("Issue after the entries expired: %v", err)
	}
}

func TestWeComStateStoreSingleUseAndExpiry(t *testing.T) {
	store := newWeComStateStore(10 * time.Minute)
	state, err := store.Issue()
	if err != nil || state == "" {
		t.Fatalf("Issue = %q, %v", state, err)
	}
	if !store.Consume(state) || store.Consume(state) {
		t.Fatal("state must work exactly once")
	}
	if store.Consume("never-issued") {
		t.Fatal("unknown state must be rejected")
	}
	expired := newWeComStateStore(-time.Minute)
	s, _ := expired.Issue()
	if expired.Consume(s) {
		t.Fatal("expired state must be rejected")
	}
}

// dropConnection closes the connection without writing a response, so the
// client fails with a transport error.
func dropConnection(w http.ResponseWriter, _ *http.Request) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

func TestWeComClientTransportErrorsHideCredentials(t *testing.T) {
	const secret, token = "topsecret", "access-token-value"

	// The gettoken call itself fails.
	srv := httptest.NewServer(http.HandlerFunc(dropConnection))
	c := NewWeComClient(&config.WeComAuthConfig{CorpID: "ww1", Secret: secret, APIBaseURL: srv.URL})
	_, err := c.GetUserID(context.Background(), "code-1")
	srv.Close()
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks corp secret: %v", err)
	}

	// The getuserinfo call fails after a token was fetched.
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi-bin/gettoken" {
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": token, "expires_in": 7200})
			return
		}
		dropConnection(w, r)
	}))
	c = NewWeComClient(&config.WeComAuthConfig{CorpID: "ww1", Secret: secret, APIBaseURL: srv.URL})
	_, err = c.GetUserID(context.Background(), "code-1")
	srv.Close()
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaks access token: %v", err)
	}
}

func TestWeComClientToleratesTrailingSlashInBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "tok", "expires_in": 7200})
		case "/cgi-bin/auth/getuserinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "UserId": "Alice"})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := NewWeComClient(&config.WeComAuthConfig{CorpID: "ww1", Secret: "s", APIBaseURL: srv.URL + "/"})
	uid, err := c.GetUserID(context.Background(), "code-1")
	if err != nil || uid != "Alice" {
		t.Fatalf("GetUserID = %q, %v", uid, err)
	}
}
