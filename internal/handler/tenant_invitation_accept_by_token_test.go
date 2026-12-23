package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// acceptByTokenInvitationSvc records whether AcceptByToken was called.
// Invitation accept is closed, so the handler must not reach the service.
type acceptByTokenInvitationSvc struct {
	interfaces.TenantInvitationService
	called bool
}

func (s *acceptByTokenInvitationSvc) AcceptByToken(_ context.Context, _ string, _ string) (*types.TenantMember, error) {
	s.called = true
	return &types.TenantMember{TenantID: 42, Role: types.TenantRoleViewer, Status: types.TenantMemberStatusActive}, nil
}

type acceptByTokenUserSvc struct {
	interfaces.UserService
	updateCalled bool
}

func (s *acceptByTokenUserSvc) GetUserByID(_ context.Context, _ string) (*types.User, error) {
	return &types.User{ID: "u-test", TenantID: 0, IsActive: true}, nil
}

func (s *acceptByTokenUserSvc) UpdateUser(_ context.Context, _ *types.User) error {
	s.updateCalled = true
	return nil
}

func newAcceptByTokenTestRouter(h *TenantInvitationHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), types.UserIDContextKey, "u-test"))
		c.Next()
	}, errorCapture())
	r.POST("/me/invitations/accept-by-token", h.AcceptMyInvitationByToken)
	r.POST("/me/invitations/:inv_id/accept", h.AcceptMyInvitation)
	return r
}

func TestAcceptMyInvitationByTokenDisabled(t *testing.T) {
	invites := &acceptByTokenInvitationSvc{}
	users := &acceptByTokenUserSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
	}
	r := newAcceptByTokenTestRouter(h)

	body := []byte(`{"token":"invite-token"}`)
	req := httptest.NewRequest(http.MethodPost, "/me/invitations/accept-by-token", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	if invites.called {
		t.Fatal("closed invitation accept must not call AcceptByToken")
	}
	if users.updateCalled {
		t.Fatal("closed invitation accept must not rewrite the user")
	}
}

func TestAcceptMyInvitationDisabled(t *testing.T) {
	invites := &acceptByTokenInvitationSvc{}
	users := &acceptByTokenUserSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
	}
	r := newAcceptByTokenTestRouter(h)

	req := httptest.NewRequest(http.MethodPost, "/me/invitations/9/accept", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	if users.updateCalled {
		t.Fatal("closed invitation accept must not rewrite the user")
	}
}
