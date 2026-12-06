package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) Getenv {
	return func(k string) string { return m[k] }
}

func base() map[string]string {
	return map[string]string{
		"DATABASE_URL":        "postgres://x",
		"PUBLIC_BASE_URL":     "https://nelisa.example.org/",
		"JWT_SECRET":          strings.Repeat("k", 40),
		"TOTP_ENCRYPTION_KEY": "a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s=",
	}
}

func TestLoadValid(t *testing.T) {
	c, err := Load(env(base()), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := c.URL("proposicao/1"); got != "https://nelisa.example.org/proposicao/1" {
		t.Errorf("URL = %q", got)
	}
	if c.ListenAddr != ":8080" || !c.SecureCookies || len(c.TrustedProxies) == 0 || c.SyncInterval != DefaultSyncInterval {
		t.Errorf("defaults not applied: %+v", c)
	}
	if c.ContributionRatePerHour != 5 || c.ContributionPendingCap != 200 {
		t.Errorf("anti-abuso: %d/h, teto %d", c.ContributionRatePerHour, c.ContributionPendingCap)
	}
	m := base()
	m["CONTRIBUTION_RATE_PER_HOUR"], m["CONTRIBUTION_PENDING_CAP"] = "10", "50"
	if c, err := Load(env(m), true); err != nil || c.ContributionRatePerHour != 10 || c.ContributionPendingCap != 50 {
		t.Errorf("anti-abuso configurado: %+v %v", c, err)
	}
	m = base()
	m["SYNC_INTERVAL"] = "30m"
	if c, err := Load(env(m), true); err != nil || c.SyncInterval.Minutes() != 30 {
		t.Errorf("SYNC_INTERVAL=30m: %v %v", c.SyncInterval, err)
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]func(m map[string]string){
		"missing database":          func(m map[string]string) { delete(m, "DATABASE_URL") },
		"missing base url":          func(m map[string]string) { delete(m, "PUBLIC_BASE_URL") },
		"base url with path":        func(m map[string]string) { m["PUBLIC_BASE_URL"] = "https://x.org/app" },
		"base url bad scheme":       func(m map[string]string) { m["PUBLIC_BASE_URL"] = "ftp://x.org" },
		"missing secret":            func(m map[string]string) { delete(m, "JWT_SECRET") },
		"placeholder secret":        func(m map[string]string) { m["JWT_SECRET"] = "change-me-" + strings.Repeat("x", 40) },
		"short secret on https":     func(m map[string]string) { m["JWT_SECRET"] = "short" },
		"missing totp key":          func(m map[string]string) { delete(m, "TOTP_ENCRYPTION_KEY") },
		"totp key not base64":       func(m map[string]string) { m["TOTP_ENCRYPTION_KEY"] = "não é base64" },
		"short totp key":            func(m map[string]string) { m["TOTP_ENCRYPTION_KEY"] = "a2tra2tra2tra2tra2tra2s=" },
		"insecure cookie https":     func(m map[string]string) { m["COOKIE_INSECURE"] = "true" },
		"bad trusted proxy cidr":    func(m map[string]string) { m["TRUSTED_PROXY_CIDRS"] = "nope" },
		"short bootstrap token":     func(m map[string]string) { m["BOOTSTRAP_TOKEN"] = "abc" },
		"placeholder bootstrap":     func(m map[string]string) { m["BOOTSTRAP_TOKEN"] = "change-me-" + strings.Repeat("x", 20) },
		"bad sync interval":         func(m map[string]string) { m["SYNC_INTERVAL"] = "toda hora" },
		"sync interval too low":     func(m map[string]string) { m["SYNC_INTERVAL"] = "10s" },
		"zero rate per hour":        func(m map[string]string) { m["CONTRIBUTION_RATE_PER_HOUR"] = "0" },
		"bad pending cap":           func(m map[string]string) { m["CONTRIBUTION_PENDING_CAP"] = "muitas" },
		"enabled without turnstile": func(m map[string]string) { m["CONTRIBUTIONS_ENABLED"] = "true" },
		"enabled without secret": func(m map[string]string) {
			m["CONTRIBUTIONS_ENABLED"], m["TURNSTILE_SITE_KEY"] = "true", "0x4AAA"
		},
		"turnstile test secret on https": func(m map[string]string) {
			m["TURNSTILE_SITE_KEY"], m["TURNSTILE_SECRET"] = "1x00000000000000000000AA", "1x0000000000000000000000000000000AA"
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := base()
			mutate(m)
			if _, err := Load(env(m), true); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestLoadDevAllowsWeakSecretOverHTTP(t *testing.T) {
	m := base()
	m["PUBLIC_BASE_URL"] = "http://localhost:3000"
	m["JWT_SECRET"] = "dev-secret"
	m["COOKIE_INSECURE"] = "true"
	if _, err := Load(env(m), true); err != nil {
		t.Fatalf("dev config should load: %v", err)
	}
}

func TestLoadTurnstile(t *testing.T) {
	m := base()
	m["CONTRIBUTIONS_ENABLED"], m["TURNSTILE_SITE_KEY"], m["TURNSTILE_SECRET"] = "true", "0x4AAA", "0x4BBB"
	if c, err := Load(env(m), true); err != nil || c.TurnstileSiteKey != "0x4AAA" || c.TurnstileSecret != "0x4BBB" {
		t.Fatalf("turnstile = %+v, %v", c, err)
	}
	// Em dev (http), as chaves de teste da Cloudflare valem.
	m["PUBLIC_BASE_URL"], m["TURNSTILE_SECRET"] = "http://localhost:3000", "1x0000000000000000000000000000000AA"
	if _, err := Load(env(m), true); err != nil {
		t.Errorf("chave de teste em dev: %v", err)
	}
	// O worker não recebe Contribuições: não precisa das chaves.
	m = base()
	m["CONTRIBUTIONS_ENABLED"] = "true"
	if _, err := Load(env(m), false); err != nil {
		t.Errorf("worker sem turnstile: %v", err)
	}
}

func TestLoadWorkerNeedsNoSecret(t *testing.T) {
	m := base()
	delete(m, "JWT_SECRET")
	delete(m, "TOTP_ENCRYPTION_KEY")
	if _, err := Load(env(m), false); err != nil {
		t.Fatalf("worker config should load without secret: %v", err)
	}
}

func TestLoadBootstrapToken(t *testing.T) {
	c, err := Load(env(base()), true)
	if err != nil || c.BootstrapToken != "" {
		t.Fatalf("bootstrap should default to disabled: %q, %v", c.BootstrapToken, err)
	}
	m := base()
	m["BOOTSTRAP_TOKEN"] = strings.Repeat("b", 24)
	c, err = Load(env(m), true)
	if err != nil || c.BootstrapToken != m["BOOTSTRAP_TOKEN"] {
		t.Fatalf("bootstrap token not loaded: %q, %v", c.BootstrapToken, err)
	}
	m = base()
	m["PUBLIC_BASE_URL"] = "http://localhost:3000"
	m["COOKIE_INSECURE"] = "true"
	m["BOOTSTRAP_TOKEN"] = "dev"
	if _, err := Load(env(m), true); err != nil {
		t.Fatalf("dev may use a short bootstrap token: %v", err)
	}
}
