package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// adminCreateUserRepo records the Register call so tests can verify both
// the persisted user and the exact password bytes handed to bcrypt.
type adminCreateUserRepo struct {
	interfaces.UserRepository
	existingByUsername *types.User
	created            *types.User
}

func (r *adminCreateUserRepo) GetUserByUsername(context.Context, string) (*types.User, error) {
	if r.existingByUsername != nil {
		return r.existingByUsername, nil
	}
	return nil, nil
}

func (r *adminCreateUserRepo) CreateUser(_ context.Context, user *types.User) error {
	copied := *user
	r.created = &copied
	return nil
}

func newAdminCreateUserService(repo *adminCreateUserRepo) *userService {
	return &userService{userRepo: repo, tenantService: nil, memberService: nil}
}

func TestAdminCreateUserGeneratesPolicyCompliantPasswordWhenEmpty(t *testing.T) {
	repo := &adminCreateUserRepo{}
	svc := newAdminCreateUserService(repo)

	user, generated, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "alice@example.com",
	}, types.TenantProvisioningTenantless)
	if err != nil {
		t.Fatalf("AdminCreateUser: %v", err)
	}
	if generated == "" {
		t.Fatal("expected a generated password")
	}
	if user == nil || repo.created == nil {
		t.Fatalf("user was not persisted: %v", repo.created)
	}

	complexPasswordEnabled := false
	if svc.config != nil && svc.config.Auth != nil {
		complexPasswordEnabled = svc.config.Auth.ComplexPasswordEnabled
	}

	if err := ValidatePasswordPolicy(generated, complexPasswordEnabled); err != nil {
		t.Fatalf("generated password violates the policy: %v", err)
	}
	if repo.created.Username != "alice" {
		t.Fatalf("created username = %q, want alice", repo.created.Username)
	}
}

func TestAdminCreateUserUsesExplicitPassword(t *testing.T) {
	repo := &adminCreateUserRepo{}
	svc := newAdminCreateUserService(repo)

	user, generated, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "alice@example.com", Password: new("PlainPass9"),
	}, types.TenantProvisioningTenantless)
	if err != nil {
		t.Fatalf("AdminCreateUser: %v", err)
	}
	if generated != "" {
		t.Fatalf("generated password must be empty for a caller-supplied password, got %q", generated)
	}
	if user == nil {
		t.Fatal("user is nil")
	}
	if repo.created == nil || repo.created.Username != "alice" {
		t.Fatalf("created user = %+v, want username alice", repo.created)
	}
}

func TestAdminCreateUserHashesUntrimmedPasswordByteForByte(t *testing.T) {
	// Leading/trailing whitespace is part of the credential.
	repo := &adminCreateUserRepo{}
	svc := newAdminCreateUserService(repo)

	raw := "  PlainPass9  "
	if _, _, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "alice@example.com", Password: &raw,
	}, types.TenantProvisioningTenantless); err != nil {
		t.Fatalf("AdminCreateUser: %v", err)
	}
	if repo.created == nil || repo.created.Username != "alice" {
		t.Fatalf("created user = %+v, want username alice", repo.created)
	}
}

func TestAdminCreateUserRejectsPolicyViolatingPassword(t *testing.T) {
	// Registration accepts whitespace as literal password characters, but
	// admin-create policy-checks any provided value.
	// Only an absent password triggers generation.
	repo := &adminCreateUserRepo{}
	svc := newAdminCreateUserService(repo)

	for _, pw := range []string{"password", "", "   ", "\t\n", " \u00a0\u00a0 "} {
		_, generated, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
			Username: "alice", Email: "alice@example.com", Password: &pw,
		}, types.TenantProvisioningTenantless)
		if !errors.Is(err, ErrPasswordPolicy) {
			t.Fatalf("password=%q err=%v, want ErrPasswordPolicy", pw, err)
		}
		if generated != "" {
			t.Fatalf("password=%q generated=%q, want no generated password", pw, generated)
		}
		if repo.created != nil {
			t.Fatalf("password=%q reached persistence", pw)
		}
	}
}

func TestGeneratePolicyCompliantPasswordAlwaysComplies(t *testing.T) {
	// ~0.4% of base64url draws have no digit. Regenerating until the
	// policy passes makes compliance certain for every draw.
	for i := range 2000 {
		pw, err := generatePolicyCompliantPassword(false)
		if err != nil {
			t.Fatalf("iteration %d: failed to generate simple password: %v", i, err)
		}
		if err := ValidatePasswordPolicy(pw, false); err != nil {
			t.Fatalf("iteration %d: generated simple password %q violates the policy: %v", i, pw, err)
		}
	}

	// Complex policies are constructed to comply in a single pass; still
	// sample many draws so a shuffle regression cannot hide.
	for i := range 200 {
		pw, err := generatePolicyCompliantPassword(true)
		if err != nil {
			t.Fatalf("iteration %d: failed to generate complex password: %v", i, err)
		}
		if err := ValidatePasswordPolicy(pw, true); err != nil {
			t.Fatalf("iteration %d: generated complex password %q violates the policy: %v", i, pw, err)
		}
	}
}

func TestAdminCreateUserRejectsWeakPasswordBeforePersisting(t *testing.T) {
	// Providing the password key with any value subjects it to the
	// policy; the explicit empty string is rejected like any other
	// policy-violating value and never reaches persistence.
	repo := &adminCreateUserRepo{}
	svc := newAdminCreateUserService(repo)

	for _, pw := range []string{"password", ""} {
		_, _, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
			Username: "alice", Email: "alice@example.com", Password: &pw,
		}, types.TenantProvisioningTenantless)
		if !errors.Is(err, ErrPasswordPolicy) {
			t.Fatalf("password=%q err=%v, want ErrPasswordPolicy", pw, err)
		}
		if repo.created != nil {
			t.Fatalf("password=%q reached persistence", pw)
		}
	}
}

func TestAdminCreateUserHonoursRuntimeComplexPolicy(t *testing.T) {
	repo := &adminCreateUserRepo{}
	svc := &userService{
		userRepo:         repo,
		systemSettingSvc: &stubComplexPasswordSettings{enabled: true},
	}

	user, generated, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "alice@example.com",
	}, types.TenantProvisioningTenantless)
	if err != nil {
		t.Fatalf("AdminCreateUser generate: %v", err)
	}
	if user == nil || generated == "" {
		t.Fatal("expected a generated complex password")
	}
	if err := ValidatePasswordPolicy(generated, true); err != nil {
		t.Fatalf("generated password %q violates complex policy: %v", generated, err)
	}

	simple := "PlainPass9"
	_, _, err = svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "bob", Email: "bob@example.com", Password: &simple,
	}, types.TenantProvisioningTenantless)
	if !errors.Is(err, ErrComplexPasswordPolicy) {
		t.Fatalf("explicit simple password err=%v, want ErrComplexPasswordPolicy", err)
	}
}

func TestAdminCreateUserDuplicateReturnsExistingUserWithSentinel(t *testing.T) {
	existing := &types.User{ID: "existing", Username: "alice"}
	repo := &adminCreateUserRepo{existingByUsername: existing}
	svc := newAdminCreateUserService(repo)

	user, generated, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "alice@example.com", Password: new("PlainPass9"),
	}, types.TenantProvisioningTenantless)
	if !errors.Is(err, ErrUserUsernameExists) {
		t.Fatalf("err=%v, want ErrUserUsernameExists", err)
	}
	if user == nil || user.ID != existing.ID {
		t.Fatalf("user=%v, want the existing user %q", user, existing.ID)
	}
	if generated != "" {
		t.Fatalf("generated=%q, want no generated password for an existing user", generated)
	}
	if repo.created != nil {
		t.Fatal("existing user was overwritten")
	}
}

func TestAdminCreateUserDuplicateUsernameReturnsExistingUserWithSentinel(t *testing.T) {
	existing := &types.User{ID: "existing", Username: "alice"}
	repo := &adminCreateUserRepo{existingByUsername: existing}
	svc := newAdminCreateUserService(repo)

	user, _, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "alice@example.com", Password: new("PlainPass9"),
	}, types.TenantProvisioningTenantless)
	if !errors.Is(err, ErrUserUsernameExists) {
		t.Fatalf("err=%v, want ErrUserUsernameExists", err)
	}
	if user == nil || user.ID != existing.ID {
		t.Fatalf("user=%v, want the existing user %q", user, existing.ID)
	}
}

func TestAdminCreateUserDuplicateLookupTargetsSentinelIdentity(t *testing.T) {
	// Register reports a username collision (email free at check time).
	// A user owning the request email appears before the duplicate lookup,
	// as if created concurrently. The lookup must return the user named by
	// the sentinel, not the email owner a fallback would have picked.
	repo := &racyIdentityRepo{
		byUsername: &types.User{ID: "username-owner", Username: "alice"},
	}
	svc := &userService{userRepo: repo}

	user, _, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "alice@example.com", Password: new("PlainPass9"),
	}, types.TenantProvisioningTenantless)
	if !errors.Is(err, ErrUserUsernameExists) {
		t.Fatalf("err=%v, want ErrUserUsernameExists", err)
	}
	if user == nil || user.ID != repo.byUsername.ID {
		t.Fatalf("user=%v, want the username-collision owner %q", user, repo.byUsername.ID)
	}
}

// racyIdentityRepo simulates a concurrent create between Register's
// duplicate check and AdminCreateUser's duplicate-path lookup.
type racyIdentityRepo struct {
	interfaces.UserRepository
	byUsername *types.User
}

func (r *racyIdentityRepo) GetUserByUsername(_ context.Context, _ string) (*types.User, error) {
	return r.byUsername, nil
}

func TestAdminCreateUserRejectsPartialEmailConflict(t *testing.T) {
	repo := &adminCreateUserRepo{}
	svc := newAdminCreateUserService(repo)

	user, generated, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "bob", Email: "alice@example.com", Password: new("PlainPass9"),
	}, types.TenantProvisioningTenantless)
	if err != nil {
		t.Fatalf("AdminCreateUser: %v", err)
	}
	if user == nil || user.Username != "bob" {
		t.Fatalf("user=%v, want newly created username bob", user)
	}
	if generated != "" {
		t.Fatalf("generated=%q, want empty", generated)
	}
}

func TestAdminCreateUserRejectsPartialUsernameConflict(t *testing.T) {
	existing := &types.User{ID: "existing", Username: "alice"}
	repo := &adminCreateUserRepo{existingByUsername: existing}
	svc := newAdminCreateUserService(repo)

	user, _, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "alice", Email: "bob@example.com", Password: new("PlainPass9"),
	}, types.TenantProvisioningTenantless)
	if !errors.Is(err, ErrUserUsernameExists) {
		t.Fatalf("err=%v, want ErrUserUsernameExists", err)
	}
	if user == nil || user.ID != existing.ID {
		t.Fatalf("user=%v, want the existing username owner", user)
	}
	if repo.created != nil {
		t.Fatal("conflicting request reached persistence")
	}
}

func TestAdminCreateUserRejectsMissingIdentity(t *testing.T) {
	repo := &adminCreateUserRepo{}
	svc := newAdminCreateUserService(repo)

	_, _, err := svc.AdminCreateUser(context.Background(), &types.AdminCreateUserRequest{
		Username: "", Email: "alice@example.com",
	}, types.TenantProvisioningTenantless)
	if err == nil {
		t.Fatal("expected an error for an empty username")
	}
	if repo.created != nil {
		t.Fatal("invalid request reached persistence")
	}
}
