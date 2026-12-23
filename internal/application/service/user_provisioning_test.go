package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type provisioningUserRepo struct {
	interfaces.UserRepository
	created       *types.User
	updatedTenant uint64
	listAdminErr  error
}

func (r *provisioningUserRepo) ListSystemAdmins(context.Context, int, int) ([]*types.User, int64, error) {
	return nil, 0, r.listAdminErr
}

func (r *provisioningUserRepo) GetUserByUsername(context.Context, string) (*types.User, error) {
	return nil, nil
}

func (r *provisioningUserRepo) CreateUser(_ context.Context, user *types.User) error {
	copy := *user
	r.created = &copy
	return nil
}

func (r *provisioningUserRepo) UpdateUser(_ context.Context, user *types.User) error {
	r.updatedTenant = user.TenantID
	return nil
}

type provisioningTenantService struct {
	interfaces.TenantService
	createCalls int
}

func (s *provisioningTenantService) CreateTenant(context.Context, *types.Tenant) (*types.Tenant, error) {
	s.createCalls++
	return &types.Tenant{ID: 99}, nil
}

func (s *provisioningTenantService) GetTenantByID(_ context.Context, id uint64) (*types.Tenant, error) {
	return &types.Tenant{ID: id}, nil
}

type provisioningMemberService struct {
	interfaces.TenantMemberService
	members []*types.TenantMember
}

func (s *provisioningMemberService) ListByUser(context.Context, string) ([]*types.TenantMember, error) {
	return s.members, nil
}

func TestUserServiceRegisterTenantlessSkipsTenantCreation(t *testing.T) {
	repo := &provisioningUserRepo{}
	tenantSvc := &provisioningTenantService{}
	svc := &userService{userRepo: repo, tenantService: tenantSvc}

	user, err := svc.Register(context.Background(), &types.RegisterRequest{
		Username:           "alice",
		Email:              "alice@example.com",
		Password:           "supersecret",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if tenantSvc.createCalls != 0 {
		t.Fatalf("tenant create calls = %d, want 0", tenantSvc.createCalls)
	}
	if user.TenantID != 0 || repo.created == nil || repo.created.TenantID != 0 {
		t.Fatalf("tenantless user persisted with tenant: user=%d created=%v", user.TenantID, repo.created)
	}
}

func TestResolveLoginTenantIDRepairsTenantlessUserWithMembership(t *testing.T) {
	repo := &provisioningUserRepo{}
	tenantSvc := &provisioningTenantService{}
	memberSvc := &provisioningMemberService{members: []*types.TenantMember{
		{TenantID: 42, Status: types.TenantMemberStatusActive},
	}}
	svc := &userService{userRepo: repo, tenantService: tenantSvc, memberService: memberSvc}
	user := &types.User{ID: "alice", TenantID: 0}

	if got := svc.resolveLoginTenantID(context.Background(), user); got != 42 {
		t.Fatalf("resolved tenant = %d, want 42", got)
	}
	if repo.updatedTenant != 42 || user.TenantID != 42 {
		t.Fatalf("repair was not persisted: repo=%d user=%d", repo.updatedTenant, user.TenantID)
	}
}

// membershipLookupService lets tests control GetMembership independently
// of ListByUser so we can simulate "home tenant pointer is stale after
// RemoveMember" without also inventing residual membership rows.
type membershipLookupService struct {
	interfaces.TenantMemberService
	members  []*types.TenantMember
	byTenant map[uint64]*types.TenantMember
	listErr  error
	getErr   error
}

func (s *membershipLookupService) ListByUser(context.Context, string) ([]*types.TenantMember, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.members, nil
}

func (s *membershipLookupService) GetMembership(_ context.Context, _ string, tenantID uint64) (*types.TenantMember, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	if s.byTenant != nil {
		return s.byTenant[tenantID], nil
	}
	for _, m := range s.members {
		if m != nil && m.TenantID == tenantID {
			return m, nil
		}
	}
	return nil, nil
}

func TestHomeOrFirstMembershipTenantClearsStaleHome(t *testing.T) {
	repo := &provisioningUserRepo{}
	tenantSvc := &provisioningTenantService{}
	// Home still points at tenant 7, but the membership is gone. Another
	// active membership on tenant 42 must become the new home.
	memberSvc := &membershipLookupService{
		members: []*types.TenantMember{
			{TenantID: 42, Status: types.TenantMemberStatusActive},
		},
		byTenant: map[uint64]*types.TenantMember{},
	}
	svc := &userService{userRepo: repo, tenantService: tenantSvc, memberService: memberSvc}
	stalePref := uint64(7)
	user := &types.User{
		ID:       "alice",
		TenantID: 7,
		Preferences: types.UserPreferences{
			LastActiveTenantID: &stalePref,
		},
	}

	if got := svc.homeOrFirstMembershipTenant(context.Background(), user); got != 42 {
		t.Fatalf("resolved tenant = %d, want 42", got)
	}
	if user.TenantID != 42 {
		t.Fatalf("in-memory TenantID = %d, want 42 after repair", user.TenantID)
	}
	if user.Preferences.LastActiveTenantID != nil {
		t.Fatalf("LastActiveTenantID = %v, want nil after stale home clear", user.Preferences.LastActiveTenantID)
	}
	if repo.updatedTenant != 42 {
		t.Fatalf("persisted tenant = %d, want 42", repo.updatedTenant)
	}
}

func TestHomeOrFirstMembershipTenantKeepsValidHome(t *testing.T) {
	memberSvc := &membershipLookupService{
		byTenant: map[uint64]*types.TenantMember{
			7: {TenantID: 7, Status: types.TenantMemberStatusActive},
		},
	}
	svc := &userService{memberService: memberSvc}
	user := &types.User{ID: "alice", TenantID: 7}

	if got := svc.homeOrFirstMembershipTenant(context.Background(), user); got != 7 {
		t.Fatalf("resolved tenant = %d, want 7", got)
	}
	if user.TenantID != 7 {
		t.Fatalf("TenantID mutated to %d, want 7", user.TenantID)
	}
}

func TestBuildLoginMembershipsDoesNotSynthFromStaleHome(t *testing.T) {
	// Reproduces #2586: membership table is authoritative and empty after
	// RemoveMember, but users.tenant_id still points at the removed space.
	// The space switcher must NOT receive a synthesised membership row.
	memberSvc := &membershipLookupService{members: nil}
	svc := &userService{memberService: memberSvc}
	user := &types.User{ID: "alice", TenantID: 7}
	active := &types.Tenant{ID: 7, Name: "Removed Space"}

	got := svc.BuildLoginMemberships(context.Background(), user, active)
	if got == nil {
		t.Fatal("memberships must be non-nil (empty array contract)")
	}
	if len(got) != 0 {
		t.Fatalf("memberships = %#v, want empty (no synth from stale TenantID)", got)
	}
}

func TestBuildLoginMembershipsSynthsWhenMemberServiceMissing(t *testing.T) {
	// Partial DI graphs (tests / legacy wiring) still get the single-row
	// fallback so login responses keep a stable shape.
	svc := &userService{}
	user := &types.User{ID: "alice", TenantID: 7}
	active := &types.Tenant{ID: 7, Name: "Home"}

	got := svc.BuildLoginMemberships(context.Background(), user, active)
	if len(got) != 1 || got[0].TenantID != 7 || got[0].TenantName != "Home" {
		t.Fatalf("fallback memberships = %#v", got)
	}
}

func newBootstrapUserRepo(t *testing.T) interfaces.UserRepository {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "users.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&types.User{}); err != nil {
		t.Fatalf("migrate users: %v", err)
	}
	return apprepo.NewUserRepository(db)
}

func TestBootstrapUsernameMatchesExact(t *testing.T) {
	if !bootstrapUsernameMatches("  LiangDi  ", "LiangDi") {
		t.Fatal("trimmed userid should match")
	}
	if bootstrapUsernameMatches("alice", "Alice") {
		t.Fatal("case fold must not match")
	}
	if !bootstrapUsernameMatches("wecom_LiangDi", "LiangDi") {
		t.Fatal("legacy wecom_ username should match the same userid")
	}
	if bootstrapUsernameMatches("admin", "admin") {
		t.Fatal("username admin must never be a bootstrap target")
	}
	if bootstrapUsernameMatches("bob", "") {
		t.Fatal("empty bootstrap userid must not match")
	}
}

func TestShouldPromoteBootstrapSystemAdmin(t *testing.T) {
	ctx := context.Background()

	t.Run("promotes exact userid when no system admin exists", func(t *testing.T) {
		t.Setenv(BootstrapSystemAdminUserIDEnv, "  LiangDi ")
		t.Setenv(BootstrapSystemAdminEmailEnv, "")
		repo := newBootstrapUserRepo(t)
		if !shouldPromoteBootstrapSystemAdmin(ctx, repo, "LiangDi") {
			t.Fatal("exact userid should promote when no system admin exists")
		}
	})

	t.Run("does not fold case", func(t *testing.T) {
		t.Setenv(BootstrapSystemAdminUserIDEnv, "Alice")
		repo := newBootstrapUserRepo(t)
		if shouldPromoteBootstrapSystemAdmin(ctx, repo, "alice") {
			t.Fatal("alice must not match Alice")
		}
	})

	t.Run("ignores old email env", func(t *testing.T) {
		t.Setenv(BootstrapSystemAdminUserIDEnv, "")
		t.Setenv(BootstrapSystemAdminEmailEnv, "LiangDi")
		repo := newBootstrapUserRepo(t)
		if shouldPromoteBootstrapSystemAdmin(ctx, repo, "LiangDi") {
			t.Fatal("old email env must be ignored")
		}
	})

	t.Run("does not promote when a system admin already exists", func(t *testing.T) {
		t.Setenv(BootstrapSystemAdminUserIDEnv, "LiangDi")
		repo := newBootstrapUserRepo(t)
		if err := repo.CreateUser(ctx, &types.User{
			ID: "existing-admin", Username: "admin", IsActive: true, IsSystemAdmin: true,
		}); err != nil {
			t.Fatalf("seed existing admin: %v", err)
		}
		if shouldPromoteBootstrapSystemAdmin(ctx, repo, "LiangDi") {
			t.Fatal("must not promote when a system admin already exists")
		}
	})

	t.Run("fails closed when ListSystemAdmins returns an error", func(t *testing.T) {
		t.Setenv(BootstrapSystemAdminUserIDEnv, "LiangDi")
		repo := &provisioningUserRepo{listAdminErr: errors.New("db unavailable")}
		if shouldPromoteBootstrapSystemAdmin(ctx, repo, "LiangDi") {
			t.Fatal("bootstrap check error must fail closed")
		}
	})
}

func TestUserServiceRegisterDoesNotPromoteBootstrapSystemAdmin(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "HeGuoQi")
	repo := newBootstrapUserRepo(t)
	svc := &userService{userRepo: repo, tenantService: &provisioningTenantService{}}

	user, err := svc.Register(context.Background(), &types.RegisterRequest{
		Username:           "HeGuoQi",
		Email:              "heguoqi@example.com",
		Password:           "password123",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if user.IsSystemAdmin {
		t.Fatal("Register must not promote system admin")
	}

	persisted, err := repo.GetUserByUsername(context.Background(), "HeGuoQi")
	if err != nil {
		t.Fatalf("load persisted user: %v", err)
	}
	if persisted == nil {
		t.Fatal("registered user was not persisted")
	}
	if persisted.IsSystemAdmin {
		t.Fatal("persisted user must not be a system admin")
	}
}
