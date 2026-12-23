package service

import (
	"context"
	"errors"
	"testing"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
)

func newDevLoginConfig(enabled bool) *config.Config {
	return &config.Config{WeComAuth: &config.WeComAuthConfig{
		Enable:          false,
		DevLoginEnabled: enabled,
	}}
}

func TestLoginDevCreatesTenantlessUser(t *testing.T) {
	ctx := context.Background()
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newDevLoginConfig(true), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginDev(ctx, "bob")
	if err != nil {
		t.Fatalf("LoginDev: %v", err)
	}

	if repo.created == nil {
		t.Fatal("no user was created")
	}
	created := repo.created
	if created.Username != "bob" {
		t.Fatalf("username = %q, want bob", created.Username)
	}
	if created.TenantID != 0 || !created.IsActive {
		t.Fatalf("created user tenant=%d active=%v, want tenant 0 and active", created.TenantID, created.IsActive)
	}
	if len(members.addCalls) != 0 {
		t.Fatalf("AddMember calls = %+v, want none for a tenantless dev login", members.addCalls)
	}
	if !resp.Success {
		t.Fatalf("login response = %+v, want success", resp)
	}
	if resp.User == nil || resp.User.ID != created.ID {
		t.Fatalf("response user = %+v, want created user %s", resp.User, created.ID)
	}
	if resp.Token == "" || resp.RefreshToken == "" {
		t.Fatalf("token pair missing: token=%q refresh=%q", resp.Token, resp.RefreshToken)
	}
	if tokens.createCalls != 2 {
		t.Fatalf("CreateToken calls = %d, want 2", tokens.createCalls)
	}
}

func TestLoginDevAdminUsesExistingOwner(t *testing.T) {
	ctx := context.Background()
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-admin", Username: "admin", TenantID: 1, IsActive: true}}
	members := &wecomLoginMemberService{}
	svc, _ := newWeComLoginService(newDevLoginConfig(true), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginDev(ctx, "  admin  ")
	if err != nil {
		t.Fatalf("LoginDev(admin): %v", err)
	}
	if repo.created != nil {
		t.Fatalf("admin account was created: %+v", repo.created)
	}
	if !resp.Success || resp.User == nil || resp.User.ID != "u-admin" || resp.Token == "" {
		t.Fatalf("login response = %+v, want success for existing admin", resp)
	}
}

func TestLoginDevAdminMissingDoesNotCreate(t *testing.T) {
	ctx := context.Background()
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newDevLoginConfig(true), repo, &wecomLoginTenantService{}, members)

	if _, err := svc.LoginDev(ctx, "admin"); err == nil {
		t.Fatal("LoginDev(admin) succeeded, want an error when the admin account is missing")
	}
	if repo.created != nil {
		t.Fatalf("missing admin caused a new account: %+v", repo.created)
	}
	if tokens.createCalls != 0 {
		t.Fatalf("CreateToken calls = %d, want 0", tokens.createCalls)
	}
}

func TestLoginDevDisabled(t *testing.T) {
	cases := map[string]*config.Config{
		"nil config":         nil,
		"nil wecom_auth":     {},
		"dev login disabled": newDevLoginConfig(false),
		"wecom on, dev off":  {WeComAuth: &config.WeComAuthConfig{Enable: true, DevLoginEnabled: false}},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
			members := &wecomLoginMemberService{}
			svc, tokens := newWeComLoginService(cfg, repo, &wecomLoginTenantService{}, members)

			if _, err := svc.LoginDev(ctx, "bob"); !errors.Is(err, ErrDevLoginDisabled) {
				t.Fatalf("LoginDev err = %v, want ErrDevLoginDisabled", err)
			}
			if repo.created != nil || len(members.addCalls) != 0 || tokens.createCalls != 0 {
				t.Fatalf("disabled dev login caused side effects: created=%+v addCalls=%+v tokens=%d",
					repo.created, members.addCalls, tokens.createCalls)
			}
		})
	}
}

func TestLoginDevRejectsEmptyUserID(t *testing.T) {
	ctx := context.Background()
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newDevLoginConfig(true), repo, &wecomLoginTenantService{}, members)

	if _, err := svc.LoginDev(ctx, "  "); err == nil {
		t.Fatal("LoginDev(\"  \") succeeded, want an error")
	}
	if repo.created != nil {
		t.Fatalf("empty userid created an account: %+v", repo.created)
	}
	if tokens.createCalls != 0 {
		t.Fatalf("CreateToken calls = %d, want 0", tokens.createCalls)
	}
}

func TestLoginDevRejectsDisabledAccount(t *testing.T) {
	ctx := context.Background()
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "bob", TenantID: 0, IsActive: false}}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newDevLoginConfig(true), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginDev(ctx, "bob")
	if err != nil {
		t.Fatalf("LoginDev: %v", err)
	}
	if resp.Success || resp.Message != "Account is disabled" {
		t.Fatalf("login response = %+v, want a disabled-account rejection", resp)
	}
	if resp.Token != "" || resp.RefreshToken != "" || tokens.createCalls != 0 {
		t.Fatalf("disabled account got tokens: token=%q refresh=%q calls=%d",
			resp.Token, resp.RefreshToken, tokens.createCalls)
	}
}

func TestLoginDevPromotesBootstrapSystemAdmin(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "bob")
	ctx := context.Background()
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, _ := newWeComLoginService(newDevLoginConfig(true), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginDev(ctx, "bob")
	if err != nil {
		t.Fatalf("LoginDev: %v", err)
	}
	if repo.created == nil || !repo.created.IsSystemAdmin || repo.created.TenantID != 0 {
		t.Fatalf("created user = %+v, want tenantless system admin", repo.created)
	}
	if len(members.addCalls) != 0 {
		t.Fatalf("bootstrap must not add tenant membership: %+v", members.addCalls)
	}
	if !resp.Success || resp.User == nil || !resp.User.IsSystemAdmin {
		t.Fatalf("login response = %+v, want system admin", resp)
	}
}

func TestLoginDevAdminIsNotBootstrapTarget(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "admin")
	ctx := context.Background()
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-admin", Username: "admin", TenantID: 1, IsActive: true}}
	svc, _ := newWeComLoginService(newDevLoginConfig(true), repo, &wecomLoginTenantService{}, &wecomLoginMemberService{})

	resp, err := svc.LoginDev(ctx, "admin")
	if err != nil {
		t.Fatalf("LoginDev(admin): %v", err)
	}
	if repo.existing.IsSystemAdmin {
		t.Fatal("dev login admin must not be promoted by bootstrap userid")
	}
	if !resp.Success || resp.User == nil || resp.User.IsSystemAdmin {
		t.Fatalf("login response = %+v, want non-admin admin account", resp)
	}
}
