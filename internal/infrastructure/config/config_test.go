package config

import "testing"

func TestDevUserIDIgnoredOnVercel(t *testing.T) {
	t.Setenv("AUTH_DEV_USER_ID", "00000000-0000-0000-0000-000000000001")

	t.Setenv("VERCEL", "")
	if LoadConfig().DevUserID == "" {
		t.Fatal("expected dev user locally")
	}

	t.Setenv("VERCEL", "1")
	if got := LoadConfig().DevUserID; got != "" {
		t.Fatalf("dev auth must be off on Vercel, got %q", got)
	}
}

func TestPreviewOnlyOnVercelPreviews(t *testing.T) {
	for _, c := range []struct {
		vercel, env, target string
		preview             bool
	}{
		{"1", "preview", "preview", true},
		{"1", "preview", "", true},         // older deployments without VERCEL_TARGET_ENV
		{"1", "preview", "staging", false}, // a custom environment has its own database
		{"1", "production", "production", false},
		{"1", "development", "development", false}, // vercel dev
		{"1", "", "", false},
		{"", "preview", "preview", false}, // not a Vercel deployment (a pulled .env sets VERCEL too)
	} {
		t.Setenv("VERCEL", c.vercel)
		t.Setenv("VERCEL_ENV", c.env)
		t.Setenv("VERCEL_TARGET_ENV", c.target)
		if got := LoadConfig().Preview; got != c.preview {
			t.Errorf("VERCEL=%q VERCEL_ENV=%q VERCEL_TARGET_ENV=%q: Preview = %v, want %v", c.vercel, c.env, c.target, got, c.preview)
		}
	}
}

func TestMCPConfigParsing(t *testing.T) {
	t.Setenv("MCP_PUBLIC_URL", " https://api.base.wealth/ ")
	t.Setenv("MCP_OAUTH_CLIENT_IDS", " chatgpt-client , claude-client , ")

	cfg := LoadConfig()
	if cfg.MCPPublicURL != "https://api.base.wealth" {
		t.Fatalf("MCPPublicURL = %q, want https://api.base.wealth", cfg.MCPPublicURL)
	}
	if len(cfg.MCPAllowedClientIDs) != 2 || cfg.MCPAllowedClientIDs[0] != "chatgpt-client" || cfg.MCPAllowedClientIDs[1] != "claude-client" {
		t.Fatalf("MCPAllowedClientIDs = %v, want [chatgpt-client claude-client]", cfg.MCPAllowedClientIDs)
	}
}

func TestNewsAPIKeysConfig(t *testing.T) {
	t.Setenv("GUARDIAN_API_KEY", "  guardian-test-key  ")
	t.Setenv("FINNHUB_API_KEY", " finnhub-key ")
	t.Setenv("MARKETAUX_API_KEY", " marketaux-key ")
	t.Setenv("ALPHA_VANTAGE_API_KEY", " av-key ")
	t.Setenv("GNEWS_API_KEY", " gnews-key ")
	cfg := LoadConfig()
	if cfg.GuardianAPIKey != "guardian-test-key" ||
		cfg.FinnhubAPIKey != "finnhub-key" ||
		cfg.MarketauxAPIKey != "marketaux-key" ||
		cfg.AlphaVantageAPIKey != "av-key" ||
		cfg.GNewsAPIKey != "gnews-key" {
		t.Fatalf("unexpected news keys: %+v", cfg)
	}
	t.Setenv("GUARDIAN_API_KEY", "")
	if got := LoadConfig().GuardianAPIKey; got != "" {
		t.Fatalf("GuardianAPIKey = %q, want empty", got)
	}
}
