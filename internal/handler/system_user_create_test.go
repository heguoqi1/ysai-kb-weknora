package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// createUserService records the request handed to AdminCreateUser so
// tests can pin that a closed create endpoint never reaches the service.
type createUserService struct {
	interfaces.UserService
	createdUser     *types.User
	generated       string
	err             error
	gotReq          *types.AdminCreateUserRequest
	gotProvisioning types.TenantProvisioningMode
}

func (s *createUserService) AdminCreateUser(
	_ context.Context,
	req *types.AdminCreateUserRequest,
	provisioning types.TenantProvisioningMode,
) (*types.User, string, error) {
	record := *req
	s.gotReq = &record
	s.gotProvisioning = provisioning
	return s.createdUser, s.generated, s.err
}

func createSystemUserRouter(h *SystemHandler, actorID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.UserIDContextKey, actorID)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.POST("/system/admin/users/create", h.CreateSystemUser)
	return r
}

func performCreateSystemUser(t *testing.T, r *gin.Engine, body map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/system/admin/users/create", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func assertPasswordRegisterDisabled(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "password_register_disabled") {
		t.Fatalf("body=%s, want password_register_disabled", w.Body.String())
	}
}

func TestCreateSystemUserDisabled(t *testing.T) {
	users := &createUserService{createdUser: &types.User{
		ID: "u1", Username: "alice", Email: "alice@example.com",
	}}
	h := &SystemHandler{userSvc: users}
	r := createSystemUserRouter(h, "admin-user")

	w := performCreateSystemUser(t, r, map[string]string{
		"username": "alice", "email": "alice@example.com", "password": "PlainPass9",
	})
	assertPasswordRegisterDisabled(t, w)
	if users.gotReq != nil {
		t.Fatalf("closed create must not reach AdminCreateUser, got %+v", users.gotReq)
	}
}

func TestCreateSystemUserRejectsMalformedJSON(t *testing.T) {
	h := &SystemHandler{}
	r := createSystemUserRouter(h, "admin-user")

	req := httptest.NewRequest(http.MethodPost, "/system/admin/users/create",
		bytes.NewReader([]byte(`{"username": "alice"`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assertPasswordRegisterDisabled(t, w)
}
