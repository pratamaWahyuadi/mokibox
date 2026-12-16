// Package shared contains code used by both api-gateway and
// transcoder-worker. Keep package-level state to a minimum;
// everything is passed via constructor injection.
package shared

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// PoolSize is the maximum number of pgxpool connections.
// Per PRD/NFR the API has more concurrent traffic than the
// worker, so the limits differ between the two services.
const (
	APIPoolMaxConns    = 10
	WorkerPoolMaxConns = 5
)

// APIConfig is the configuration consumed by api-gateway.
// The api-gateway uses DATABASE_URL (role tiktok_api, full
// CRUD) and exposes the public API to clients.
type APIConfig struct {
	// HTTP
	APIBaseURL string // e.g. https://api.example.com

	// PublicWebURL is the canonical origin used for share links
	// and Open Graph pages (https://api.example.com/v/<id>).
	// It is deliberately independent of the request Host header
	// so a caller cannot poison a share URL. When empty it
	// defaults to APIBaseURL (issue #120).
	PublicWebURL string
	// PublicAppURL is the SPA origin that human visitors are
	// redirected to from the /v/<id> share page. It is optional:
	// when empty the OG page is served to everyone (crawler-safe
	// but no human hand-off).
	PublicAppURL string

	// Database (role tiktok_api)
	DatabaseURL string

	// Redis (for Asynq producer)
	RedisAddr     string
	RedisPassword string

	// Zitadel (OIDC resource server)
	ZitadelIssuerURL   string
	ZitadelClientID    string // Web/OIDC client (used by login UI)
	ZitadelAPIClientID string // API client (audience for access tokens)
	ZitadelSPAClientID string // Public PKCE client used by Swagger UI (non-secret)
	// ZitadelTargetSigningKey is the signingKey returned
	// by Zitadel when an Actions V2 Target was created.
	// The api-gateway webhook uses it to verify the
	// ZITADEL-Signature HMAC on every incoming call. It
	// is separate from the OIDC JWKS keys: the signingKey
	// is a shared secret returned exactly once at Target
	// creation time, so it lives in env, not in the
	// OIDC discovery document.
	ZitadelTargetSigningKey string

	// Chat login (issue #131): the gateway re-signs the verified Zitadel
	// identity as a short-lived HS256 JWT for Tuwunel [global.jwt].
	// Disabled when ChatJWTSecret is empty.
	ChatJWTSecret   string
	ChatJWTIssuer   string
	ChatJWTAudience string
	ChatJWTTTL      time.Duration

	// Chat DM (Matrix application service). The gateway creates
	// direct rooms on behalf of users; disabled when ChatASToken is
	// empty. ChatMatrixURL is the internal homeserver URL.
	ChatMatrixURL  string
	ChatServerName string
	ChatASToken    string

	// Cloudflare R2
	R2AccountID       string
	R2AccessKeyID     string
	R2SecretAccessKey string
	R2Bucket          string
	R2Endpoint        string

	// Media token (HMAC for HLS playlist URLs)
	MediaTokenSecret string
	MediaTokenTTL    time.Duration

	// Upload intent (presigned PUT expiry)
	PresignUploadExpiry time.Duration

	// Direct messages remain disabled unless explicitly enabled.
	DME2EEEnabled bool
	DMInboxTTL    time.Duration

	// Marketplace routes and its cleanup janitor stay disabled unless
	// MARKETPLACE_ENABLED=true. They must remain unregistered until the
	// independent security review is done.
	MarketplaceEnabled bool

	// HashtagsEnabled gates the hashtag read endpoints. Write-path
	// parsing/linking still runs when false so enabling the flag does
	// not require a backfill; only the read surface is hidden.
	HashtagsEnabled bool

	// Marketplace cleanup janitor cadence and maximum rows swept per tick.
	MarketplaceSweepInterval time.Duration
	MarketplaceSweepBatch    int
	MarketplaceModeratorIDs  []uuid.UUID

	// Live streaming (MediaMTX). Routes stay disabled unless
	// LIVE_ENABLED=true.
	LiveEnabled    bool
	LiveRTMPHost   string
	LiveRTMPPort   int
	LivePublicURL  string
	LiveTokenTTL   time.Duration
	MediaMTXAPIURL string
	LiveAuthSecret string

	// Live chat (Centrifugo). Routes stay disabled unless both
	// LIVE_ENABLED and LIVE_CHAT_ENABLED are true.
	LiveChatEnabled       bool
	CentrifugoAPIURL      string
	CentrifugoWSURL       string
	CentrifugoAPIKey      string
	CentrifugoTokenSecret string
	LiveChatTokenTTL      time.Duration
	LiveChatModeratorIDs  []uuid.UUID
	LiveChatRetention     time.Duration
	LiveChatPresenceTTL   time.Duration
	// Auth-optional endpoint rate limits (Fitur A, K5).
	// Per-minute refill rates for /api/search and
	// /api/feed/home; empty or invalid env values fall
	// back to the defaults WITHOUT an error (unlike the
	// fail-loud helpers above) so a bad value can never
	// take the gateway down.
	SearchRateLimitPerMin int
	FeedRateLimitPerMin   int

	// TrustedProxyCIDRs is the comma-separated CIDR list
	// for trusted reverse-proxy peers (K6). Empty env ->
	// middleware.DefaultTrustedProxyCIDRs (dev loopback +
	// docker dev range). Production value:
	// 127.0.0.1/32,::1/128,192.168.144.1/32
	TrustedProxyCIDRs string

	// Issue #121: download artefact (dedicated MP4).
	DownloadURLTTL           time.Duration
	DownloadRateLimitPerHour int
}

// WorkerConfig is the configuration consumed by transcoder-worker.
// The worker uses WORKER_DATABASE_URL (role tiktok_worker,
// restricted to videos) and consumes jobs from Redis.
type WorkerConfig struct {
	// Database (role tiktok_worker, restricted)
	WorkerDatabaseURL string

	// Redis (Asynq consumer + producer)
	RedisAddr     string
	RedisPassword string

	// Cloudflare R2
	R2AccountID       string
	R2AccessKeyID     string
	R2SecretAccessKey string
	R2Bucket          string
	R2Endpoint        string

	// Hard timeout per transcode job (worker kills the
	// process if it exceeds this).
	TranscodeTimeout time.Duration

	// Reconcile config (issue #44, phase-10). The worker
	// runs an R2 orphan reconciliation sweep on this
	// cadence, examining up to ReconcileBatch tombstoned
	// users per tick. DryRun logs candidates without
	// enqueueing cleanup.
	ReconcileInterval time.Duration
	ReconcileBatch    int
	ReconcileDryRun   bool
}

// LoadAPI reads the environment variables required by
// api-gateway from the process environment. It returns a
// wrapped error naming the missing variable when something
// required is absent; never panics.
func LoadAPI() (*APIConfig, error) {
	c := &APIConfig{
		APIBaseURL:              strings.TrimRight(os.Getenv("API_BASE_URL"), "/"),
		PublicWebURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_WEB_URL")), "/"),
		PublicAppURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_APP_URL")), "/"),
		DatabaseURL:             os.Getenv("DATABASE_URL"),
		RedisAddr:               os.Getenv("REDIS_ADDR"),
		RedisPassword:           os.Getenv("REDIS_PASSWORD"),
		ZitadelIssuerURL:        os.Getenv("ZITADEL_ISSUER_URL"),
		ZitadelClientID:         os.Getenv("ZITADEL_CLIENT_ID"),
		ZitadelAPIClientID:      os.Getenv("ZITADEL_API_CLIENT_ID"),
		ZitadelSPAClientID:      os.Getenv("ZITADEL_SPA_CLIENT_ID"),
		ZitadelTargetSigningKey: os.Getenv("ZITADEL_TARGET_SIGNING_KEY"),
		R2AccountID:             os.Getenv("R2_ACCOUNT_ID"),
		R2AccessKeyID:           os.Getenv("R2_ACCESS_KEY_ID"),
		R2SecretAccessKey:       os.Getenv("R2_SECRET_ACCESS_KEY"),
		R2Bucket:                os.Getenv("R2_BUCKET"),
		R2Endpoint:              os.Getenv("R2_ENDPOINT"),
		MediaTokenSecret:        os.Getenv("MEDIA_TOKEN_SECRET"),
	}

	ttl, err := envDuration("MEDIA_TOKEN_TTL", 15*time.Minute)
	if err != nil {
		return nil, err
	}
	c.MediaTokenTTL = ttl

	c.ChatJWTSecret = os.Getenv("CHAT_JWT_SECRET")
	c.ChatJWTIssuer = envOr("CHAT_JWT_ISSUER", "mokibox-api")
	c.ChatJWTAudience = envOr("CHAT_JWT_AUDIENCE", "mokibox-chat")
	c.ChatJWTTTL, err = envDuration("CHAT_JWT_TTL", 60*time.Second)
	if err != nil {
		return nil, err
	}
	if c.ChatJWTTTL <= 0 || c.ChatJWTTTL > 5*time.Minute {
		return nil, fmt.Errorf("CHAT_JWT_TTL must be in (0, 5m], got %s", c.ChatJWTTTL)
	}
	c.ChatMatrixURL = envOr("CHAT_MATRIX_URL", "http://tuwunel:8008")
	c.ChatServerName = envOr("CHAT_SERVER_NAME", "chat.mokibox.my.id")
	c.ChatASToken = os.Getenv("CHAT_AS_TOKEN")
	if c.ChatASToken != "" && len(c.ChatASToken) < 32 {
		return nil, fmt.Errorf("CHAT_AS_TOKEN must be at least 32 characters")
	}
	if c.ChatJWTSecret != "" && len(c.ChatJWTSecret) < 32 {
		return nil, fmt.Errorf("CHAT_JWT_SECRET must be at least 32 characters")
	}

	expiry, err := envDuration("PRESIGN_UPLOAD_EXPIRY", 15*time.Minute)
	if err != nil {
		return nil, err
	}
	if expiry <= 0 {
		return nil, fmt.Errorf("PRESIGN_UPLOAD_EXPIRY must be > 0, got %s", expiry)
	}
	c.PresignUploadExpiry = expiry

	dmEnabled := false
	if raw := os.Getenv("DM_E2EE_ENABLED"); raw != "" {
		dmEnabled, err = strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean for DM_E2EE_ENABLED=%q: %w", raw, err)
		}
	}
	c.DME2EEEnabled = dmEnabled

	c.DMInboxTTL, err = envDuration("DM_INBOX_TTL", 168*time.Hour)
	if err != nil {
		return nil, err
	}
	if c.DME2EEEnabled && c.DMInboxTTL != 168*time.Hour {
		return nil, fmt.Errorf("DM_INBOX_TTL must be 168h when DM_E2EE_ENABLED=true")
	}
	if c.DMInboxTTL <= 0 {
		return nil, fmt.Errorf("DM_INBOX_TTL must be > 0, got %s", c.DMInboxTTL)
	}

	marketplaceEnabled := false
	if raw := os.Getenv("MARKETPLACE_ENABLED"); raw != "" {
		marketplaceEnabled, err = strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean for MARKETPLACE_ENABLED=%q: %w", raw, err)
		}
	}
	c.MarketplaceEnabled = marketplaceEnabled

	hashtagsEnabled := false
	if raw := os.Getenv("HASHTAGS_ENABLED"); raw != "" {
		hashtagsEnabled, err = strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean for HASHTAGS_ENABLED=%q: %w", raw, err)
		}
	}
	c.HashtagsEnabled = hashtagsEnabled

	c.MarketplaceSweepInterval, err = envDuration("MARKETPLACE_SWEEP_INTERVAL", time.Minute)
	if err != nil {
		return nil, err
	}
	c.MarketplaceSweepBatch, err = envInt("MARKETPLACE_SWEEP_BATCH", 100)
	if err != nil {
		return nil, err
	}
	// runMarketplaceJanitor always runs (cleanup outbox): it passes the
	// interval to time.NewTicker and casts the batch to int32. Reject
	// invalid values here instead of panicking or overflowing later.
	if c.MarketplaceSweepInterval <= 0 {
		return nil, fmt.Errorf("MARKETPLACE_SWEEP_INTERVAL must be > 0, got %s", c.MarketplaceSweepInterval)
	}
	if c.MarketplaceSweepBatch <= 0 || int64(c.MarketplaceSweepBatch) > int64(^uint32(0)>>1) {
		return nil, fmt.Errorf("MARKETPLACE_SWEEP_BATCH must be a positive int32, got %d", c.MarketplaceSweepBatch)
	}
	c.MarketplaceModeratorIDs, err = envUUIDs("MARKETPLACE_MODERATOR_USER_IDS")
	if err != nil {
		return nil, err
	}

	liveEnabled := false
	if raw := os.Getenv("LIVE_ENABLED"); raw != "" {
		liveEnabled, err = strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean for LIVE_ENABLED=%q: %w", raw, err)
		}
	}
	c.LiveEnabled = liveEnabled
	c.LiveRTMPHost = os.Getenv("LIVE_RTMP_HOST")
	if c.LiveRTMPHost == "" {
		c.LiveRTMPHost = "live.mokibox.my.id"
	}
	c.LiveRTMPPort, err = envInt("LIVE_RTMP_PORT", 1935)
	if err != nil {
		return nil, err
	}
	c.LivePublicURL = os.Getenv("LIVE_PUBLIC_URL")
	if c.LivePublicURL == "" {
		c.LivePublicURL = "https://live.mokibox.my.id"
	}
	c.LiveTokenTTL, err = envDuration("LIVE_TOKEN_TTL", 12*time.Hour)
	if err != nil {
		return nil, err
	}
	if c.LiveEnabled && c.LiveTokenTTL <= 0 {
		return nil, fmt.Errorf("LIVE_TOKEN_TTL must be > 0 when LIVE_ENABLED=true, got %s", c.LiveTokenTTL)
	}
	c.MediaMTXAPIURL = os.Getenv("MEDIAMTX_API_URL")
	if c.MediaMTXAPIURL == "" {
		c.MediaMTXAPIURL = "http://mediamtx:9997"
	}
	c.LiveAuthSecret = os.Getenv("LIVE_AUTH_SECRET")
	if c.LiveEnabled && c.LiveAuthSecret == "" {
		return nil, fmt.Errorf("LIVE_AUTH_SECRET is required when LIVE_ENABLED=true")
	}

	liveChatEnabled := false
	if raw := os.Getenv("LIVE_CHAT_ENABLED"); raw != "" {
		liveChatEnabled, err = strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean for LIVE_CHAT_ENABLED=%q: %w", raw, err)
		}
	}
	c.LiveChatEnabled = liveChatEnabled
	c.CentrifugoAPIURL = strings.TrimRight(strings.TrimSpace(os.Getenv("CENTRIFUGO_API_URL")), "/")
	if c.CentrifugoAPIURL == "" {
		c.CentrifugoAPIURL = "http://centrifugo:8001"
	}
	c.CentrifugoWSURL = strings.TrimSpace(os.Getenv("CENTRIFUGO_WS_URL"))
	if c.CentrifugoWSURL == "" {
		c.CentrifugoWSURL = "wss://api.mokibox.my.id/centrifugo/connection/websocket"
	}
	c.CentrifugoAPIKey = strings.TrimSpace(os.Getenv("CENTRIFUGO_API_KEY"))
	c.CentrifugoTokenSecret = strings.TrimSpace(os.Getenv("CENTRIFUGO_TOKEN_SECRET"))
	c.LiveChatTokenTTL, err = envDuration("LIVE_CHAT_TOKEN_TTL", 2*time.Hour)
	if err != nil {
		return nil, err
	}
	c.LiveChatRetention, err = envDuration("LIVE_CHAT_RETENTION", 168*time.Hour)
	if err != nil {
		return nil, err
	}
	c.LiveChatPresenceTTL, err = envDuration("LIVE_CHAT_PRESENCE_CACHE_TTL", 5*time.Second)
	if err != nil {
		return nil, err
	}
	c.LiveChatModeratorIDs, err = envUUIDs("LIVE_CHAT_MODERATOR_USER_IDS")
	if err != nil {
		return nil, err
	}
	if c.LiveChatEnabled {
		if !c.LiveEnabled {
			return nil, fmt.Errorf("LIVE_CHAT_ENABLED=true requires LIVE_ENABLED=true")
		}
		if err := ValidateCentrifugoHTTPURL(c.CentrifugoAPIURL); err != nil {
			return nil, fmt.Errorf("CENTRIFUGO_API_URL %w", err)
		}
		if err := ValidateCentrifugoWSURL(c.CentrifugoWSURL); err != nil {
			return nil, fmt.Errorf("CENTRIFUGO_WS_URL %w", err)
		}
		if c.CentrifugoAPIKey == "" {
			return nil, fmt.Errorf("CENTRIFUGO_API_KEY is required when LIVE_CHAT_ENABLED=true")
		}
		if len(c.CentrifugoTokenSecret) < 32 {
			return nil, fmt.Errorf("CENTRIFUGO_TOKEN_SECRET must be at least 32 characters when LIVE_CHAT_ENABLED=true")
		}
		if c.LiveChatTokenTTL <= 0 {
			return nil, fmt.Errorf("LIVE_CHAT_TOKEN_TTL must be > 0 when LIVE_CHAT_ENABLED=true")
		}
		if c.LiveChatRetention <= 0 {
			return nil, fmt.Errorf("LIVE_CHAT_RETENTION must be > 0 when LIVE_CHAT_ENABLED=true")
		}
		if c.LiveChatPresenceTTL <= 0 {
			return nil, fmt.Errorf("LIVE_CHAT_PRESENCE_CACHE_TTL must be > 0 when LIVE_CHAT_ENABLED=true")
		}
	}
	// Fitur A (K5): rate-limit and trusted-proxy config
	// for /api/search and /api/feed/home. Deliberately
	// LENIENT: empty OR invalid values fall back to the
	// defaults instead of failing startup - a bad limiter
	// env value must not take the API down.
	c.SearchRateLimitPerMin = envIntLenient("SEARCH_RATE_LIMIT_PER_MIN", 60)
	c.FeedRateLimitPerMin = envIntLenient("FEED_RATE_LIMIT_PER_MIN", 120)
	c.TrustedProxyCIDRs = strings.TrimSpace(os.Getenv("TRUSTED_PROXY_CIDRS"))

	c.DownloadURLTTL = envDurationLenient("DOWNLOAD_URL_TTL", 5*time.Minute)
	if c.DownloadURLTTL <= 0 {
		c.DownloadURLTTL = 5 * time.Minute
	}
	c.DownloadRateLimitPerHour = envIntLenient("DOWNLOAD_RATE_LIMIT_PER_HOUR", 20)

	if err := requireFields(
		"API_BASE_URL", c.APIBaseURL,
		"DATABASE_URL", c.DatabaseURL,
		"REDIS_ADDR", c.RedisAddr,
		"REDIS_PASSWORD", c.RedisPassword,
		"ZITADEL_ISSUER_URL", c.ZitadelIssuerURL,
		"ZITADEL_CLIENT_ID", c.ZitadelClientID,
		"ZITADEL_API_CLIENT_ID", c.ZitadelAPIClientID,
		"ZITADEL_TARGET_SIGNING_KEY", c.ZitadelTargetSigningKey,
		"R2_ACCOUNT_ID", c.R2AccountID,
		"R2_ACCESS_KEY_ID", c.R2AccessKeyID,
		"R2_SECRET_ACCESS_KEY", c.R2SecretAccessKey,
		"R2_BUCKET", c.R2Bucket,
		"R2_ENDPOINT", c.R2Endpoint,
		"MEDIA_TOKEN_SECRET", c.MediaTokenSecret,
	); err != nil {
		return nil, err
	}

	// Issue #120: the canonical share origin defaults to the
	// API host. PUBLIC_WEB_URL exists so a deployment can move
	// share links to a different public origin without changing
	// API_BASE_URL (which is baked into media-token playlists).
	if c.PublicWebURL == "" {
		c.PublicWebURL = c.APIBaseURL
	}
	if err := validatePublicHTTPURL("PUBLIC_WEB_URL", c.PublicWebURL); err != nil {
		return nil, err
	}
	if err := validatePublicHTTPURL("PUBLIC_APP_URL", c.PublicAppURL); err != nil {
		return nil, err
	}

	return c, nil
}

func validatePublicHTTPURL(name, value string) error {
	if value == "" {
		return nil
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s must be an absolute http(s) URL", name)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%s must use http or https", name)
	}
	return nil
}

// LoadWorker reads the environment variables required by
// transcoder-worker.
func LoadWorker() (*WorkerConfig, error) {
	c := &WorkerConfig{
		WorkerDatabaseURL: os.Getenv("WORKER_DATABASE_URL"),
		RedisAddr:         os.Getenv("REDIS_ADDR"),
		RedisPassword:     os.Getenv("REDIS_PASSWORD"),
		R2AccountID:       os.Getenv("R2_ACCOUNT_ID"),
		R2AccessKeyID:     os.Getenv("R2_ACCESS_KEY_ID"),
		R2SecretAccessKey: os.Getenv("R2_SECRET_ACCESS_KEY"),
		R2Bucket:          os.Getenv("R2_BUCKET"),
		R2Endpoint:        os.Getenv("R2_ENDPOINT"),
	}

	timeout, err := envDuration("TRANSCODE_TIMEOUT", 5*time.Minute)
	if err != nil {
		return nil, err
	}
	c.TranscodeTimeout = timeout

	// Issue #44 reconciliation cadence. Default 1h per the
	// issue's Action criteria; batch 100 users per tick to
	// avoid a thundering herd on a large backlog.
	ri, err := envDuration("RECONCILE_INTERVAL", time.Hour)
	if err != nil {
		return nil, err
	}
	c.ReconcileInterval = ri
	c.ReconcileBatch, err = envInt("RECONCILE_BATCH", 100)
	if err != nil {
		return nil, err
	}
	c.ReconcileDryRun = os.Getenv("RECONCILE_DRY_RUN") == "true"

	if err := requireFields(
		"WORKER_DATABASE_URL", c.WorkerDatabaseURL,
		"REDIS_ADDR", c.RedisAddr,
		"REDIS_PASSWORD", c.RedisPassword,
		"R2_ACCOUNT_ID", c.R2AccountID,
		"R2_ACCESS_KEY_ID", c.R2AccessKeyID,
		"R2_SECRET_ACCESS_KEY", c.R2SecretAccessKey,
		"R2_BUCKET", c.R2Bucket,
		"R2_ENDPOINT", c.R2Endpoint,
	); err != nil {
		return nil, err
	}

	return c, nil
}

// envDuration parses a duration env var, falling back to def
// when unset. A present-but-invalid value is reported as an
// error so a typo does not silently degrade behaviour.
func envDuration(name string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("invalid duration for %s=%q: %w", name, v, err)
	}
	return d, nil
}

// envInt parses an int env var, falling back to def when
// unset. Same fail-loud policy as envDuration: a
// present-but-invalid value is an error, and a
// non-positive value is rejected because every current
// caller uses it as a size/budget (never 0 or negative).
func envInt(name string, def int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("invalid int for %s=%q: %w", name, v, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("invalid int for %s=%q: must be > 0", name, v)
	}
	return n, nil
}

func envUUIDs(name string) ([]uuid.UUID, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	ids := make([]uuid.UUID, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := uuid.Parse(part)
		if err != nil {
			return nil, fmt.Errorf("invalid UUID in %s=%q: %w", name, part, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// requireFields returns the first missing field as a wrapped
// error. Pair-form: name, value, name, value, ... (variadic
// for clarity at call site).
func requireFields(kv ...string) error {
	if len(kv)%2 != 0 {
		return fmt.Errorf("requireFields: odd number of arguments (%d)", len(kv))
	}
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] == "" {
			return fmt.Errorf("missing required env var: %s", kv[i])
		}
	}
	return nil
}

// ParseIntFromEnv is a small helper exported for tests and
// future handlers. It returns def when unset and an error
// for malformed values.
func ParseIntFromEnv(name string, def int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("invalid int for %s=%q: %w", name, v, err)
	}
	return n, nil
}

// envDurationLenient parses a duration env var, falling back to def
// when unset OR invalid. A non-positive value is treated as invalid.
func envDurationLenient(name string, def time.Duration) time.Duration {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		fmt.Fprintf(os.Stderr, "warning: invalid duration for %s=%q, using default %s\n", name, v, def)
		return def
	}
	return d
}

// envIntLenient parses an int env var, falling back to def
// when unset OR invalid (K5: the search/feed limiter config
// must never crash the gateway - unlike envInt above, a
// present-but-invalid value is tolerated with a warning
// log). A non-positive value is treated as invalid.
func envIntLenient(name string, def int) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		fmt.Fprintf(os.Stderr, "warning: invalid int for %s=%q, using default %d\n", name, v, def)
		return def
	}
	return n
}

// envOr returns the env var value, or def when unset/blank.
func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
