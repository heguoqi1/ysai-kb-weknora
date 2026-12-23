package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// wecomLoginUserRepo records the account WeCom login creates and answers
// username lookups from a preset row (or a "not found" error).
type wecomLoginUserRepo struct {
	interfaces.UserRepository
	existing         *types.User
	getErr           error
	created          *types.User
	createErr        error
	createWinner     *types.User
	updates          int
	updateErr        error
	systemAdminCount int64
	listAdminErr     error
}

func (r *wecomLoginUserRepo) GetUserByUsername(_ context.Context, username string) (*types.User, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	if r.existing == nil || r.existing.Username != username {
		return nil, apprepo.ErrUserNotFound
	}
	return r.existing, nil
}

func (r *wecomLoginUserRepo) CreateUser(_ context.Context, user *types.User) error {
	created := *user
	r.created = &created
	if r.createErr != nil {
		if r.createWinner != nil {
			r.existing = r.createWinner
			r.getErr = nil
		}
		return r.createErr
	}
	return nil
}

func (r *wecomLoginUserRepo) ListSystemAdmins(context.Context, int, int) ([]*types.User, int64, error) {
	if r.listAdminErr != nil {
		return nil, 0, r.listAdminErr
	}
	return nil, r.systemAdminCount, nil
}

func (r *wecomLoginUserRepo) UpdateUser(_ context.Context, user *types.User) error {
	r.updates++
	if r.updateErr != nil {
		return r.updateErr
	}
	if r.existing != nil && user != nil {
		r.existing.Username = user.Username
		r.existing.IsSystemAdmin = user.IsSystemAdmin
	}
	if r.created != nil && user != nil && r.created.ID == user.ID {
		r.created.IsSystemAdmin = user.IsSystemAdmin
		r.created.Username = user.Username
	}
	return nil
}

// wecomLoginTenantService answers tenant lookups, or fails them all when
// err is set (a misconfigured tenant id).
type wecomLoginTenantService struct {
	interfaces.TenantService
	err error
}

func (s *wecomLoginTenantService) GetTenantByID(_ context.Context, id uint64) (*types.Tenant, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &types.Tenant{ID: id, Name: "Workspace"}, nil
}

func (s *wecomLoginTenantService) GetTenantsByIDs(
	ctx context.Context, ids []uint64,
) (map[uint64]*types.Tenant, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := make(map[uint64]*types.Tenant, len(ids))
	for _, id := range ids {
		out[id] = &types.Tenant{ID: id, Name: "Workspace"}
	}
	return out, nil
}

type wecomAddMemberCall struct {
	userID    string
	tenantID  uint64
	role      types.TenantRole
	invitedBy *string
}

// wecomLoginMemberService records AddMember calls and keeps the rows it
// inserted so the membership lookups that follow see them.
type wecomLoginMemberService struct {
	interfaces.TenantMemberService
	members  []*types.TenantMember
	addCalls []wecomAddMemberCall
	addErr   error
}

func (s *wecomLoginMemberService) AddMember(
	_ context.Context, userID string, tenantID uint64, role types.TenantRole, invitedBy *string,
) (*types.TenantMember, error) {
	s.addCalls = append(s.addCalls, wecomAddMemberCall{
		userID: userID, tenantID: tenantID, role: role, invitedBy: invitedBy,
	})
	member := &types.TenantMember{
		UserID: userID, TenantID: tenantID, Role: role, Status: types.TenantMemberStatusActive,
	}
	if s.addErr != nil {
		if errors.Is(s.addErr, ErrMembershipAlreadyExists) {
			// Stand in for the row a concurrent login already inserted.
			s.members = append(s.members, member)
		}
		return nil, s.addErr
	}
	s.members = append(s.members, member)
	return member, nil
}

func (s *wecomLoginMemberService) ListByUser(context.Context, string) ([]*types.TenantMember, error) {
	return s.members, nil
}

func (s *wecomLoginMemberService) GetMembership(
	_ context.Context, userID string, tenantID uint64,
) (*types.TenantMember, error) {
	for _, member := range s.members {
		if member != nil && member.UserID == userID && member.TenantID == tenantID {
			return member, nil
		}
	}
	return nil, nil
}

// newWeComLoginTestServer stands in for the WeCom API and answers every
// getuserinfo call with the given userid.
func newWeComLoginTestServer(t *testing.T, userid string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errcode": 0, "access_token": "tok", "expires_in": 7200,
			})
		case "/cgi-bin/auth/getuserinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "UserId": userid})
		default:
			t.Errorf("unexpected WeCom path %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

const wecomLoginTestSecret = "topsecret-corp-secret"

func newWeComLoginConfig(apiBaseURL string) *config.Config {
	return &config.Config{WeComAuth: &config.WeComAuthConfig{
		Enable:       true,
		CorpID:       "ww1",
		AgentID:      "1000002",
		Secret:       wecomLoginTestSecret,
		RedirectURI:  "https://kb.example.com/login",
		APIBaseURL:   apiBaseURL,
		TenantID:     10000,
		AdminUserIDs: []string{"alice"},
	}}
}

func newWeComLoginService(
	cfg *config.Config,
	repo *wecomLoginUserRepo,
	tenants interfaces.TenantService,
	members *wecomLoginMemberService,
) (interfaces.UserService, *stubAuthTokenRepo) {
	tokens := &stubAuthTokenRepo{tokens: map[string]*types.AuthToken{}}
	return NewUserService(cfg, repo, tokens, tenants, members, nil), tokens
}

// issueWeComState asks the service for a login URL and returns its state.
func issueWeComState(t *testing.T, svc interfaces.UserService, mode string) string {
	t.Helper()
	urlResp, err := svc.GetWeComLoginURL(context.Background(), mode)
	if err != nil {
		t.Fatalf("GetWeComLoginURL(%q): %v", mode, err)
	}
	if !urlResp.Success || urlResp.State == "" || urlResp.LoginURL == "" || urlResp.Mode != mode {
		t.Fatalf("GetWeComLoginURL(%q) = %+v", mode, urlResp)
	}
	return urlResp.State
}

func TestLoginWithWeComCreatesTenantlessUser(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}

	if repo.created == nil {
		t.Fatal("no user was created")
	}
	created := repo.created
	if created.ID == "" {
		t.Fatal("created user has no id")
	}
	if created.Username != "Alice" {
		t.Fatalf("username = %q, want Alice", created.Username)
	}
	if created.TenantID != 0 || !created.IsActive {
		t.Fatalf("created user tenant=%d active=%v, want tenant 0 and active", created.TenantID, created.IsActive)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("created user timestamps not set: %+v", created)
	}

	if len(members.addCalls) != 0 {
		t.Fatalf("AddMember calls = %+v, want none for a tenantless WeCom login", members.addCalls)
	}

	if !resp.Success {
		t.Fatalf("login response = %+v, want success", resp)
	}
	if resp.User == nil || resp.User.ID != created.ID {
		t.Fatalf("response user = %+v, want created user %s", resp.User, created.ID)
	}
	if resp.ActiveTenant != nil {
		t.Fatalf("active tenant = %+v, want none for a tenantless user", resp.ActiveTenant)
	}
	if len(resp.Memberships) != 0 {
		t.Fatalf("memberships = %+v, want none", resp.Memberships)
	}
	if resp.Token == "" || resp.RefreshToken == "" {
		t.Fatalf("token pair missing: token=%q refresh=%q", resp.Token, resp.RefreshToken)
	}
	if tokens.createCalls != 2 {
		t.Fatalf("CreateToken calls = %d, want 2", tokens.createCalls)
	}
}

func TestLoginWithWeComRejectsReservedAdmin(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "admin")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-admin", Username: "admin", TenantID: 10000, IsActive: true}}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if !errors.Is(err, ErrWeComAccountConflict) {
		t.Fatalf("LoginWithWeCom error = %v, want ErrWeComAccountConflict", err)
	}
	if resp != nil {
		t.Fatalf("login response = %+v, want none", resp)
	}
	if repo.created != nil || repo.updates != 0 {
		t.Fatalf("reserved admin was mutated: created=%+v updates=%d", repo.created, repo.updates)
	}
	if tokens.createCalls != 0 {
		t.Fatalf("CreateToken calls = %d, want 0", tokens.createCalls)
	}
}

func TestLoginWithWeComReusesUserAfterUsernameConflict(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	winner := &types.User{ID: "u-winner", Username: "Alice", TenantID: 0, IsActive: true}
	repo := &wecomLoginUserRepo{
		getErr:       apprepo.ErrUserNotFound,
		createErr:    errors.New("UNIQUE constraint failed: users.username"),
		createWinner: winner,
	}
	members := &wecomLoginMemberService{}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if !resp.Success || resp.User == nil || resp.User.ID != "u-winner" {
		t.Fatalf("login response = %+v, want existing winner u-winner", resp)
	}
}

func TestLoginWithWeComReusesExistingUser(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "Alice", TenantID: 0, IsActive: true}}
	members := &wecomLoginMemberService{}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if repo.created != nil {
		t.Fatalf("existing user was created again: %+v", repo.created)
	}
	if len(members.addCalls) != 0 {
		t.Fatalf("AddMember calls = %+v, want none for an existing user", members.addCalls)
	}
	if !resp.Success || resp.User == nil || resp.User.ID != "u-1" || resp.Token == "" {
		t.Fatalf("login response = %+v, want success for u-1", resp)
	}
}

func TestLoginWithWeComAllowsNonAdmin(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "bob")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom(bob): %v", err)
	}
	if repo.created == nil || repo.created.Username != "bob" || repo.created.TenantID != 0 {
		t.Fatalf("non-admin was not provisioned as a tenantless user: %+v", repo.created)
	}
	if len(members.addCalls) != 0 {
		t.Fatalf("non-admin was added to a tenant: %+v", members.addCalls)
	}
	if !resp.Success || resp.Token == "" || tokens.createCalls != 2 {
		t.Fatalf("login response = %+v, want success with tokens", resp)
	}
}

func TestLoginWithWeComRenamesLegacyUsername(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "wecom_Alice", TenantID: 0, IsActive: true}}
	members := &wecomLoginMemberService{}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if repo.created != nil {
		t.Fatalf("legacy user was created again: %+v", repo.created)
	}
	if repo.updates < 1 {
		t.Fatalf("updates = %d, want at least 1 to rename wecom_Alice", repo.updates)
	}
	if repo.existing.Username != "Alice" {
		t.Fatalf("username = %q, want Alice", repo.existing.Username)
	}
	if !resp.Success || resp.User == nil || resp.User.ID != "u-1" || resp.User.Username != "Alice" || resp.Token == "" {
		t.Fatalf("login response = %+v, want success for renamed u-1", resp)
	}
}

func TestLoginWithWeComStateIsSingleUse(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "Alice", TenantID: 0, IsActive: true}}
	members := &wecomLoginMemberService{}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	state := issueWeComState(t, svc, "qr")
	if _, err := svc.LoginWithWeCom(ctx, "code-1", state); err != nil {
		t.Fatalf("first LoginWithWeCom: %v", err)
	}
	if _, err := svc.LoginWithWeCom(ctx, "code-2", state); !errors.Is(err, ErrWeComInvalidState) {
		t.Fatalf("replayed state err = %v, want ErrWeComInvalidState", err)
	}
	if _, err := svc.LoginWithWeCom(ctx, "code-3", "never-issued"); !errors.Is(err, ErrWeComInvalidState) {
		t.Fatalf("unknown state err = %v, want ErrWeComInvalidState", err)
	}
	if _, err := svc.LoginWithWeCom(ctx, "code-4", "  "); !errors.Is(err, ErrWeComInvalidState) {
		t.Fatalf("blank state err = %v, want ErrWeComInvalidState", err)
	}

	// A malformed callback must not burn a state the member still needs.
	unburned := issueWeComState(t, svc, "qr")
	if _, err := svc.LoginWithWeCom(ctx, "   ", unburned); !errors.Is(err, ErrWeComInvalidState) {
		t.Fatalf("blank code err = %v, want ErrWeComInvalidState", err)
	}
	if _, err := svc.LoginWithWeCom(ctx, "code-5", unburned); err != nil {
		t.Fatalf("a blank code consumed the state: %v", err)
	}
}

func TestLoginWithWeComDisabled(t *testing.T) {
	cases := map[string]*config.Config{
		"nil config":     nil,
		"nil wecom_auth": {},
		"enable false":   {WeComAuth: &config.WeComAuthConfig{Enable: false, AdminUserIDs: []string{"alice"}}},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
			members := &wecomLoginMemberService{}
			svc, tokens := newWeComLoginService(cfg, repo, &wecomLoginTenantService{}, members)

			if _, err := svc.GetWeComLoginURL(ctx, "qr"); !errors.Is(err, ErrWeComDisabled) {
				t.Fatalf("GetWeComLoginURL err = %v, want ErrWeComDisabled", err)
			}
			if _, err := svc.LoginWithWeCom(ctx, "code-1", "state-1"); !errors.Is(err, ErrWeComDisabled) {
				t.Fatalf("LoginWithWeCom err = %v, want ErrWeComDisabled", err)
			}
			if repo.created != nil || len(members.addCalls) != 0 || tokens.createCalls != 0 {
				t.Fatalf("disabled login caused side effects: created=%+v addCalls=%+v tokens=%d",
					repo.created, members.addCalls, tokens.createCalls)
			}
		})
	}
}

func TestLoginWithWeComNilTenantServiceLogsInTenantlessUser(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "Alice", TenantID: 0, IsActive: true}}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, nil, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom with a nil tenant service: %v", err)
	}
	if repo.created != nil || len(members.addCalls) != 0 {
		t.Fatalf("nil tenant service caused side effects: created=%+v addCalls=%+v",
			repo.created, members.addCalls)
	}
	if !resp.Success || resp.User == nil || resp.User.ID != "u-1" || resp.Token == "" {
		t.Fatalf("login response = %+v, want success for tenantless u-1", resp)
	}
	if resp.ActiveTenant != nil {
		t.Fatalf("active tenant = %+v, want none", resp.ActiveTenant)
	}
	if tokens.createCalls != 2 {
		t.Fatalf("CreateToken calls = %d, want 2", tokens.createCalls)
	}
	if strings.Contains(resp.Message, wecomLoginTestSecret) {
		t.Fatalf("response leaks the corp secret: %v", resp.Message)
	}
}

func TestLoginWithWeComDoesNotWriteMembership(t *testing.T) {
	ctx := context.Background()
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{addErr: errors.New("db unavailable")}
	svc, tokens := newWeComLoginService(
		newWeComLoginConfig(newWeComLoginTestServer(t, "Alice").URL),
		repo,
		&wecomLoginTenantService{},
		members,
	)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if repo.created == nil || repo.created.TenantID != 0 {
		t.Fatalf("created user = %+v, want a tenantless account", repo.created)
	}
	if len(members.addCalls) != 0 {
		t.Fatalf("AddMember calls = %+v, want none", members.addCalls)
	}
	if !resp.Success || resp.Token == "" || tokens.createCalls != 2 {
		t.Fatalf("login response = %+v, want success without membership writes", resp)
	}
}

func TestLoginWithWeComDisabledAccount(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "Alice", TenantID: 0, IsActive: false}}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if resp.Success || resp.Message != "Account is disabled" {
		t.Fatalf("login response = %+v, want a disabled-account rejection", resp)
	}
	if resp.Token != "" || resp.RefreshToken != "" || tokens.createCalls != 0 {
		t.Fatalf("disabled account got tokens: token=%q refresh=%q calls=%d",
			resp.Token, resp.RefreshToken, tokens.createCalls)
	}
	if len(members.addCalls) != 0 {
		t.Fatalf("disabled account got a membership written: %+v", members.addCalls)
	}
}

func TestGetWeComLoginURL(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	svc, _ := newWeComLoginService(
		newWeComLoginConfig(srv.URL),
		&wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound},
		&wecomLoginTenantService{},
		&wecomLoginMemberService{},
	)

	qr, err := svc.GetWeComLoginURL(ctx, "qr")
	if err != nil {
		t.Fatalf("GetWeComLoginURL(qr): %v", err)
	}
	if !strings.HasPrefix(qr.LoginURL, "https://login.work.weixin.qq.com/wwlogin/sso/login?") ||
		!strings.Contains(qr.LoginURL, "state="+qr.State) {
		t.Fatalf("qr login url = %q (state %q)", qr.LoginURL, qr.State)
	}

	oauth, err := svc.GetWeComLoginURL(ctx, "oauth")
	if err != nil {
		t.Fatalf("GetWeComLoginURL(oauth): %v", err)
	}
	if !strings.HasPrefix(oauth.LoginURL, "https://open.weixin.qq.com/connect/oauth2/authorize?") ||
		!strings.Contains(oauth.LoginURL, "state="+oauth.State) || oauth.State == qr.State {
		t.Fatalf("oauth login url = %q (state %q, qr state %q)", oauth.LoginURL, oauth.State, qr.State)
	}

	if _, err := svc.GetWeComLoginURL(ctx, "sms"); err == nil {
		t.Fatal("GetWeComLoginURL must reject an unknown mode")
	}
	for _, resp := range []*types.WeComLoginURLResponse{qr, oauth} {
		if strings.Contains(resp.LoginURL, wecomLoginTestSecret) {
			t.Fatalf("login url leaks the corp secret: %q", resp.LoginURL)
		}
	}
}

func TestLoginWithWeComPromotesBootstrapSystemAdmin(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "Alice")
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if repo.created == nil || !repo.created.IsSystemAdmin {
		t.Fatalf("created user = %+v, want system admin", repo.created)
	}
	if repo.created.TenantID != 0 {
		t.Fatalf("promoted user tenant=%d, want 0", repo.created.TenantID)
	}
	if len(members.addCalls) != 0 {
		t.Fatalf("bootstrap must not add tenant membership: %+v", members.addCalls)
	}
	if !resp.Success || resp.User == nil || !resp.User.IsSystemAdmin || resp.ActiveTenant != nil {
		t.Fatalf("login response = %+v, want tenantless system admin", resp)
	}
}

func TestLoginWithWeComDoesNotPromoteWhenCaseDiffers(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "Alice")
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, &wecomLoginMemberService{})

	if _, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr")); err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if repo.created == nil || repo.created.IsSystemAdmin {
		t.Fatalf("created user = %+v, want not system admin", repo.created)
	}
}

func TestLoginWithWeComDoesNotPromoteWhenAdminExists(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "Alice")
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound, systemAdminCount: 1}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, &wecomLoginMemberService{})

	if _, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr")); err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if repo.created == nil || repo.created.IsSystemAdmin {
		t.Fatalf("created user = %+v, want not system admin", repo.created)
	}
}

func TestLoginWithWeComIgnoresOldBootstrapEmailEnv(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "")
	t.Setenv(BootstrapSystemAdminEmailEnv, "Alice")
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	svc, _ := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, &wecomLoginMemberService{})

	if _, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr")); err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if repo.created == nil || repo.created.IsSystemAdmin {
		t.Fatalf("created user = %+v, want not system admin", repo.created)
	}
}

func TestLoginWithWeComPromotionFailureStillLogsIn(t *testing.T) {
	t.Setenv(BootstrapSystemAdminUserIDEnv, "Alice")
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound, updateErr: errors.New("db unavailable")}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, &wecomLoginMemberService{})

	resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("LoginWithWeCom: %v", err)
	}
	if !resp.Success || resp.Token == "" || tokens.createCalls != 2 {
		t.Fatalf("login response = %+v, want success after promotion write failure", resp)
	}
	if resp.User != nil && resp.User.IsSystemAdmin {
		t.Fatal("failed promotion must not leave IsSystemAdmin true in the login response")
	}
}
