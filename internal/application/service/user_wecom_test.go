package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// wecomLoginUserRepo records the account WeCom login creates and answers
// the email lookup from a preset row (or a "not found" error).
type wecomLoginUserRepo struct {
	interfaces.UserRepository
	existing *types.User
	getErr   error
	created  *types.User
	updates  int
}

func (r *wecomLoginUserRepo) GetUserByEmail(context.Context, string) (*types.User, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.existing, nil
}

func (r *wecomLoginUserRepo) CreateUser(_ context.Context, user *types.User) error {
	created := *user
	r.created = &created
	return nil
}

func (r *wecomLoginUserRepo) UpdateUser(context.Context, *types.User) error {
	r.updates++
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
	tenants *wecomLoginTenantService,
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

func TestLoginWithWeComCreatesAdminMember(t *testing.T) {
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
	if created.Username != "wecom_Alice" {
		t.Fatalf("username = %q, want wecom_Alice", created.Username)
	}
	if created.Email != "Alice@wecom.local" {
		t.Fatalf("email = %q, want Alice@wecom.local", created.Email)
	}
	if created.TenantID != 10000 || !created.IsActive {
		t.Fatalf("created user tenant=%d active=%v, want tenant 10000 and active", created.TenantID, created.IsActive)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("created user timestamps not set: %+v", created)
	}
	if cost, err := bcrypt.Cost([]byte(created.PasswordHash)); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("password hash cost = %d, err = %v, want bcrypt default cost", cost, err)
	}

	if len(members.addCalls) != 1 {
		t.Fatalf("AddMember calls = %d, want 1", len(members.addCalls))
	}
	call := members.addCalls[0]
	if call.userID != created.ID || call.tenantID != 10000 || call.role != types.TenantRoleAdmin || call.invitedBy != nil {
		t.Fatalf("AddMember call = %+v, want {%s 10000 admin nil}", call, created.ID)
	}

	if !resp.Success {
		t.Fatalf("login response = %+v, want success", resp)
	}
	if resp.User == nil || resp.User.ID != created.ID {
		t.Fatalf("response user = %+v, want created user %s", resp.User, created.ID)
	}
	if resp.ActiveTenant == nil || resp.ActiveTenant.ID != 10000 {
		t.Fatalf("active tenant = %+v, want tenant 10000", resp.ActiveTenant)
	}
	if len(resp.Memberships) != 1 || resp.Memberships[0].TenantID != 10000 ||
		resp.Memberships[0].Role != types.TenantRoleAdmin {
		t.Fatalf("memberships = %+v, want one admin row for tenant 10000", resp.Memberships)
	}
	if resp.Token == "" || resp.RefreshToken == "" {
		t.Fatalf("token pair missing: token=%q refresh=%q", resp.Token, resp.RefreshToken)
	}
	if tokens.createCalls != 2 {
		t.Fatalf("CreateToken calls = %d, want 2", tokens.createCalls)
	}
}

func TestLoginWithWeComReusesExistingUser(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "wecom_Alice", Email: "Alice@wecom.local", TenantID: 10000, IsActive: true,
	}}
	members := &wecomLoginMemberService{members: []*types.TenantMember{{
		UserID: "u-1", TenantID: 10000, Role: types.TenantRoleAdmin, Status: types.TenantMemberStatusActive,
	}}}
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

func TestLoginWithWeComRejectsNonAdmin(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "bob")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	_, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if !errors.Is(err, ErrWeComNotAdmin) {
		t.Fatalf("LoginWithWeCom(bob) err = %v, want ErrWeComNotAdmin", err)
	}
	if repo.created != nil || len(members.addCalls) != 0 || tokens.createCalls != 0 {
		t.Fatalf("non-admin caused side effects: created=%+v addCalls=%+v tokens=%d",
			repo.created, members.addCalls, tokens.createCalls)
	}
}

func TestLoginWithWeComStateIsSingleUse(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "wecom_Alice", Email: "Alice@wecom.local", TenantID: 10000, IsActive: true,
	}}
	members := &wecomLoginMemberService{members: []*types.TenantMember{{
		UserID: "u-1", TenantID: 10000, Role: types.TenantRoleAdmin, Status: types.TenantMemberStatusActive,
	}}}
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

func TestLoginWithWeComRejectsMissingTenant(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{}
	tenants := &wecomLoginTenantService{err: errors.New("record not found")}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, tenants, members)

	_, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if err == nil {
		t.Fatal("LoginWithWeCom with a missing tenant must fail")
	}
	if repo.created != nil || len(members.addCalls) != 0 || tokens.createCalls != 0 {
		t.Fatalf("missing tenant caused side effects: created=%+v addCalls=%+v tokens=%d",
			repo.created, members.addCalls, tokens.createCalls)
	}
	if strings.Contains(err.Error(), wecomLoginTestSecret) {
		t.Fatalf("error leaks the corp secret: %v", err)
	}
}

func TestLoginWithWeComMembershipWriteErrors(t *testing.T) {
	ctx := context.Background()
	newService := func(addErr error) (interfaces.UserService, *wecomLoginUserRepo, *stubAuthTokenRepo) {
		repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
		svc, tokens := newWeComLoginService(
			newWeComLoginConfig(newWeComLoginTestServer(t, "Alice").URL),
			repo,
			&wecomLoginTenantService{},
			&wecomLoginMemberService{addErr: addErr},
		)
		return svc, repo, tokens
	}

	t.Run("already exists is tolerated", func(t *testing.T) {
		svc, repo, _ := newService(ErrMembershipAlreadyExists)
		resp, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
		if err != nil {
			t.Fatalf("LoginWithWeCom: %v", err)
		}
		if repo.created == nil || !resp.Success || resp.ActiveTenant == nil || resp.ActiveTenant.ID != 10000 {
			t.Fatalf("login after a lost membership race = %+v (created %+v)", resp, repo.created)
		}
	})

	t.Run("other errors fail the login", func(t *testing.T) {
		svc, repo, tokens := newService(errors.New("db unavailable"))
		if _, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr")); err == nil {
			t.Fatal("LoginWithWeCom must fail when the membership cannot be written")
		}
		if tokens.createCalls != 0 {
			t.Fatalf("tokens were minted after a failed membership write: %d", tokens.createCalls)
		}
		if repo.created == nil {
			t.Fatal("expected the user row to have been created before the membership write")
		}
	})
}

func TestLoginWithWeComRejectsForeignAccount(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	// An account somebody else registered under the WeCom login address.
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-9", Username: "alice", Email: "Alice@wecom.local", TenantID: 777, IsActive: true,
	}}
	members := &wecomLoginMemberService{}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	_, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr"))
	if !errors.Is(err, ErrWeComAccountConflict) {
		t.Fatalf("LoginWithWeCom(foreign account) err = %v, want ErrWeComAccountConflict", err)
	}
	if repo.created != nil || len(members.addCalls) != 0 || tokens.createCalls != 0 {
		t.Fatalf("foreign account caused side effects: created=%+v addCalls=%+v tokens=%d",
			repo.created, members.addCalls, tokens.createCalls)
	}
}

func TestLoginWithWeComRepairsMissingMembership(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{getErr: apprepo.ErrUserNotFound}
	members := &wecomLoginMemberService{addErr: errors.New("db unavailable")}
	svc, tokens := newWeComLoginService(newWeComLoginConfig(srv.URL), repo, &wecomLoginTenantService{}, members)

	// First login: the account is created, the membership write fails.
	if _, err := svc.LoginWithWeCom(ctx, "code-1", issueWeComState(t, svc, "qr")); err == nil {
		t.Fatal("first LoginWithWeCom must fail when the membership cannot be written")
	}
	if repo.created == nil {
		t.Fatal("expected the first login to have created the user row")
	}
	if len(members.members) != 0 || tokens.createCalls != 0 {
		t.Fatalf("first login left memberships=%+v tokens=%d", members.members, tokens.createCalls)
	}

	// Second login: the account WeCom login created is reused and the
	// missing admin membership is written, so the admin is not locked out.
	repo.existing, repo.getErr = repo.created, nil
	members.addErr = nil
	resp, err := svc.LoginWithWeCom(ctx, "code-2", issueWeComState(t, svc, "qr"))
	if err != nil {
		t.Fatalf("second LoginWithWeCom: %v", err)
	}
	if len(members.addCalls) != 2 {
		t.Fatalf("AddMember calls = %d, want 2 (failed first login, repaired second)", len(members.addCalls))
	}
	repair := members.addCalls[1]
	if repair.userID != repo.created.ID || repair.tenantID != 10000 ||
		repair.role != types.TenantRoleAdmin || repair.invitedBy != nil {
		t.Fatalf("repair AddMember call = %+v, want {%s 10000 admin nil}", repair, repo.created.ID)
	}
	if !resp.Success || resp.User == nil || resp.User.ID != repo.created.ID {
		t.Fatalf("login response = %+v, want success for %s", resp, repo.created.ID)
	}
	if resp.ActiveTenant == nil || resp.ActiveTenant.ID != 10000 {
		t.Fatalf("active tenant = %+v, want tenant 10000", resp.ActiveTenant)
	}
	if resp.Token == "" || resp.RefreshToken == "" {
		t.Fatalf("token pair missing: token=%q refresh=%q", resp.Token, resp.RefreshToken)
	}
	if len(resp.Memberships) != 1 || resp.Memberships[0].TenantID != 10000 ||
		resp.Memberships[0].Role != types.TenantRoleAdmin {
		t.Fatalf("memberships = %+v, want one admin row for tenant 10000", resp.Memberships)
	}
}

func TestLoginWithWeComDisabledAccount(t *testing.T) {
	ctx := context.Background()
	srv := newWeComLoginTestServer(t, "Alice")
	repo := &wecomLoginUserRepo{existing: &types.User{
		ID: "u-1", Username: "wecom_Alice", Email: "Alice@wecom.local", TenantID: 10000, IsActive: false,
	}}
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
