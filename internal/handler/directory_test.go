package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

type stubDirectoryClient struct {
	search      func(ctx context.Context, query string, limit int) ([]service.DirectoryMember, error)
	searchCalls int
	lastQuery   string
	lastLimit   int
}

func (s *stubDirectoryClient) Search(ctx context.Context, query string, limit int) ([]service.DirectoryMember, error) {
	s.searchCalls++
	s.lastQuery = query
	s.lastLimit = limit
	if s.search != nil {
		return s.search(ctx, query, limit)
	}
	return []service.DirectoryMember{}, nil
}

type stubDirectoryUserService struct {
	interfaces.UserService
	getByUsername func(ctx context.Context, username string) (*types.User, error)
	provision     func(ctx context.Context, userid string) (*types.User, error)
	provisioned   []string
}

func (s *stubDirectoryUserService) GetUserByUsername(ctx context.Context, username string) (*types.User, error) {
	if s.getByUsername != nil {
		return s.getByUsername(ctx, username)
	}
	return nil, repository.ErrUserNotFound
}

func (s *stubDirectoryUserService) ProvisionWeComUser(ctx context.Context, userid string) (*types.User, error) {
	s.provisioned = append(s.provisioned, userid)
	if s.provision != nil {
		return s.provision(ctx, userid)
	}
	return &types.User{ID: "u-" + userid, Username: userid}, nil
}

type stubDirectoryMemberService struct {
	interfaces.TenantMemberService
	getMembership func(ctx context.Context, userID string, tenantID uint64) (*types.TenantMember, error)
	add           func(ctx context.Context, userID string, tenantID uint64, role types.TenantRole, invitedBy *string) (*types.TenantMember, error)
	addCalls      int
	lastAddRole   types.TenantRole
	lastInvitedBy *string
	lastAddUserID string
}

func (s *stubDirectoryMemberService) GetMembership(ctx context.Context, userID string, tenantID uint64) (*types.TenantMember, error) {
	if s.getMembership != nil {
		return s.getMembership(ctx, userID, tenantID)
	}
	return nil, nil
}

func (s *stubDirectoryMemberService) AddMember(ctx context.Context, userID string, tenantID uint64, role types.TenantRole, invitedBy *string) (*types.TenantMember, error) {
	s.addCalls++
	s.lastAddUserID = userID
	s.lastAddRole = role
	s.lastInvitedBy = invitedBy
	if s.add != nil {
		return s.add(ctx, userID, tenantID, role, invitedBy)
	}
	return &types.TenantMember{UserID: userID, TenantID: tenantID, Role: role, Status: types.TenantMemberStatusActive}, nil
}

func directoryTestConfig() *config.Config {
	on := true
	return &config.Config{Tenant: &config.TenantConfig{EnableRBAC: &on}}
}

func directoryTestRouter(h *DirectoryHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.ErrorHandler())
	cfg := directoryTestConfig()
	tenantByID := r.Group("/tenants/:id", middleware.RequirePathTenantMatch(cfg))
	admin := middleware.RequireRole(types.TenantRoleAdmin, cfg)
	tenantByID.GET("/directory/search", admin, h.SearchTenantDirectory)
	tenantByID.POST("/members/from-directory", admin, h.AddMemberFromDirectory)
	return r
}

func directoryRequest(t *testing.T, r *gin.Engine, method, path string, body any, role types.TenantRole, userID string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(buf)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	ctx := req.Context()
	ctx = context.WithValue(ctx, types.UserIDContextKey, userID)
	ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(1))
	ctx = context.WithValue(ctx, types.TenantRoleContextKey, role)
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeDirectoryBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return body
}

func TestSearchTenantDirectoryRequiresQuery(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			t.Fatal("directory client must not be called when q is empty")
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, &stubDirectoryUserService{}, &stubDirectoryMemberService{})
	w := directoryRequest(t, directoryTestRouter(h), http.MethodGet, "/tenants/1/directory/search?q=", nil, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", w.Code, w.Body.String())
	}
	body := decodeDirectoryBody(t, w)
	if body["success"] != true {
		t.Fatalf("success = %v, want true", body["success"])
	}
	items, ok := body["items"].([]any)
	if !ok {
		t.Fatalf("items = %#v, want empty array", body["items"])
	}
	if len(items) != 0 {
		t.Fatalf("items = %#v, want []", items)
	}
	if dir.searchCalls != 0 {
		t.Fatalf("searchCalls = %d, want 0", dir.searchCalls)
	}
}

func TestSearchTenantDirectoryUnavailable(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			return nil, service.ErrDirectoryUnavailable
		},
	}
	h := NewDirectoryHandler(dir, &stubDirectoryUserService{}, &stubDirectoryMemberService{})
	w := directoryRequest(t, directoryTestRouter(h), http.MethodGet, "/tenants/1/directory/search?q=张三", nil, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 body=%s", w.Code, w.Body.String())
	}
	body := decodeDirectoryBody(t, w)
	if body["message"] != "directory_unavailable" {
		t.Fatalf("message = %v, want directory_unavailable", body["message"])
	}
	if bytes.Contains(w.Body.Bytes(), []byte("token")) {
		t.Fatalf("response leaked token-like text: %s", w.Body.String())
	}
}

func TestSearchTenantDirectoryMarksAlreadyMember(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(_ context.Context, query string, limit int) ([]service.DirectoryMember, error) {
			if query != "张" || limit != 20 {
				t.Fatalf("Search(%q, %d), want (张, 20)", query, limit)
			}
			return []service.DirectoryMember{
				{UserID: "ZhangJin", Name: "张三"},
				{UserID: "LiSi", Name: "李四"},
			}, nil
		},
	}
	users := &stubDirectoryUserService{
		getByUsername: func(_ context.Context, username string) (*types.User, error) {
			if username == "ZhangJin" {
				return &types.User{ID: "u-zhang", Username: "ZhangJin"}, nil
			}
			return nil, repository.ErrUserNotFound
		},
		provision: func(context.Context, string) (*types.User, error) {
			t.Fatal("search must not provision users")
			return nil, nil
		},
	}
	members := &stubDirectoryMemberService{
		getMembership: func(_ context.Context, userID string, tenantID uint64) (*types.TenantMember, error) {
			if tenantID != 1 {
				t.Fatalf("tenantID = %d, want 1", tenantID)
			}
			if userID == "u-zhang" {
				return &types.TenantMember{UserID: userID, TenantID: tenantID, Role: types.TenantRoleViewer, Status: types.TenantMemberStatusActive}, nil
			}
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, users, members)
	w := directoryRequest(t, directoryTestRouter(h), http.MethodGet, "/tenants/1/directory/search?q=张", nil, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Success bool `json:"success"`
		Items   []struct {
			UserID        string `json:"userid"`
			Name          string `json:"name"`
			AlreadyMember bool   `json:"already_member"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Success || len(resp.Items) != 2 {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Items[0].UserID != "ZhangJin" || resp.Items[0].Name != "张三" || !resp.Items[0].AlreadyMember {
		t.Fatalf("first item = %+v, want ZhangJin already_member", resp.Items[0])
	}
	if resp.Items[1].UserID != "LiSi" || resp.Items[1].Name != "李四" || resp.Items[1].AlreadyMember {
		t.Fatalf("second item = %+v, want LiSi not a member", resp.Items[1])
	}
	if len(users.provisioned) != 0 {
		t.Fatalf("provisioned = %v, want none", users.provisioned)
	}
}

func TestSearchTenantDirectoryMarksLegacyWeComMember(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(_ context.Context, query string, limit int) ([]service.DirectoryMember, error) {
			if query != "bob" || limit != 20 {
				t.Fatalf("Search(%q, %d), want (bob, 20)", query, limit)
			}
			return []service.DirectoryMember{{UserID: "bob", Name: "Bob"}}, nil
		},
	}
	users := &stubDirectoryUserService{
		getByUsername: func(_ context.Context, username string) (*types.User, error) {
			if username == "wecom_bob" {
				return &types.User{ID: "u-bob", Username: "wecom_bob"}, nil
			}
			return nil, repository.ErrUserNotFound
		},
		provision: func(context.Context, string) (*types.User, error) {
			t.Fatal("search must not provision users")
			return nil, nil
		},
	}
	members := &stubDirectoryMemberService{
		getMembership: func(_ context.Context, userID string, tenantID uint64) (*types.TenantMember, error) {
			if userID == "u-bob" && tenantID == 1 {
				return &types.TenantMember{UserID: userID, TenantID: tenantID, Role: types.TenantRoleViewer, Status: types.TenantMemberStatusActive}, nil
			}
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, users, members)
	w := directoryRequest(t, directoryTestRouter(h), http.MethodGet, "/tenants/1/directory/search?q=bob", nil, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Success bool `json:"success"`
		Items   []struct {
			UserID        string `json:"userid"`
			AlreadyMember bool   `json:"already_member"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Success || len(resp.Items) != 1 || resp.Items[0].UserID != "bob" || !resp.Items[0].AlreadyMember {
		t.Fatalf("resp = %+v, want legacy wecom_bob marked already_member", resp)
	}
}

func TestAddMemberFromDirectoryCreatesViewer(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(_ context.Context, query string, limit int) ([]service.DirectoryMember, error) {
			if query != "张" || limit != 20 {
				t.Fatalf("Search(%q, %d), want (张, 20)", query, limit)
			}
			return []service.DirectoryMember{{UserID: "ZhangJin", Name: "张三"}}, nil
		},
	}
	users := &stubDirectoryUserService{
		provision: func(_ context.Context, userid string) (*types.User, error) {
			if userid != "ZhangJin" {
				t.Fatalf("provision userid = %q, want ZhangJin", userid)
			}
			return &types.User{ID: "u-zhang", Username: "ZhangJin"}, nil
		},
	}
	members := &stubDirectoryMemberService{}
	h := NewDirectoryHandler(dir, users, members)
	w := directoryRequest(t, directoryTestRouter(h), http.MethodPost, "/tenants/1/members/from-directory", map[string]string{
		"q": "张", "userid": "ZhangJin",
	}, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want success body=%s", w.Code, w.Body.String())
	}
	if len(users.provisioned) != 1 || users.provisioned[0] != "ZhangJin" {
		t.Fatalf("provisioned = %v, want [ZhangJin]", users.provisioned)
	}
	if members.addCalls != 1 {
		t.Fatalf("AddMember calls = %d, want 1", members.addCalls)
	}
	if members.lastAddUserID != "u-zhang" || members.lastAddRole != types.TenantRoleViewer {
		t.Fatalf("AddMember user=%s role=%s, want u-zhang viewer", members.lastAddUserID, members.lastAddRole)
	}
	if members.lastInvitedBy == nil || *members.lastInvitedBy != "admin-1" {
		t.Fatalf("invitedBy = %v, want admin-1", members.lastInvitedBy)
	}
}

func TestAddMemberFromDirectoryRejectsUnknownUserID(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			return []service.DirectoryMember{{UserID: "LiSi", Name: "李四"}}, nil
		},
	}
	users := &stubDirectoryUserService{
		provision: func(context.Context, string) (*types.User, error) {
			t.Fatal("must not provision when userid is not in search results")
			return nil, nil
		},
	}
	members := &stubDirectoryMemberService{
		add: func(context.Context, string, uint64, types.TenantRole, *string) (*types.TenantMember, error) {
			t.Fatal("must not add a member when userid is not in search results")
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, users, members)
	w := directoryRequest(t, directoryTestRouter(h), http.MethodPost, "/tenants/1/members/from-directory", map[string]string{
		"q": "张", "userid": "ZhangJin",
	}, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
	body := decodeDirectoryBody(t, w)
	if body["message"] != "directory_user_not_in_result" {
		t.Fatalf("message = %v, want directory_user_not_in_result", body["message"])
	}
	if len(users.provisioned) != 0 || members.addCalls != 0 {
		t.Fatalf("provisioned=%v addCalls=%d, want none", users.provisioned, members.addCalls)
	}
}

func TestAddMemberFromDirectoryRejectsCaseMismatch(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			return []service.DirectoryMember{{UserID: "ZhangJin", Name: "张三"}}, nil
		},
	}
	users := &stubDirectoryUserService{
		provision: func(context.Context, string) (*types.User, error) {
			t.Fatal("case-mismatched userid must not provision")
			return nil, nil
		},
	}
	members := &stubDirectoryMemberService{}
	h := NewDirectoryHandler(dir, users, members)
	w := directoryRequest(t, directoryTestRouter(h), http.MethodPost, "/tenants/1/members/from-directory", map[string]string{
		"q": "张", "userid": "zhangjin",
	}, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", w.Code, w.Body.String())
	}
	body := decodeDirectoryBody(t, w)
	if body["message"] != "directory_user_not_in_result" {
		t.Fatalf("message = %v, want directory_user_not_in_result", body["message"])
	}
}

func TestAddMemberFromDirectoryAlreadyMember(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			return []service.DirectoryMember{{UserID: "ZhangJin", Name: "张三"}}, nil
		},
	}
	users := &stubDirectoryUserService{
		provision: func(context.Context, string) (*types.User, error) {
			return &types.User{ID: "u-zhang", Username: "ZhangJin"}, nil
		},
	}
	members := &stubDirectoryMemberService{
		getMembership: func(context.Context, string, uint64) (*types.TenantMember, error) {
			return &types.TenantMember{UserID: "u-zhang", TenantID: 1, Role: types.TenantRoleAdmin, Status: types.TenantMemberStatusActive}, nil
		},
		add: func(context.Context, string, uint64, types.TenantRole, *string) (*types.TenantMember, error) {
			t.Fatal("already_member must not change role via AddMember")
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, users, members)
	w := directoryRequest(t, directoryTestRouter(h), http.MethodPost, "/tenants/1/members/from-directory", map[string]string{
		"q": "张", "userid": "ZhangJin",
	}, types.TenantRoleOwner, "owner-1")
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 body=%s", w.Code, w.Body.String())
	}
	body := decodeDirectoryBody(t, w)
	if body["message"] != "already_member" {
		t.Fatalf("message = %v, want already_member", body["message"])
	}
	if members.addCalls != 0 {
		t.Fatalf("AddMember calls = %d, want 0", members.addCalls)
	}
}

func TestAddMemberFromDirectoryRejectsBlankFields(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			t.Fatal("blank q/userid must not search")
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, &stubDirectoryUserService{}, &stubDirectoryMemberService{})
	r := directoryTestRouter(h)
	for _, body := range []map[string]string{
		{"q": "  ", "userid": "ZhangJin"},
		{"q": "张", "userid": "  "},
		{"q": "", "userid": ""},
	} {
		w := directoryRequest(t, r, http.MethodPost, "/tenants/1/members/from-directory", body, types.TenantRoleAdmin, "admin-1")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body=%v status=%d, want 400 resp=%s", body, w.Code, w.Body.String())
		}
		got := decodeDirectoryBody(t, w)
		if got["message"] != "invalid_request" {
			t.Fatalf("body=%v message=%v, want invalid_request", body, got["message"])
		}
	}
}

func TestAddMemberFromDirectoryUnavailable(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			return nil, service.ErrDirectoryUnavailable
		},
	}
	users := &stubDirectoryUserService{
		provision: func(context.Context, string) (*types.User, error) {
			t.Fatal("directory failure must not provision")
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, users, &stubDirectoryMemberService{})
	w := directoryRequest(t, directoryTestRouter(h), http.MethodPost, "/tenants/1/members/from-directory", map[string]string{
		"q": "张", "userid": "ZhangJin",
	}, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 body=%s", w.Code, w.Body.String())
	}
	body := decodeDirectoryBody(t, w)
	if body["message"] != "directory_unavailable" {
		t.Fatalf("message = %v, want directory_unavailable", body["message"])
	}
}

func TestAddMemberFromDirectoryAddFailureKeepsUser(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			return []service.DirectoryMember{{UserID: "ZhangJin", Name: "张三"}}, nil
		},
	}
	users := &stubDirectoryUserService{
		provision: func(context.Context, string) (*types.User, error) {
			return &types.User{ID: "u-new", Username: "ZhangJin"}, nil
		},
	}
	members := &stubDirectoryMemberService{
		add: func(context.Context, string, uint64, types.TenantRole, *string) (*types.TenantMember, error) {
			return nil, errors.New("insert failed")
		},
	}
	h := NewDirectoryHandler(dir, users, members)
	w := directoryRequest(t, directoryTestRouter(h), http.MethodPost, "/tenants/1/members/from-directory", map[string]string{
		"q": "张", "userid": "ZhangJin",
	}, types.TenantRoleAdmin, "admin-1")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 body=%s", w.Code, w.Body.String())
	}
	if len(users.provisioned) != 1 {
		t.Fatalf("provisioned = %v, want the created user kept", users.provisioned)
	}
}

func TestDirectoryRoutesRejectViewerAndContributor(t *testing.T) {
	dir := &stubDirectoryClient{
		search: func(context.Context, string, int) ([]service.DirectoryMember, error) {
			t.Fatal("forbidden callers must not reach directory search")
			return nil, nil
		},
	}
	h := NewDirectoryHandler(dir, &stubDirectoryUserService{}, &stubDirectoryMemberService{})
	r := directoryTestRouter(h)
	for _, role := range []types.TenantRole{types.TenantRoleViewer, types.TenantRoleContributor} {
		search := directoryRequest(t, r, http.MethodGet, "/tenants/1/directory/search?q=张", nil, role, "u-"+string(role))
		if search.Code != http.StatusForbidden {
			t.Fatalf("%s search status = %d, want 403 body=%s", role, search.Code, search.Body.String())
		}
		add := directoryRequest(t, r, http.MethodPost, "/tenants/1/members/from-directory", map[string]string{
			"q": "张", "userid": "ZhangJin",
		}, role, "u-"+string(role))
		if add.Code != http.StatusForbidden {
			t.Fatalf("%s add status = %d, want 403 body=%s", role, add.Code, add.Body.String())
		}
	}
	if dir.searchCalls != 0 {
		t.Fatalf("searchCalls = %d, want 0", dir.searchCalls)
	}
}
