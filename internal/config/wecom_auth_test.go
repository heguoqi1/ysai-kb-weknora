package config

import "testing"

func TestApplyWeComAuthEnvOverrides(t *testing.T) {
	t.Setenv("WECOM_AUTH_ENABLE", "true")
	t.Setenv("WECOM_AUTH_CORP_ID", "ww123")
	t.Setenv("WECOM_AUTH_AGENT_ID", "1000002")
	t.Setenv("WECOM_AUTH_SECRET", "s3cret")
	t.Setenv("WECOM_AUTH_REDIRECT_URI", "https://kb.example.com/login")
	t.Setenv("WECOM_AUTH_TENANT_ID", "10000")
	t.Setenv("WECOM_AUTH_ADMIN_USERIDS", "Alice, bob ,")
	t.Setenv("WECOM_AUTH_PASSWORD_LOGIN_ENABLED", "false")
	t.Setenv("WECOM_AUTH_API_BASE_URL", "http://127.0.0.1:9")

	var cfg Config
	applyWeComAuthEnvOverrides(&cfg)
	c := cfg.WeComAuth
	if c == nil || !c.Enable || c.CorpID != "ww123" || c.AgentID != "1000002" ||
		c.Secret != "s3cret" || c.RedirectURI != "https://kb.example.com/login" ||
		c.TenantID != 10000 || c.PasswordLoginEnabled || c.APIBaseURL != "http://127.0.0.1:9" {
		t.Fatalf("unexpected config: %+v", c)
	}
	if len(c.AdminUserIDs) != 2 || c.AdminUserIDs[0] != "Alice" || c.AdminUserIDs[1] != "bob" {
		t.Fatalf("admin userids = %#v", c.AdminUserIDs)
	}
}

func TestWeComAuthPasswordLoginDisabled(t *testing.T) {
	cases := []struct {
		name string
		cfg  *WeComAuthConfig
		want bool
	}{
		{"nil", nil, false},
		{"disabled", &WeComAuthConfig{Enable: false, AdminUserIDs: []string{"a"}}, false},
		{"no admins", &WeComAuthConfig{Enable: true}, false},
		{"enabled", &WeComAuthConfig{Enable: true, AdminUserIDs: []string{"a"}}, true},
		{"password kept", &WeComAuthConfig{Enable: true, AdminUserIDs: []string{"a"}, PasswordLoginEnabled: true}, false},
	}
	for _, tc := range cases {
		if got := tc.cfg.PasswordLoginDisabled(); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestWeComAuthIsAdmin(t *testing.T) {
	c := &WeComAuthConfig{AdminUserIDs: []string{"Alice"}}
	if !c.IsAdmin(" alice ") || !c.IsAdmin("ALICE") || c.IsAdmin("bob") || c.IsAdmin("") {
		t.Fatal("IsAdmin mismatch")
	}
	var nilCfg *WeComAuthConfig
	if nilCfg.IsAdmin("alice") || nilCfg.IsEnabled() {
		t.Fatal("nil config must be disabled and deny")
	}
}
