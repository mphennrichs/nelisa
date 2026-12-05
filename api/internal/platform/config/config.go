// Package config lê e valida toda a configuração do processo a partir de
// variáveis de ambiente, uma vez, no boot. Nenhum outro pacote lê os.Getenv.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mphennrichs/nelisa/api/internal/platform/secretbox"
	"github.com/mphennrichs/nelisa/api/internal/platform/turnstile"
)

// MinSecretBytes é o tamanho mínimo do segredo de assinatura dos tokens.
const MinSecretBytes = 32

// MinBootstrapTokenBytes é o tamanho mínimo do BOOTSTRAP_TOKEN em https.
const MinBootstrapTokenBytes = 16

// Config é a configuração validada do processo.
type Config struct {
	// DatabaseURL é a URL do Postgres (postgres://user:pass@host:5432/db).
	DatabaseURL string
	// PublicBaseURL é a URL pública do site, sem barra no fim. Todo link
	// absoluto sai daqui: nenhum domínio fixo no código.
	PublicBaseURL *url.URL
	// ListenAddr é onde a API escuta (padrão :8080).
	ListenAddr string
	// JWTSecret assina os tokens de acesso. Obrigatório só no modo api.
	JWTSecret string
	// TOTPEncryptionKey cifra no banco a chave do 2FA de cada pessoa
	// (TOTP_ENCRYPTION_KEY, 32 bytes em base64). Obrigatório só no modo api.
	TOTPEncryptionKey []byte
	// BootstrapToken libera a criação do primeiro Admin (POST
	// /api/team/auth/bootstrap) enquanto não há nenhum usuário. Opcional:
	// vazio desliga o bootstrap. Depois do primeiro Admin, pode ser removido.
	BootstrapToken string
	// TrustedProxies são as redes cujo CF-Connecting-IP é aceito como IP do
	// cliente. Padrão: redes privadas e loopback (Traefik/cloudflared).
	TrustedProxies []netip.Prefix
	// SecureCookies desliga só com COOKIE_INSECURE=true (dev em http).
	SecureCookies bool
	// SyncInterval é de quanto em quanto tempo o worker sincroniza todos os
	// Vínculos de fonte confirmados (SYNC_INTERVAL, duração do Go; padrão
	// 6h, mínimo 1 min).
	SyncInterval time.Duration
	// ContributionsEnabled liga o envio de Contribuições pelo Leitor
	// (CONTRIBUTIONS_ENABLED=true). Desligado por padrão: só liga com o
	// anti-abuso no ar (docs/desenho/fase-3-contribuicoes.md).
	ContributionsEnabled bool
	// ContributionRatePerHour é quantas Contribuições um IP manda por hora
	// (CONTRIBUTION_RATE_PER_HOUR; padrão 5).
	ContributionRatePerHour int
	// ContributionPendingCap é o teto de Contribuições pendentes: a partir
	// dele o formulário pausa (CONTRIBUTION_PENDING_CAP; padrão 200).
	ContributionPendingCap int
	// TurnstileSiteKey (público) e TurnstileSecret são do widget do
	// Cloudflare Turnstile no formulário de Contribuição. Obrigatórios no
	// modo api com o envio ligado; em https, as chaves de teste da
	// Cloudflare são recusadas.
	TurnstileSiteKey string
	TurnstileSecret  string
}

// Padrões do anti-abuso das Contribuições.
const (
	DefaultContributionRatePerHour = 5
	DefaultContributionPendingCap  = 200
)

// DefaultSyncInterval é o intervalo da Sincronização periódica.
const DefaultSyncInterval = 6 * time.Hour

const minSyncInterval = time.Minute

// Getenv é a assinatura de os.Getenv, injetada para os testes.
type Getenv func(string) string

// placeholderSecrets são valores de exemplo que nunca podem ir para
// produção.
var placeholderSecrets = []string{"change-me", "changeme", "dev-secret", "secret", "example"}

// Load lê a configuração. requireSecret indica se o modo em execução assina
// tokens (api) e portanto precisa de JWT_SECRET.
func Load(getenv Getenv, requireSecret bool) (Config, error) {
	var errs []error
	c := Config{
		DatabaseURL:    getenv("DATABASE_URL"),
		ListenAddr:     getenv("LISTEN_ADDR"),
		JWTSecret:      getenv("JWT_SECRET"),
		BootstrapToken: getenv("BOOTSTRAP_TOKEN"),
		SecureCookies:  getenv("COOKIE_INSECURE") != "true",

		ContributionsEnabled: getenv("CONTRIBUTIONS_ENABLED") == "true",
		TurnstileSiteKey:     strings.TrimSpace(getenv("TURNSTILE_SITE_KEY")),
		TurnstileSecret:      strings.TrimSpace(getenv("TURNSTILE_SECRET")),
	}
	if c.ListenAddr == "" {
		c.ListenAddr = ":8080"
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL é obrigatório"))
	}

	base, err := parseBaseURL(getenv("PUBLIC_BASE_URL"))
	if err != nil {
		errs = append(errs, err)
	}
	c.PublicBaseURL = base

	if requireSecret {
		switch {
		case c.JWTSecret == "":
			errs = append(errs, errors.New("JWT_SECRET é obrigatório"))
		case base != nil && base.Scheme == "https" && isPlaceholder(c.JWTSecret):
			errs = append(errs, errors.New("JWT_SECRET é um valor de exemplo; gere um segredo real"))
		case base != nil && base.Scheme == "https" && len(c.JWTSecret) < MinSecretBytes:
			errs = append(errs, fmt.Errorf("JWT_SECRET precisa de pelo menos %d bytes", MinSecretBytes))
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(getenv("TOTP_ENCRYPTION_KEY")))
		if err != nil || len(key) != secretbox.KeyBytes {
			errs = append(errs, fmt.Errorf("TOTP_ENCRYPTION_KEY precisa ser %d bytes em base64 (openssl rand -base64 32)", secretbox.KeyBytes))
		}
		c.TOTPEncryptionKey = key
	}

	if base != nil && base.Scheme == "https" && c.BootstrapToken != "" {
		switch {
		case isPlaceholder(c.BootstrapToken):
			errs = append(errs, errors.New("BOOTSTRAP_TOKEN é um valor de exemplo; gere um segredo real"))
		case len(c.BootstrapToken) < MinBootstrapTokenBytes:
			errs = append(errs, fmt.Errorf("BOOTSTRAP_TOKEN precisa de pelo menos %d bytes", MinBootstrapTokenBytes))
		}
	}
	proxies, err := parseCIDRs(getenv("TRUSTED_PROXY_CIDRS"))
	if err != nil {
		errs = append(errs, err)
	}
	c.TrustedProxies = proxies

	c.SyncInterval = DefaultSyncInterval
	if raw := strings.TrimSpace(getenv("SYNC_INTERVAL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minSyncInterval {
			errs = append(errs, fmt.Errorf("SYNC_INTERVAL inválido (duração de no mínimo 1m, ex.: 6h): %q", raw))
		} else {
			c.SyncInterval = d
		}
	}

	c.ContributionRatePerHour, err = positiveInt(getenv, "CONTRIBUTION_RATE_PER_HOUR", DefaultContributionRatePerHour)
	if err != nil {
		errs = append(errs, err)
	}
	c.ContributionPendingCap, err = positiveInt(getenv, "CONTRIBUTION_PENDING_CAP", DefaultContributionPendingCap)
	if err != nil {
		errs = append(errs, err)
	}

	// O envio nunca liga sem captcha. O worker não recebe Contribuições.
	if requireSecret && c.ContributionsEnabled {
		if c.TurnstileSiteKey == "" || c.TurnstileSecret == "" {
			errs = append(errs, errors.New("CONTRIBUTIONS_ENABLED=true exige TURNSTILE_SITE_KEY e TURNSTILE_SECRET"))
		}
	}
	if base != nil && base.Scheme == "https" && turnstile.IsTestSecret(c.TurnstileSecret) {
		errs = append(errs, errors.New("TURNSTILE_SECRET é uma chave de teste da Cloudflare; use a do widget"))
	}

	if base != nil && base.Scheme == "https" && !c.SecureCookies {
		errs = append(errs, errors.New("COOKIE_INSECURE=true não é permitido com PUBLIC_BASE_URL https"))
	}
	return c, errors.Join(errs...)
}

// positiveInt lê um inteiro positivo opcional; vazio vale def.
func positiveInt(getenv Getenv, name string, def int) (int, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return def, fmt.Errorf("%s inválido (inteiro positivo): %q", name, raw)
	}
	return n, nil
}

func parseBaseURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("PUBLIC_BASE_URL é obrigatório")
	}
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("PUBLIC_BASE_URL inválido: %q", raw)
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("PUBLIC_BASE_URL deve ser só esquema e host: %q", raw)
	}
	return u, nil
}

var defaultProxies = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "::1/128", "fc00::/7"}

func parseCIDRs(raw string) ([]netip.Prefix, error) {
	items := defaultProxies
	if strings.TrimSpace(raw) != "" {
		items = strings.Split(raw, ",")
	}
	out := make([]netip.Prefix, 0, len(items))
	for _, s := range items {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS inválido: %q", s)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func isPlaceholder(s string) bool {
	l := strings.ToLower(s)
	for _, p := range placeholderSecrets {
		if strings.Contains(l, p) {
			return true
		}
	}
	return false
}

// URL monta um link absoluto a partir de PUBLIC_BASE_URL.
func (c Config) URL(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return c.PublicBaseURL.String() + path
}
