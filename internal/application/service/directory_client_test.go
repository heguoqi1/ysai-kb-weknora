package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/config"
)

func testDirectoryConfig(baseURL string) *config.DirectoryConfig {
	return &config.DirectoryConfig{
		GatewayBaseURL:    baseURL,
		GatewayAuthToken:  "auth-token",
		GatewayAdminToken: "admin-token",
		AdminUserID:       "ZhangJin",
	}
}

func TestDirectoryClientSearchSendsAdminHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		if r.URL.Path != "/v1/admin/directory/search" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.URL.Query().Get("q") != "张" || r.URL.Query().Get("limit") != "20" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if !strings.Contains(r.URL.RawQuery, "q=%E5%BC%A0") {
			t.Errorf("q was not query-escaped: %s", r.URL.RawQuery)
		}
		if r.Header.Get("Authorization") != "Bearer auth-token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Gateway-Admin-Token") != "admin-token" {
			t.Errorf("X-Gateway-Admin-Token = %q", r.Header.Get("X-Gateway-Admin-Token"))
		}
		if r.Header.Get("X-Admin-Userid") != "ZhangJin" {
			t.Errorf("X-Admin-Userid = %q", r.Header.Get("X-Admin-Userid"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items":     []map[string]string{{"user_id": "ZhangJin", "name": "张三"}},
			"available": true,
		})
	}))
	defer srv.Close()

	c := NewDirectoryClient(testDirectoryConfig(srv.URL))
	got, err := c.Search(context.Background(), "张", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].UserID != "ZhangJin" || got[0].Name != "张三" {
		t.Fatalf("Search = %+v", got)
	}
}

func TestDirectoryClientSearchEmptyQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("blank query must not send HTTP")
	}))
	defer srv.Close()

	c := NewDirectoryClient(testDirectoryConfig(srv.URL))
	got, err := c.Search(context.Background(), "   ", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("Search = %+v, want empty slice", got)
	}
}

func TestDirectoryClientSearchUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := NewDirectoryClient(testDirectoryConfig(srv.URL))
	_, err := c.Search(context.Background(), "a", 20)
	if !errors.Is(err, ErrDirectoryUnavailable) {
		t.Fatal(err)
	}
	if err != nil && (strings.Contains(err.Error(), "auth-token") || strings.Contains(err.Error(), "admin-token")) {
		t.Fatalf("error leaked token: %v", err)
	}

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	c = NewDirectoryClient(testDirectoryConfig(closedURL))
	_, err = c.Search(context.Background(), "a", 20)
	if !errors.Is(err, ErrDirectoryUnavailable) {
		t.Fatal(err)
	}
}

func TestDirectoryClientNilConfig(t *testing.T) {
	c := NewDirectoryClient(nil)
	_, err := c.Search(context.Background(), "a", 20)
	if !errors.Is(err, ErrDirectoryUnavailable) {
		t.Fatal(err)
	}
}

func TestDirectoryClientUnconfigured(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("unconfigured client must not send HTTP")
	}))
	defer srv.Close()

	c := NewDirectoryClient(&config.DirectoryConfig{GatewayBaseURL: srv.URL})
	_, err := c.Search(context.Background(), "a", 20)
	if !errors.Is(err, ErrDirectoryUnavailable) {
		t.Fatal(err)
	}
}

func TestDirectoryClientSearchTrimsQueryAndBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/admin/directory/search" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.URL.Query().Get("q") != "张" {
			t.Errorf("q = %q", r.URL.Query().Get("q"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]string{{"user_id": "ZhangJin", "name": "张三"}},
		})
	}))
	defer srv.Close()

	c := NewDirectoryClient(testDirectoryConfig(srv.URL + "/"))
	got, err := c.Search(context.Background(), "  张  ", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].UserID != "ZhangJin" {
		t.Fatalf("Search = %+v", got)
	}
}

func TestDirectoryClientSearchLimitBounds(t *testing.T) {
	var gotLimit string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLimit = r.URL.Query().Get("limit")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
	}))
	defer srv.Close()

	c := NewDirectoryClient(testDirectoryConfig(srv.URL))
	if _, err := c.Search(context.Background(), "a", 0); err != nil {
		t.Fatal(err)
	}
	if gotLimit != "20" {
		t.Fatalf("limit 0 became %s, want 20", gotLimit)
	}
	if _, err := c.Search(context.Background(), "a", 100); err != nil {
		t.Fatal(err)
	}
	if gotLimit != "80" {
		t.Fatalf("limit 100 became %s, want 80", gotLimit)
	}
}

func TestDirectoryClientSearchDropsEmptyUserID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]string{
				{"user_id": "  ", "name": "空"},
				{"user_id": "LiSi", "name": "李四", "email": "lisi@example.com"},
			},
			"available": false,
		})
	}))
	defer srv.Close()

	c := NewDirectoryClient(testDirectoryConfig(srv.URL))
	got, err := c.Search(context.Background(), "李", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].UserID != "LiSi" || got[0].Name != "李四" {
		t.Fatalf("Search = %+v", got)
	}
}

func TestDirectoryClientSearchJSONFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not-json"))
	}))
	defer srv.Close()

	c := NewDirectoryClient(testDirectoryConfig(srv.URL))
	_, err := c.Search(context.Background(), "a", 20)
	if !errors.Is(err, ErrDirectoryUnavailable) {
		t.Fatal(err)
	}
}
