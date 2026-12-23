package middleware

import "testing"

// TestWeComRoutesArePublic: the login page is reached before anyone has a
// token, so the three WeCom routes bypass the global Auth middleware. The
// match is exact on path and method, like every other noAuthAPI entry.
func TestWeComRoutesArePublic(t *testing.T) {
	cases := []struct {
		path, method string
		want         bool
	}{
		{"/api/v1/auth/wecom/config", "GET", true},
		{"/api/v1/auth/wecom/login-url", "GET", true},
		{"/api/v1/auth/wecom/callback", "POST", true},
		{"/api/v1/auth/dev-login", "POST", true},
		{"/api/v1/auth/wecom/config", "POST", false},
		{"/api/v1/auth/wecom/callback", "GET", false},
		{"/api/v1/auth/wecom/login-url", "POST", false},
		{"/api/v1/auth/dev-login", "GET", false},
		{"/api/v1/auth/wecom", "GET", false},
		{"/api/v1/auth/wecom/config/extra", "GET", false},
	}
	for _, tc := range cases {
		if got := isNoAuthAPI(tc.path, tc.method); got != tc.want {
			t.Errorf("%s %s: got %v want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
