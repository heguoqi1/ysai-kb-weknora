package config

import "testing"

func TestApplyDirectoryEnvOverrides(t *testing.T) {
	t.Setenv("DIRECTORY_GATEWAY_BASE_URL", "http://host.docker.internal:8200")
	t.Setenv("DIRECTORY_GATEWAY_AUTH_TOKEN", "auth-token")
	t.Setenv("DIRECTORY_GATEWAY_ADMIN_TOKEN", "admin-token")
	t.Setenv("DIRECTORY_ADMIN_USERID", "ZhangJin")
	var cfg Config
	applyDirectoryEnvOverrides(&cfg)
	c := cfg.Directory
	if c == nil || !c.IsConfigured() || c.GatewayBaseURL != "http://host.docker.internal:8200" ||
		c.GatewayAuthToken != "auth-token" || c.GatewayAdminToken != "admin-token" || c.AdminUserID != "ZhangJin" {
		t.Fatalf("directory = %+v", c)
	}
}

func TestDirectoryConfigIncomplete(t *testing.T) {
	c := &DirectoryConfig{GatewayBaseURL: "http://127.0.0.1:8200"}
	if c.IsConfigured() {
		t.Fatal("incomplete directory config must be unusable")
	}
	var nilCfg *DirectoryConfig
	if nilCfg.IsConfigured() {
		t.Fatal("nil directory config must be unusable")
	}
}
