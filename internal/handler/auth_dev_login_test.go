package handler

import (
	"context"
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

type stubDevLoginUserService struct {
	interfaces.UserService
	loginDev func(ctx context.Context, userid string) (*types.LoginResponse, error)
}

func (s *stubDevLoginUserService) LoginDev(
	ctx context.Context, userid string,
) (*types.LoginResponse, error) {
	return s.loginDev(ctx, userid)
}

func newDevLoginTestRouter(h *AuthHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(errorCapture())
	r.POST("/auth/dev-login", h.DevLogin)
	return r
}

func TestDevLoginDisabled(t *testing.T) {
	us := &stubDevLoginUserService{
		loginDev: func(context.Context, string) (*types.LoginResponse, error) {
			return nil, service.ErrDevLoginDisabled
		},
	}
	h := NewAuthHandler(&config.Config{WeComAuth: &config.WeComAuthConfig{DevLoginEnabled: false}}, us, nil, nil, nil)
	r := newDevLoginTestRouter(h)

	req := httptest.NewRequest(http.MethodPost, "/auth/dev-login", strings.NewReader(`{"userid":"bob"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body=%q)", w.Code, w.Body.String())
	}
	body := decodeWeComBody(t, w)
	if body["success"] != false || body["message"] != "dev_login_disabled" {
		t.Errorf("body = %v, want success=false message=dev_login_disabled", body)
	}
}

func TestDevLoginSuccess(t *testing.T) {
	var gotUserID string
	us := &stubDevLoginUserService{
		loginDev: func(_ context.Context, userid string) (*types.LoginResponse, error) {
			gotUserID = userid
			return &types.LoginResponse{
				Success: true,
				User:    &types.User{ID: "u1"},
				Token:   "tok",
			}, nil
		},
	}
	h := NewAuthHandler(&config.Config{WeComAuth: &config.WeComAuthConfig{DevLoginEnabled: true}}, us, nil, nil, nil)
	r := newDevLoginTestRouter(h)

	req := httptest.NewRequest(http.MethodPost, "/auth/dev-login", strings.NewReader(`{"userid":"bob"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", w.Code, w.Body.String())
	}
	if gotUserID != "bob" {
		t.Errorf("service got userid=%q, want bob", gotUserID)
	}
	raw := w.Body.String()
	if !strings.Contains(raw, `"token":"tok"`) || !strings.Contains(raw, `"user"`) {
		t.Errorf("body = %q, want token and user", raw)
	}
}

func TestDevLoginInvalidBody(t *testing.T) {
	for _, body := range []string{`{}`, `{"userid":""}`, `not json`} {
		t.Run(body, func(t *testing.T) {
			calls := 0
			us := &stubDevLoginUserService{
				loginDev: func(context.Context, string) (*types.LoginResponse, error) {
					calls++
					return &types.LoginResponse{Success: true}, nil
				},
			}
			h := NewAuthHandler(&config.Config{WeComAuth: &config.WeComAuthConfig{DevLoginEnabled: true}}, us, nil, nil, nil)
			r := newDevLoginTestRouter(h)

			req := httptest.NewRequest(http.MethodPost, "/auth/dev-login", strings.NewReader(body))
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
