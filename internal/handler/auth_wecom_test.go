package handler

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// stubWeComUserService only implements the two WeCom entry points; every
// other UserService call panics via the nil interface embedding. Keeps the
// tests focused on the handlers' branching logic.
type stubWeComUserService struct {
	interfaces.UserService
	getWeComLoginURL func(ctx context.Context, mode string) (*types.WeComLoginURLResponse, error)
	loginWithWeCom   func(ctx context.Context, code, state string) (*types.LoginResponse, error)
}

func (s *stubWeComUserService) GetWeComLoginURL(
	ctx context.Context, mode string,
) (*types.WeComLoginURLResponse, error) {
	return s.getWeComLoginURL(ctx, mode)
}

func (s *stubWeComUserService) LoginWithWeCom(
	ctx context.Context, code, state string,
) (*types.LoginResponse, error) {
	return s.loginWithWeCom(ctx, code, state)
}

func newWeComTestRouter(h *AuthHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(errorCapture())
	r.GET("/auth/wecom/config", h.GetWeComConfig)
	r.GET("/auth/wecom/login-url", h.GetWeComLoginURL)
	r.POST("/auth/wecom/callback", h.WeComCallback)
	r.POST("/auth/login", h.Login)
	r.POST("/auth/register", h.Register)
	r.POST("/auth/register-by-invite", h.RegisterByInvite)
	r.POST("/auth/change-password", h.ChangePassword)
	return r
}

// decodeWeComBody decodes a JSON response body into a generic map.
func decodeWeComBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body is not JSON: %v (body=%q)", err, w.Body.String())
	}
	return body
}

func wecomTestConfig() *config.Config {
	return &config.Config{
		WeComAuth: &config.WeComAuthConfig{
			Enable:       true,
			CorpID:       "ww1",
			AgentID:      "1000002",
			Secret:       "s3cret",
			RedirectURI:  "https://kb/login",
			TenantID:     10000,
			AdminUserIDs: []string{"alice"},
		},
	}
}

// TestGetWeComConfigOmitsSecret: the public config endpoint exposes only what
// the login page needs to render the QR panel; the application secret must
// never leave the server.
func TestGetWeComConfigOmitsSecret(t *testing.T) {
	h := NewAuthHandler(wecomTestConfig(), &stubWeComUserService{}, nil, nil, nil)
	r := newWeComTestRouter(h)

	req := httptest.NewRequest(http.MethodGet, "/auth/wecom/config", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", w.Code, w.Body.String())
	}
	body := decodeWeComBody(t, w)
	for key, want := range map[string]any{
		"success":                true,
		"enabled":                true,
		"corp_id":                "ww1",
		"agent_id":               "1000002",
		"redirect_uri":           "https://kb/login",
		"password_login_enabled": false,
		"dev_login_enabled":      false,
	} {
		if got := body[key]; got != want {
			t.Errorf("body[%q] = %v, want %v", key, got, want)
		}
	}
	if raw := w.Body.String(); strings.Contains(raw, "s3cret") || strings.Contains(raw, "secret") {
		t.Errorf("response leaks the secret: %q", raw)
	}
}

// TestGetWeComConfigDevLoginEnabled: the public config reports the local-only
// development login switch so the login page can show the userid form.
func TestGetWeComConfigDevLoginEnabled(t *testing.T) {
	cfg := wecomTestConfig()
	cfg.WeComAuth.DevLoginEnabled = true
	h := NewAuthHandler(cfg, &stubWeComUserService{}, nil, nil, nil)
	r := newWeComTestRouter(h)

	req := httptest.NewRequest(http.MethodGet, "/auth/wecom/config", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", w.Code, w.Body.String())
	}
	body := decodeWeComBody(t, w)
	if body["dev_login_enabled"] != true {
		t.Errorf("dev_login_enabled = %v, want true", body["dev_login_enabled"])
	}
	if raw := w.Body.String(); strings.Contains(raw, "s3cret") || strings.Contains(raw, "secret") {
		t.Errorf("response leaks the secret: %q", raw)
	}
}

// TestGetWeComConfigWithoutWeComSection: a deployment without wecom_auth (or
// without any config at all) must get a well-formed "disabled" answer rather
// than a panic. Password login stays closed even when WeCom is missing.
func TestGetWeComConfigWithoutWeComSection(t *testing.T) {
	cases := map[string]*config.Config{
		"nil config":     nil,
		"nil wecom_auth": {},
		"disabled wecom": {WeComAuth: &config.WeComAuthConfig{}},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			h := NewAuthHandler(cfg, &stubWeComUserService{}, nil, nil, nil)
			r := newWeComTestRouter(h)

			req := httptest.NewRequest(http.MethodGet, "/auth/wecom/config", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%q)", w.Code, w.Body.String())
			}
			body := decodeWeComBody(t, w)
			if body["enabled"] != false {
				t.Errorf("enabled = %v, want false", body["enabled"])
			}
			if body["password_login_enabled"] != false {
				t.Errorf("password_login_enabled = %v, want false", body["password_login_enabled"])
			}
			if body["dev_login_enabled"] != false {
				t.Errorf("dev_login_enabled = %v, want false", body["dev_login_enabled"])
			}
			if body["corp_id"] != "" || body["agent_id"] != "" || body["redirect_uri"] != "" {
				t.Errorf("expected empty corp_id/agent_id/redirect_uri, got %v", body)
			}
		})
	}
}

// TestGetWeComLoginURLModeFromUserAgent: inside WeCom the browser is sent to
// the silent authorize page ("oauth"); a desktop browser gets the scan page
// ("qr"). An explicit ?mode= wins over the User-Agent, and anything else is
// rejected before the service issues a state.
func TestGetWeComLoginURLModeFromUserAgent(t *testing.T) {
	cases := []struct {
		name      string
		ua        string
		query     string
		wantMode  string
		wantCode  int
		wantCalls int
	}{
		{name: "wecom ua defaults to oauth", ua: "Mozilla wxwork/4.1", wantMode: "oauth", wantCode: http.StatusOK, wantCalls: 1},
		{name: "wecom ua case insensitive", ua: "Mozilla WXWORK/4.1", wantMode: "oauth", wantCode: http.StatusOK, wantCalls: 1},
		{name: "desktop ua defaults to qr", ua: "Mozilla/5.0 Chrome/120", wantMode: "qr", wantCode: http.StatusOK, wantCalls: 1},
		{name: "no ua defaults to qr", wantMode: "qr", wantCode: http.StatusOK, wantCalls: 1},
		{name: "explicit qr overrides wecom ua", ua: "Mozilla wxwork/4.1", query: "?mode=qr", wantMode: "qr", wantCode: http.StatusOK, wantCalls: 1},
		{name: "explicit oauth overrides desktop ua", ua: "Mozilla/5.0", query: "?mode=oauth", wantMode: "oauth", wantCode: http.StatusOK, wantCalls: 1},
		{name: "mode is trimmed", query: "?mode=%20qr%20", wantMode: "qr", wantCode: http.StatusOK, wantCalls: 1},
		{name: "unknown mode rejected", query: "?mode=sms", wantCode: http.StatusBadRequest, wantCalls: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMode string
			calls := 0
			us := &stubWeComUserService{
				getWeComLoginURL: func(_ context.Context, mode string) (*types.WeComLoginURLResponse, error) {
					calls++
					gotMode = mode
					return &types.WeComLoginURLResponse{
						Success:  true,
						LoginURL: "https://open.work.weixin.qq.com/wwopen/sso/qrConnect?state=st",
						State:    "st",
						Mode:     mode,
					}, nil
				},
			}
			h := NewAuthHandler(wecomTestConfig(), us, nil, nil, nil)
			r := newWeComTestRouter(h)

			req := httptest.NewRequest(http.MethodGet, "/auth/wecom/login-url"+tc.query, nil)
			if tc.ua != "" {
				req.Header.Set("User-Agent", tc.ua)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body=%q)", w.Code, tc.wantCode, w.Body.String())
			}
			if calls != tc.wantCalls {
				t.Fatalf("service calls = %d, want %d", calls, tc.wantCalls)
			}
			if tc.wantCode != http.StatusOK {
				if got := decodeWeComBody(t, w)["message"]; got != "invalid_mode" {
					t.Errorf("message = %v, want invalid_mode", got)
				}
				return
			}
			if gotMode != tc.wantMode {
				t.Errorf("mode passed to service = %q, want %q", gotMode, tc.wantMode)
			}
			body := decodeWeComBody(t, w)
			if body["mode"] != tc.wantMode || body["state"] != "st" || body["success"] != true {
				t.Errorf("unexpected body: %v", body)
			}
			if url, _ := body["login_url"].(string); !strings.Contains(url, "qrConnect") {
				t.Errorf("login_url = %q, want the service URL", url)
			}
		})
	}
}

// TestGetWeComLoginURLServiceErrors: a disabled deployment answers 403 with a
// stable code; anything else is an upstream failure (502), never a 200.
func TestGetWeComLoginURLServiceErrors(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantMsg  string
	}{
		{name: "disabled", err: service.ErrWeComDisabled, wantCode: http.StatusForbidden, wantMsg: "wecom_disabled"},
		{name: "wrapped disabled", err: fmt.Errorf("build url: %w", service.ErrWeComDisabled), wantCode: http.StatusForbidden, wantMsg: "wecom_disabled"},
		{name: "other", err: stderrors.New("boom"), wantCode: http.StatusBadGateway, wantMsg: "wecom_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			us := &stubWeComUserService{
				getWeComLoginURL: func(context.Context, string) (*types.WeComLoginURLResponse, error) {
					return nil, tc.err
				},
			}
			h := NewAuthHandler(wecomTestConfig(), us, nil, nil, nil)
			r := newWeComTestRouter(h)

			req := httptest.NewRequest(http.MethodGet, "/auth/wecom/login-url?mode=qr", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body=%q)", w.Code, tc.wantCode, w.Body.String())
			}
			body := decodeWeComBody(t, w)
			if body["success"] != false || body["message"] != tc.wantMsg {
				t.Errorf("body = %v, want success=false message=%s", body, tc.wantMsg)
			}
		})
	}
}

// TestWeComCallbackStatusMapping: every service outcome maps to one status and
// one stable machine-readable code the frontend can branch on.
func TestWeComCallbackStatusMapping(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantMsg  string
	}{
		{name: "not admin", err: service.ErrWeComNotAdmin, wantCode: http.StatusForbidden, wantMsg: "wecom_not_admin"},
		{name: "invalid state", err: service.ErrWeComInvalidState, wantCode: http.StatusBadRequest, wantMsg: "invalid_state"},
		{name: "disabled", err: service.ErrWeComDisabled, wantCode: http.StatusForbidden, wantMsg: "wecom_disabled"},
		{name: "account conflict", err: service.ErrWeComAccountConflict, wantCode: http.StatusForbidden, wantMsg: "wecom_account_conflict"},
		{name: "wrapped not admin", err: fmt.Errorf("login: %w", service.ErrWeComNotAdmin), wantCode: http.StatusForbidden, wantMsg: "wecom_not_admin"},
		{name: "other", err: stderrors.New("wecom api 500"), wantCode: http.StatusBadGateway, wantMsg: "wecom_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotCode, gotState string
			us := &stubWeComUserService{
				loginWithWeCom: func(_ context.Context, code, state string) (*types.LoginResponse, error) {
					gotCode, gotState = code, state
					return nil, tc.err
				},
			}
			h := NewAuthHandler(wecomTestConfig(), us, nil, nil, nil)
			r := newWeComTestRouter(h)

			req := httptest.NewRequest(http.MethodPost, "/auth/wecom/callback",
				strings.NewReader(`{"code":"c1","state":"s1"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body=%q)", w.Code, tc.wantCode, w.Body.String())
			}
			if gotCode != "c1" || gotState != "s1" {
				t.Errorf("service got code=%q state=%q, want c1/s1", gotCode, gotState)
			}
			body := decodeWeComBody(t, w)
			if body["success"] != false || body["message"] != tc.wantMsg {
				t.Errorf("body = %v, want success=false message=%s", body, tc.wantMsg)
			}
		})
	}
}

// TestWeComCallbackMissingFields: a callback without code or state is a
// malformed request and must be rejected before the service is called, so a
// bad request cannot burn a state the member still needs.
func TestWeComCallbackMissingFields(t *testing.T) {
	for _, body := range []string{`{}`, `{"code":"c1"}`, `{"state":"s1"}`, `{"code":"","state":"s1"}`, `not json`} {
		t.Run(body, func(t *testing.T) {
			calls := 0
			us := &stubWeComUserService{
				loginWithWeCom: func(context.Context, string, string) (*types.LoginResponse, error) {
					calls++
					return &types.LoginResponse{Success: true}, nil
				},
			}
			h := NewAuthHandler(wecomTestConfig(), us, nil, nil, nil)
			r := newWeComTestRouter(h)

			req := httptest.NewRequest(http.MethodPost, "/auth/wecom/callback", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%q)", w.Code, w.Body.String())
			}
			if calls != 0 {
				t.Fatalf("service calls = %d, want 0", calls)
			}
			if got := decodeWeComBody(t, w)["message"]; got != "invalid_request" {
				t.Errorf("message = %v, want invalid_request", got)
			}
		})
	}
}

// TestWeComCallbackSuccess: a successful exchange returns the same login
// payload shape as POST /auth/login.
func TestWeComCallbackSuccess(t *testing.T) {
	us := &stubWeComUserService{
		loginWithWeCom: func(context.Context, string, string) (*types.LoginResponse, error) {
			return &types.LoginResponse{
				Success: true,
				User:    &types.User{ID: "u1"},
				Token:   "tok",
			}, nil
		},
	}
	h := NewAuthHandler(wecomTestConfig(), us, nil, nil, nil)
	r := newWeComTestRouter(h)

	req := httptest.NewRequest(http.MethodPost, "/auth/wecom/callback",
		strings.NewReader(`{"code":"c1","state":"s1"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	if !strings.Contains(raw, `"token":"tok"`) || !strings.Contains(raw, `"user"`) {
		t.Errorf("body = %q, want token and user", raw)
	}
}

// TestWeComCallbackUnsuccessfulLogin: the service reports a refused login
// (for example a disabled account) without an error; the handler must answer
// 401 carrying the service's message rather than a token.
func TestWeComCallbackUnsuccessfulLogin(t *testing.T) {
	us := &stubWeComUserService{
		loginWithWeCom: func(context.Context, string, string) (*types.LoginResponse, error) {
			return &types.LoginResponse{Success: false, Message: "Account is disabled"}, nil
		},
	}
	h := NewAuthHandler(wecomTestConfig(), us, nil, nil, nil)
	r := newWeComTestRouter(h)

	req := httptest.NewRequest(http.MethodPost, "/auth/wecom/callback",
		strings.NewReader(`{"code":"c1","state":"s1"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body=%q)", w.Code, w.Body.String())
	}
	body := decodeWeComBody(t, w)
	if body["success"] != false || body["message"] != "Account is disabled" {
		t.Errorf("body = %v, want success=false message=Account is disabled", body)
	}
	if _, ok := body["token"]; ok {
		t.Errorf("body must not carry a token: %v", body)
	}
}

// TestPasswordLoginGate: every password entry point answers 403 before
// touching the request body, regardless of whether WeCom is configured.
func TestPasswordLoginGate(t *testing.T) {
	routes := []struct {
		path    string
		message string
	}{
		{"/auth/login", "password_login_disabled"},
		{"/auth/register", "password_register_disabled"},
		{"/auth/register-by-invite", "password_register_disabled"},
		{"/auth/change-password", "password_reset_disabled"},
	}
	cfgs := map[string]*config.Config{
		"complete wecom":      wecomTestConfig(),
		"nil config":          nil,
		"nil wecom_auth":      {},
		"wecom disabled":      {WeComAuth: &config.WeComAuthConfig{AdminUserIDs: []string{"alice"}}},
		"no admin userids":    {WeComAuth: &config.WeComAuthConfig{Enable: true}},
		"password login kept": {WeComAuth: &config.WeComAuthConfig{Enable: true, AdminUserIDs: []string{"alice"}, PasswordLoginEnabled: true}},
		"no secret":           {WeComAuth: &config.WeComAuthConfig{Enable: true, CorpID: "ww1", AgentID: "1000002", RedirectURI: "https://kb/login", TenantID: 10000, AdminUserIDs: []string{"alice"}}},
		"tenant zero":         {WeComAuth: &config.WeComAuthConfig{Enable: true, CorpID: "ww1", AgentID: "1000002", Secret: "s3cret", RedirectURI: "https://kb/login", AdminUserIDs: []string{"alice"}}},
		"blank admins":        {WeComAuth: &config.WeComAuthConfig{Enable: true, CorpID: "ww1", AgentID: "1000002", Secret: "s3cret", RedirectURI: "https://kb/login", TenantID: 10000, AdminUserIDs: []string{" "}}},
	}
	for name, cfg := range cfgs {
		t.Run(name, func(t *testing.T) {
			h := NewAuthHandler(cfg, &stubWeComUserService{}, nil, nil, nil)
			r := newWeComTestRouter(h)
			for _, route := range routes {
				req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(`{}`))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)

				if w.Code != http.StatusForbidden {
					t.Fatalf("%s: status = %d, want 403 (body=%q)", route.path, w.Code, w.Body.String())
				}
				body := decodeWeComBody(t, w)
				if body["success"] != false || body["message"] != route.message {
					t.Errorf("%s: body = %v, want success=false message=%s", route.path, body, route.message)
				}
			}

			req := httptest.NewRequest(http.MethodGet, "/auth/wecom/config", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("wecom config status = %d, want 200 (body=%q)", w.Code, w.Body.String())
			}
			body := decodeWeComBody(t, w)
			if body["password_login_enabled"] != false {
				t.Errorf("password_login_enabled = %v, want false", body["password_login_enabled"])
			}
		})
	}
}
