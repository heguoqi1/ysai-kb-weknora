package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCreateInviteLinkDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &TenantInvitationHandler{}
	r := gin.New()
	r.Use(errorCapture())
	r.POST("/tenants/:id/invite-links", h.CreateInviteLink)

	req := httptest.NewRequest(http.MethodPost, "/tenants/7/invite-links", bytes.NewBufferString(`{"role":"viewer"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "invitation_create_disabled") {
		t.Fatalf("body=%s, want invitation_create_disabled", w.Body.String())
	}
}
