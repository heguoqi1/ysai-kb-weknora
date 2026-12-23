package main

import (
	"context"
	"os"
	"strings"
	"testing"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type bootstrapUserSvc struct {
	interfaces.UserService
	byName      map[string]*types.User
	adminCount  int64
	updated     *types.User
	createCalls int
}

func (s *bootstrapUserSvc) GetUserByUsername(_ context.Context, username string) (*types.User, error) {
	if user, ok := s.byName[username]; ok {
		copied := *user
		return &copied, nil
	}
	return nil, apprepo.ErrUserNotFound
}

func (s *bootstrapUserSvc) ListSystemAdmins(context.Context, int, int) ([]*types.User, int64, error) {
	return nil, s.adminCount, nil
}

func (s *bootstrapUserSvc) UpdateUser(_ context.Context, user *types.User) error {
	copied := *user
	s.updated = &copied
	if existing, ok := s.byName[user.Username]; ok {
		existing.IsSystemAdmin = user.IsSystemAdmin
	}
	return nil
}

func TestBootstrapSystemAdminPromotesExistingUserID(t *testing.T) {
	svc := &bootstrapUserSvc{byName: map[string]*types.User{
		"LiangDi": {ID: "u-1", Username: "LiangDi", TenantID: 0, IsActive: true},
	}}
	bootstrapSystemAdmin(context.Background(), svc, "LiangDi")
	if svc.updated == nil || !svc.updated.IsSystemAdmin || svc.updated.Username != "LiangDi" {
		t.Fatalf("updated = %+v, want LiangDi promoted", svc.updated)
	}
	if svc.updated.TenantID != 0 {
		t.Fatalf("tenant=%d, want 0", svc.updated.TenantID)
	}
}

func TestBootstrapSystemAdminPromotesLegacyUsernameWithoutRename(t *testing.T) {
	svc := &bootstrapUserSvc{byName: map[string]*types.User{
		"wecom_LiangDi": {ID: "u-legacy", Username: "wecom_LiangDi", TenantID: 0, IsActive: true},
	}}
	bootstrapSystemAdmin(context.Background(), svc, "LiangDi")
	if svc.updated == nil || !svc.updated.IsSystemAdmin {
		t.Fatalf("updated = %+v, want legacy account promoted", svc.updated)
	}
	if svc.updated.Username != "wecom_LiangDi" {
		t.Fatalf("username = %q, startup must not rename", svc.updated.Username)
	}
}

func TestBootstrapSystemAdminDoesNotCreateMissingUser(t *testing.T) {
	svc := &bootstrapUserSvc{byName: map[string]*types.User{}}
	bootstrapSystemAdmin(context.Background(), svc, "LiangDi")
	if svc.updated != nil || svc.createCalls != 0 {
		t.Fatalf("missing user mutated: updated=%+v createCalls=%d", svc.updated, svc.createCalls)
	}
}

func TestBootstrapSystemAdminSkipsWhenAdminExists(t *testing.T) {
	svc := &bootstrapUserSvc{
		adminCount: 1,
		byName: map[string]*types.User{
			"LiangDi": {ID: "u-1", Username: "LiangDi", IsActive: true},
		},
	}
	bootstrapSystemAdmin(context.Background(), svc, "LiangDi")
	if svc.updated != nil {
		t.Fatalf("updated = %+v, want no promotion", svc.updated)
	}
}

func TestBootstrapSystemAdminIgnoresAdminUserID(t *testing.T) {
	svc := &bootstrapUserSvc{byName: map[string]*types.User{
		"admin": {ID: "u-admin", Username: "admin", TenantID: 10000, IsActive: true},
	}}
	bootstrapSystemAdmin(context.Background(), svc, "admin")
	if svc.updated != nil {
		t.Fatalf("updated = %+v, admin must not be a bootstrap target", svc.updated)
	}
}

func TestRunStartupBootstrapReadsUserIDEnvOnly(t *testing.T) {
	t.Setenv(service.BootstrapSystemAdminUserIDEnv, "")
	t.Setenv(service.BootstrapSystemAdminEmailEnv, "LiangDi")
	if got := strings.TrimSpace(os.Getenv(bootstrapEnvVar)); got != "" {
		t.Fatalf("bootstrap env = %q, want empty when only old email env is set", got)
	}
}
