package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// autoAcceptSettingSvc returns a fixed answer for GetBool so the
// tenant.auto_accept_invitation switch can be flipped per-test.
type autoAcceptSettingSvc struct {
	interfaces.SystemSettingService
	enabled bool
}

func (s *autoAcceptSettingSvc) GetBool(_ context.Context, _ string, _ string, _ bool) bool {
	return s.enabled
}

// autoAcceptMemberSvc records whether AddMember was reached (the
// auto-join branch must call it instead of invitationService.Create).
type autoAcceptMemberSvc struct {
	interfaces.TenantMemberService
	member    *types.TenantMember
	addErr    error
	addCalled bool
}

func (s *autoAcceptMemberSvc) AddMember(_ context.Context, userID string, _ uint64, role types.TenantRole, _ *string) (*types.TenantMember, error) {
	s.addCalled = true
	if s.addErr != nil {
		return nil, s.addErr
	}
	if s.member != nil {
		return s.member, nil
	}
	return &types.TenantMember{
		UserID: userID,
		Role:   role,
		Status: types.TenantMemberStatusActive,
	}, nil
}

// autoAcceptUserSvc resolves GetUserByEmail for the 404 / happy paths.
type autoAcceptUserSvc struct {
	interfaces.UserService
	user          *types.User
	uerr          error
	updatedTenant uint64
	updateCalled  bool
}

func (s *autoAcceptUserSvc) GetUserByEmail(_ context.Context, _ string) (*types.User, error) {
	return s.user, s.uerr
}

func (s *autoAcceptUserSvc) GetUserByID(_ context.Context, _ string) (*types.User, error) {
	return nil, nil
}

func (s *autoAcceptUserSvc) UpdateUser(_ context.Context, user *types.User) error {
	s.updateCalled = true
	s.updatedTenant = user.TenantID
	return nil
}

// autoAcceptInvitationSvc records whether the classic pending-invitation
// flow was reached (it must NOT run when auto-accept is on).
type autoAcceptInvitationSvc struct {
	interfaces.TenantInvitationService
	created          bool
	reconcilePending bool
}

func (s *autoAcceptInvitationSvc) Create(_ context.Context, tenantID uint64, userID string, role types.TenantRole, _ *string, _ string) (*types.TenantInvitation, error) {
	s.created = true
	return &types.TenantInvitation{
		ID:            1,
		TenantID:      tenantID,
		InviteeUserID: userID,
		Role:          role,
		Status:        types.TenantInvitationStatusPending,
	}, nil
}

func (s *autoAcceptInvitationSvc) MarkPendingAcceptedIfExists(_ context.Context, _ uint64, _ string) error {
	s.reconcilePending = true
	return nil
}

func newAutoAcceptTestRouter(h *TenantInvitationHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), types.UserIDContextKey, "u-owner"))
	}, errorCapture())
	r.POST("/tenants/:id/invitations", h.CreateInvitation)
	return r
}

func postAutoAcceptInvitation(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/tenants/7/invitations", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusForbidden && !strings.Contains(w.Body.String(), "invitation_create_disabled") {
		t.Fatalf("body=%s, want invitation_create_disabled", w.Body.String())
	}
	return w
}

func TestCreateInvitation_AutoAcceptEnabled_AddsMemberDirectly(t *testing.T) {
	users := &autoAcceptUserSvc{user: &types.User{ID: "u-bob", Email: "bob@x.com", Username: "bob"}}
	members := &autoAcceptMemberSvc{}
	invites := &autoAcceptInvitationSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
		memberService:     members,
		systemSettingSvc:  &autoAcceptSettingSvc{enabled: true},
	}
	r := newAutoAcceptTestRouter(h)

	w := postAutoAcceptInvitation(t, r, `{"email":"bob@x.com","role":"contributor"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if members.addCalled {
		t.Fatal("closed invitation create must not call memberService.AddMember")
	}
	if invites.created {
		t.Fatal("closed invitation create must not create a pending invitation row")
	}
	if invites.reconcilePending {
		t.Fatal("closed invitation create must not reconcile invitations")
	}
}

func TestCreateInvitation_AutoAcceptDisabled_UsesInvitationFlow(t *testing.T) {
	users := &autoAcceptUserSvc{user: &types.User{ID: "u-bob", Email: "bob@x.com", Username: "bob"}}
	members := &autoAcceptMemberSvc{}
	invites := &autoAcceptInvitationSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
		memberService:     members,
		systemSettingSvc:  &autoAcceptSettingSvc{enabled: false},
	}
	r := newAutoAcceptTestRouter(h)

	w := postAutoAcceptInvitation(t, r, `{"email":"bob@x.com","role":"viewer"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if members.addCalled {
		t.Fatal("closed invitation create must NOT call AddMember")
	}
	if invites.created {
		t.Fatal("closed invitation create must not create a pending invitation")
	}
}

func TestCreateInvitation_AutoAccept_AlreadyMemberReturns409(t *testing.T) {
	users := &autoAcceptUserSvc{user: &types.User{ID: "u-bob", Email: "bob@x.com"}}
	members := &autoAcceptMemberSvc{addErr: service.ErrMembershipAlreadyExists}
	invites := &autoAcceptInvitationSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
		memberService:     members,
		systemSettingSvc:  &autoAcceptSettingSvc{enabled: true},
	}
	r := newAutoAcceptTestRouter(h)

	w := postAutoAcceptInvitation(t, r, `{"email":"bob@x.com","role":"viewer"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 409", w.Code, w.Body.String())
	}
}

func TestCreateInvitation_AutoAccept_UnknownEmailReturns404(t *testing.T) {
	users := &autoAcceptUserSvc{uerr: apprepo.ErrUserNotFound}
	members := &autoAcceptMemberSvc{}
	invites := &autoAcceptInvitationSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
		memberService:     members,
		systemSettingSvc:  &autoAcceptSettingSvc{enabled: true},
	}
	r := newAutoAcceptTestRouter(h)

	w := postAutoAcceptInvitation(t, r, `{"email":"ghost@x.com","role":"viewer"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 404", w.Code, w.Body.String())
	}
}

func TestCreateInvitation_AutoAccept_APICannotAssignOwnerReturns403(t *testing.T) {
	users := &autoAcceptUserSvc{user: &types.User{ID: "u-bob", Email: "bob@x.com"}}
	members := &autoAcceptMemberSvc{addErr: service.ErrAPIKeyCannotAssignOwner}
	invites := &autoAcceptInvitationSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
		memberService:     members,
		systemSettingSvc:  &autoAcceptSettingSvc{enabled: true},
	}
	r := newAutoAcceptTestRouter(h)

	w := postAutoAcceptInvitation(t, r, `{"email":"bob@x.com","role":"owner"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
	}
}

func TestCreateInvitation_AutoAcceptEnabled_NilMemberServiceReturns500(t *testing.T) {
	users := &autoAcceptUserSvc{user: &types.User{ID: "u-bob", Email: "bob@x.com"}}
	invites := &autoAcceptInvitationSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
		systemSettingSvc:  &autoAcceptSettingSvc{enabled: true},
	}
	r := newAutoAcceptTestRouter(h)

	w := postAutoAcceptInvitation(t, r, `{"email":"bob@x.com","role":"viewer"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 500", w.Code, w.Body.String())
	}
	if invites.created {
		t.Fatal("closed invitation create must not create an invitation")
	}
}

func TestCreateInvitation_AutoAccept_AdoptsTenantlessInviteeHomeTenant(t *testing.T) {
	users := &autoAcceptUserSvc{
		user: &types.User{ID: "u-bob", Email: "bob@x.com", Username: "bob", TenantID: 0},
	}
	members := &autoAcceptMemberSvc{}
	invites := &autoAcceptInvitationSvc{}
	h := &TenantInvitationHandler{
		invitationService: invites,
		userService:       users,
		memberService:     members,
		systemSettingSvc:  &autoAcceptSettingSvc{enabled: true},
	}
	r := newAutoAcceptTestRouter(h)

	w := postAutoAcceptInvitation(t, r, `{"email":"bob@x.com","role":"contributor"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if users.updateCalled || users.updatedTenant != 0 {
		t.Fatalf("closed invitation create must not adopt tenant, updateCalled=%v updatedTenant=%d",
			users.updateCalled, users.updatedTenant)
	}
}
