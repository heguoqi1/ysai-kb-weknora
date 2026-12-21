package service

import (
	"context"
	"errors"
	"testing"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// registerUserRepo records what Register creates and answers both duplicate
// lookups with "no such user".
type registerUserRepo struct {
	interfaces.UserRepository
	created []*types.User
}

func (r *registerUserRepo) GetUserByEmail(context.Context, string) (*types.User, error) {
	return nil, apprepo.ErrUserNotFound
}

func (r *registerUserRepo) GetUserByUsername(context.Context, string) (*types.User, error) {
	return nil, apprepo.ErrUserNotFound
}

func (r *registerUserRepo) CreateUser(_ context.Context, user *types.User) error {
	r.created = append(r.created, user)
	return nil
}

// TestRegisterRejectsWeComNamespace: Register must never hand out the
// username prefix or email domain WeCom login provisions its accounts in.
// WeCom login reuses the account at that address and grants it admin
// membership of the configured tenant, so a registrant holding it would
// become that tenant's admin.
func TestRegisterRejectsWeComNamespace(t *testing.T) {
	t.Setenv(BootstrapSystemAdminEmailEnv, "")

	cases := []struct {
		name, username, email string
	}{
		{"reserved username", "wecom_alice", "alice@example.com"},
		{"reserved email", "alice", "alice@wecom.local"},
		{"reserved email, mixed case", "alice", "Alice@WeCom.Local"},
		{"both reserved", "wecom_alice", "alice@wecom.local"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &registerUserRepo{}
			svc := NewUserService(&config.Config{}, repo, &stubAuthTokenRepo{}, nil, nil, nil)

			user, err := svc.Register(context.Background(), &types.RegisterRequest{
				Username:           tc.username,
				Email:              tc.email,
				Password:           "Password123",
				TenantProvisioning: types.TenantProvisioningTenantless,
			})
			if !errors.Is(err, ErrWeComReservedAccount) {
				t.Fatalf("Register(%q, %q) err = %v, want ErrWeComReservedAccount", tc.username, tc.email, err)
			}
			if user != nil || len(repo.created) != 0 {
				t.Fatalf("reserved identity created %+v (created=%d)", user, len(repo.created))
			}
		})
	}
}

// TestRegisterAllowsOrdinaryAccounts: the reservation only covers the exact
// prefix WeCom login uses and the exact domain, not lookalikes.
func TestRegisterAllowsOrdinaryAccounts(t *testing.T) {
	t.Setenv(BootstrapSystemAdminEmailEnv, "")

	cases := []struct {
		name, username, email string
	}{
		{"ordinary", "alice", "alice@example.com"},
		{"uppercase prefix", "Wecom_alice", "alice@example.com"},
		{"prefix in the middle", "alice_wecom_bob", "alice@example.com"},
		{"domain suffix", "alice", "alice@wecom.local.example.com"},
		{"subdomain", "alice", "alice@sub.wecom.local"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &registerUserRepo{}
			svc := NewUserService(&config.Config{}, repo, &stubAuthTokenRepo{}, nil, nil, nil)

			user, err := svc.Register(context.Background(), &types.RegisterRequest{
				Username:           tc.username,
				Email:              tc.email,
				Password:           "Password123",
				TenantProvisioning: types.TenantProvisioningTenantless,
			})
			if err != nil {
				t.Fatalf("Register(%q, %q): %v", tc.username, tc.email, err)
			}
			if user == nil || user.Username != tc.username || user.Email != tc.email {
				t.Fatalf("Register(%q, %q) = %+v", tc.username, tc.email, user)
			}
			if len(repo.created) != 1 {
				t.Fatalf("created %d users, want 1", len(repo.created))
			}
		})
	}
}
