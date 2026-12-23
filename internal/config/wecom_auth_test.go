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
	// complete is a deployment that can actually complete a WeCom login.
	complete := func() *WeComAuthConfig {
		return &WeComAuthConfig{
			Enable:       true,
			CorpID:       "ww1",
			AgentID:      "1000002",
			Secret:       "s3cret",
			RedirectURI:  "https://kb.example.com/login",
			TenantID:     10000,
			AdminUserIDs: []string{"alice"},
		}
	}
	without := func(mutate func(*WeComAuthConfig)) *WeComAuthConfig {
		cfg := complete()
		mutate(cfg)
		return cfg
	}
	cases := []struct {
		name string
		cfg  *WeComAuthConfig
		want bool
	}{
		{"nil", nil, false},
		{"disabled", without(func(c *WeComAuthConfig) { c.Enable = false }), false},
		{"no admins", without(func(c *WeComAuthConfig) { c.AdminUserIDs = nil }), false},
		{"blank admins only", without(func(c *WeComAuthConfig) { c.AdminUserIDs = []string{"", "  "} }), false},
		{"enabled", complete(), true},
		{"password kept", without(func(c *WeComAuthConfig) { c.PasswordLoginEnabled = true }), false},
		{"no corp id", without(func(c *WeComAuthConfig) { c.CorpID = "" }), false},
		{"blank corp id", without(func(c *WeComAuthConfig) { c.CorpID = "  " }), false},
		{"no agent id", without(func(c *WeComAuthConfig) { c.AgentID = "" }), false},
		{"blank agent id", without(func(c *WeComAuthConfig) { c.AgentID = " " }), false},
		{"no redirect uri", without(func(c *WeComAuthConfig) { c.RedirectURI = "" }), false},
		{"blank redirect uri", without(func(c *WeComAuthConfig) { c.RedirectURI = " " }), false},
		{"no secret", without(func(c *WeComAuthConfig) { c.Secret = "" }), false},
		{"blank secret", without(func(c *WeComAuthConfig) { c.Secret = " " }), false},
		{"tenant zero", without(func(c *WeComAuthConfig) { c.TenantID = 0 }), false},
		{"one admin among blanks", without(func(c *WeComAuthConfig) { c.AdminUserIDs = []string{" ", "bob"} }), true},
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

func TestApplyWeComAuthDevLoginEnv(t *testing.T) {
	t.Setenv("WECOM_AUTH_DEV_LOGIN_ENABLED", "true")
	var cfg Config
	applyWeComAuthEnvOverrides(&cfg)
	if cfg.WeComAuth == nil || !cfg.WeComAuth.DevLoginEnabled {
		t.Fatalf("DevLoginEnabled = %#v", cfg.WeComAuth)
	}
}
