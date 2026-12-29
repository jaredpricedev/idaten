// Package config reads all settings from the environment. Any variable NAME may instead be supplied as
// NAME_FILE, pointing at a mounted file, which suits Kubernetes secrets and the Vault Secrets Operator.
package config

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	PublicURL      *url.URL // external URL, e.g. https://chat.example.mil
	Listen         string   // main listener
	OpsListen      string   // metrics, health and pprof; never routed publicly
	DatabaseURL    string   // through a pooler if you like
	ListenDSN      string   // direct connection for LISTEN; defaults to DatabaseURL
	DBMaxConns     int32
	EncryptionKey  []byte // 32 bytes; seals refresh tokens, Jira tokens, webhook secrets
	PodName        string
	TrustedProxies []string // CIDRs whose X-Forwarded-For is believed
	DrainTimeout   time.Duration
	LogLevel       string
	Dev            bool

	OIDC        OIDC
	LocalLogin  bool // break-glass local accounts
	SessionTTL  time.Duration
	SessionIdle time.Duration
	// A Keycloak user's personal access tokens work only this long after the provider last vouched for them; 0 turns the rule off.
	TokenRequiresLogin time.Duration
	RequestsPerMinute  int // per person and pod, over all routes; 0 means no limit

	Storage Storage
	SMTP    SMTP
	Jira    Jira
	AI      AI
	Push    Push
	Calls   Calls

	AllowedInternalHosts []string       // hosts that webhooks, slash commands and link previews may reach despite private addresses
	BlockedNetworks      []netip.Prefix // more networks those URLs may not reach, for sites that use public ranges internally
	LinkPreviews         bool           // off by default; an air-gapped install must not call out
	MaxUploadBytes       int64
}
type OIDC struct {
	Issuer, ClientID, ClientSecret, CAFile, Name string
	InternalURL                                  string // optional in-cluster base for token/jwks/userinfo calls
	Scopes                                       []string
	UsernameClaim, GroupsClaim, RolesClaim       string
	AttributeClaims                              []string // copied into users.attributes
	AdminRole                                    string   // Keycloak role that grants system_admin
	GuestRole                                    string
	RequiredGroups                               []string // optional allow-list
	RevalidateEvery                              time.Duration
	AutoRedirect                                 bool
}
type Storage struct {
	Driver, Path, Endpoint, Region, Bucket, AccessKey, SecretKey, Prefix, CAFile string
	PathStyle                                                                    bool
}
type SMTP struct {
	Host                                  string
	Port                                  int
	Username, Password, From, TLS, CAFile string
}
type Jira struct{ URL, ServiceToken, WebhookSecret, CAFile, Flavor string } // Flavor: datacenter | cloud
type AI struct {
	BaseURL, APIKey, Model, CAFile string
	MaxTokens                      int
}
type Push struct {
	VAPIDPrivate, VAPIDPublic, Subject string
	IDOnly                             bool
}
type Calls struct {
	Enabled         bool
	STUN            []string
	TURN            []string
	TURNSecret      string
	TURNDigest      string // sha1 (what coturn verifies) or sha256, for a TURN server that accepts it
	MaxParticipants int
}

var errs []string

func get(k, def string) string {
	if f := os.Getenv(k + "_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s_FILE: %v", k, err))
			return def
		}
		return strings.TrimSpace(string(b))
	}
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}
func getBool(k string, def bool) bool {
	v := get(k, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		errs = append(errs, k+": want true or false")
	}
	return b
}
func getInt(k string, def int) int {
	v := get(k, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		errs = append(errs, k+": want a number")
	}
	return n
}
func getDur(k string, def time.Duration) time.Duration {
	v := get(k, "")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		errs = append(errs, k+": want a duration such as 30s or 12h")
	}
	return d
}
func getList(k, def string) []string {
	var out []string
	for _, s := range strings.Split(get(k, def), ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// sampleKey is the one in test/dev.env.example. Anybody can read it there, so it only works on the machine itself.
const sampleKey = "01234567890123456789012345678901"

func local(host string) bool {
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || err == nil && ip.IsLoopback()
}

// Load returns every problem at once, so a bad rollout is fixed in one pass.
func Load() (*Config, error) {
	errs = nil
	host, _ := os.Hostname()
	c := &Config{
		Listen: get("MUSTER_LISTEN", ":8080"), OpsListen: get("MUSTER_OPS_LISTEN", ":9090"),
		DatabaseURL: get("MUSTER_DATABASE_URL", ""), DBMaxConns: int32(getInt("MUSTER_DATABASE_MAX_CONNS", 20)),
		PodName: get("POD_NAME", host), TrustedProxies: getList("MUSTER_TRUSTED_PROXIES", ""),
		DrainTimeout: getDur("MUSTER_DRAIN_TIMEOUT", 25*time.Second), LogLevel: get("MUSTER_LOG_LEVEL", "info"), Dev: getBool("MUSTER_DEV", false),
		LocalLogin: getBool("MUSTER_LOCAL_LOGIN", false), SessionTTL: getDur("MUSTER_SESSION_TTL", 12*time.Hour), SessionIdle: getDur("MUSTER_SESSION_IDLE", 0),
		TokenRequiresLogin: getDur("MUSTER_TOKEN_REQUIRES_LOGIN_WITHIN", 720*time.Hour), RequestsPerMinute: getInt("MUSTER_REQUESTS_PER_MINUTE", 3000),
		OIDC: OIDC{Issuer: strings.TrimRight(get("MUSTER_OIDC_ISSUER", ""), "/"), ClientID: get("MUSTER_OIDC_CLIENT_ID", "muster"), ClientSecret: get("MUSTER_OIDC_CLIENT_SECRET", ""),
			CAFile: get("MUSTER_OIDC_CA_FILE", ""), Name: get("MUSTER_OIDC_NAME", "Keycloak"), InternalURL: strings.TrimRight(get("MUSTER_OIDC_INTERNAL_URL", ""), "/"),
			Scopes: getList("MUSTER_OIDC_SCOPES", "openid,profile,email"), UsernameClaim: get("MUSTER_OIDC_USERNAME_CLAIM", "preferred_username"),
			GroupsClaim: get("MUSTER_OIDC_GROUPS_CLAIM", "groups"), RolesClaim: get("MUSTER_OIDC_ROLES_CLAIM", "resource_access.muster.roles"),
			AttributeClaims: getList("MUSTER_OIDC_ATTRIBUTE_CLAIMS", ""), AdminRole: get("MUSTER_OIDC_ADMIN_ROLE", "admin"), GuestRole: get("MUSTER_OIDC_GUEST_ROLE", "guest"),
			RequiredGroups: getList("MUSTER_OIDC_REQUIRED_GROUPS", ""), RevalidateEvery: getDur("MUSTER_OIDC_REVALIDATE_EVERY", 5*time.Minute), AutoRedirect: getBool("MUSTER_OIDC_AUTO_REDIRECT", false)},
		Storage: Storage{Driver: get("MUSTER_STORAGE_DRIVER", "disk"), Path: get("MUSTER_STORAGE_PATH", "/data"), Endpoint: get("MUSTER_S3_ENDPOINT", ""), Region: get("MUSTER_S3_REGION", "us-east-1"),
			Bucket: get("MUSTER_S3_BUCKET", ""), AccessKey: get("MUSTER_S3_ACCESS_KEY", ""), SecretKey: get("MUSTER_S3_SECRET_KEY", ""), Prefix: get("MUSTER_S3_PREFIX", ""), CAFile: get("MUSTER_S3_CA_FILE", ""), PathStyle: getBool("MUSTER_S3_PATH_STYLE", true)},
		SMTP:                 SMTP{Host: get("MUSTER_SMTP_HOST", ""), Port: getInt("MUSTER_SMTP_PORT", 587), Username: get("MUSTER_SMTP_USERNAME", ""), Password: get("MUSTER_SMTP_PASSWORD", ""), From: get("MUSTER_SMTP_FROM", ""), TLS: get("MUSTER_SMTP_TLS", "starttls"), CAFile: get("MUSTER_SMTP_CA_FILE", "")},
		Jira:                 Jira{URL: strings.TrimRight(get("MUSTER_JIRA_URL", ""), "/"), ServiceToken: get("MUSTER_JIRA_SERVICE_TOKEN", ""), WebhookSecret: get("MUSTER_JIRA_WEBHOOK_SECRET", ""), CAFile: get("MUSTER_JIRA_CA_FILE", ""), Flavor: get("MUSTER_JIRA_FLAVOR", "datacenter")},
		AI:                   AI{BaseURL: strings.TrimRight(get("MUSTER_AI_BASE_URL", ""), "/"), APIKey: get("MUSTER_AI_API_KEY", ""), Model: get("MUSTER_AI_MODEL", ""), CAFile: get("MUSTER_AI_CA_FILE", ""), MaxTokens: getInt("MUSTER_AI_MAX_TOKENS", 1024)},
		Push:                 Push{VAPIDPrivate: get("MUSTER_VAPID_PRIVATE_KEY", ""), VAPIDPublic: get("MUSTER_VAPID_PUBLIC_KEY", ""), Subject: get("MUSTER_VAPID_SUBJECT", ""), IDOnly: getBool("MUSTER_PUSH_ID_ONLY", true)},
		Calls:                Calls{Enabled: getBool("MUSTER_CALLS_ENABLED", true), STUN: getList("MUSTER_CALLS_STUN", ""), TURN: getList("MUSTER_CALLS_TURN", ""), TURNSecret: get("MUSTER_CALLS_TURN_SECRET", ""), TURNDigest: get("MUSTER_CALLS_TURN_DIGEST", "sha1"), MaxParticipants: getInt("MUSTER_CALLS_MAX_PARTICIPANTS", 8)},
		AllowedInternalHosts: getList("MUSTER_ALLOWED_INTERNAL_HOSTS", ""), LinkPreviews: getBool("MUSTER_LINK_PREVIEWS", false), MaxUploadBytes: int64(getInt("MUSTER_MAX_UPLOAD_MB", 100)) << 20,
	}
	c.ListenDSN = get("MUSTER_DATABASE_LISTEN_URL", c.DatabaseURL)
	u, err := url.Parse(get("MUSTER_PUBLIC_URL", ""))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		errs = append(errs, "MUSTER_PUBLIC_URL: set the full external URL, such as https://chat.example.mil")
	} else {
		u.Path = strings.TrimRight(u.Path, "/")
		c.PublicURL = u
	}
	if c.DatabaseURL == "" {
		errs = append(errs, "MUSTER_DATABASE_URL: required")
	}
	for _, s := range getList("MUSTER_BLOCKED_NETWORKS", "") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			errs = append(errs, "MUSTER_BLOCKED_NETWORKS: want networks such as 11.0.0.0/8")
		}
		c.BlockedNetworks = append(c.BlockedNetworks, p)
	}
	k, err := base64.StdEncoding.DecodeString(get("MUSTER_ENCRYPTION_KEY", ""))
	if err != nil || len(k) != 32 {
		errs = append(errs, "MUSTER_ENCRYPTION_KEY: want 32 random bytes in base64 (openssl rand -base64 32)")
	}
	if string(k) == sampleKey && c.PublicURL != nil && !local(c.PublicURL.Hostname()) {
		errs = append(errs, "MUSTER_ENCRYPTION_KEY: this is the sample key from the public repository. Make your own with: openssl rand -base64 32")
	}
	c.EncryptionKey = k
	if c.OIDC.Issuer == "" && !c.LocalLogin {
		errs = append(errs, "MUSTER_OIDC_ISSUER: required unless MUSTER_LOCAL_LOGIN=true")
	}
	if c.Storage.Driver == "s3" && (c.Storage.Bucket == "" || c.Storage.Endpoint == "") {
		errs = append(errs, "MUSTER_S3_BUCKET and MUSTER_S3_ENDPOINT: required when MUSTER_STORAGE_DRIVER=s3")
	}
	if d := c.Calls.TURNDigest; d != "sha1" && d != "sha256" {
		errs = append(errs, "MUSTER_CALLS_TURN_DIGEST: want sha1 or sha256")
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("configuration problems:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return c, nil
}
