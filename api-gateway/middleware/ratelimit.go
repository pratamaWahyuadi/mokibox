// Package middleware contains Echo middleware for the
// api-gateway. Keep this package focused on cross-cutting
// HTTP concerns: auth, rate limiting, request logging.
// Business logic belongs in api-gateway/handlers; data
// access belongs in shared/db (sqlc).
//
// ratelimit.go implements per-identity token-bucket rate
// limits using golang.org/x/time/rate (promoted from
// indirect to direct dependency in Fase 9). Two policies:
//
//   - RateLimitAuth: per-user. Applied AFTER
//     Authenticate inside the /api group so the key is
//     the verified *db.User's UUID. Auth-failure paths
//     (missing / malformed / invalid token) short-circuit
//     before this middleware runs, so an attacker cannot
//     exhaust a victim's limit by spamming invalid tokens
//     against their user id (the auth middleware never
//     stores the user).
//
//   - RateLimitWebhook: per-IP. Applied to the
//     /api/webhooks/zitadel endpoint only. The webhook
//     authenticates via HMAC (no JWT), so the only stable
//     identity is the caller IP (c.RealIP()).
//
// Both limiters share a sync.Map of *rate.Limiter keyed
// by string identity. Each entry also tracks lastSeen
// so a background janitor can evict entries that have
// not been touched in a configurable TTL - without
// eviction the map would grow unbounded for a service
// that has many transient users.
//
// On throttle the middleware responds with the canonical
// {error:{code:RATE_LIMITED,message:...}} envelope via
// shared.RespondError. Mapping to HTTP 429 happens in
// shared.ClassifyError because the shared.ErrRateLimited
// sentinel already maps to that status.
package middleware

import (
	"errors"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"golang.org/x/time/rate"

	"github.com/pratamaWahyuadi/mokibox/shared"
)

// rateLimiterEntry pairs a token-bucket Limiter with
// the wall-clock time of its most recent access. The
// janitor uses lastSeen to evict cold entries so the
// map does not grow without bound.
type rateLimiterEntry struct {
	limiter *rate.Limiter

	// mu protects lastSeen and, more importantly, makes eviction atomic with
	// Allow. Without it a sweeper could delete an entry just after a request
	// refreshed it, resetting that identity's bucket on the next request.
	mu       sync.Mutex
	lastSeen time.Time
}

// rateLimiterStore is the per-process map of identity
// to *rate.Limiter. It is safe for concurrent use; the
// embedded sync.Map provides the locking semantics, the
// janitor mutates entries from a single goroutine, and
// Allow calls are read-only after the initial LoadOrStore.
type rateLimiterStore struct {
	m sync.Map // map[string]*rateLimiterEntry

	// rate is the token refill rate; burst is the
	// bucket size. For RateLimitAuth we set
	// rate = 1.0 per second (60 per minute) and
	// burst = 60 so a freshly-observed user can do
	// up to 60 calls immediately then drain at 1/s.
	rate  rate.Limit
	burst int

	// ttl is the inactivity window after which an
	// entry is eligible for eviction. 10 minutes is
	// long enough that an active user's bucket survives
	// between requests, short enough that the map does
	// not accumulate dead users.
	ttl time.Duration
}

// newRateLimiterStore builds a store with the given
// refill rate, burst and TTL.
func newRateLimiterStore(r rate.Limit, burst int, ttl time.Duration) *rateLimiterStore {
	return &rateLimiterStore{rate: r, burst: burst, ttl: ttl}
}

// allow performs a token-bucket check for the given
// identity. The entry is created on first observation
// and its lastSeen is refreshed on every call. Returns
// false when the bucket is empty; the caller responds
// with 429.
func (s *rateLimiterStore) allow(identity string) bool {
	ok, _ := s.take(identity)
	return ok
}

// take is allow plus, on refusal, the time until the next token
// is available so the caller can send Retry-After.
func (s *rateLimiterStore) take(identity string) (bool, time.Duration) {
	for {
		v, ok := s.m.Load(identity)
		if !ok {
			// LoadOrStore so a concurrent first-touch shares one limiter.
			entry := &rateLimiterEntry{limiter: rate.NewLimiter(s.rate, s.burst)}
			v, _ = s.m.LoadOrStore(identity, entry)
		}
		entry := v.(*rateLimiterEntry)
		entry.mu.Lock()
		// A sweeper may have evicted this pointer while we waited for its lock.
		// Retry against the current map entry instead of consuming a token from
		// an orphaned bucket and allowing the next request a fresh full bucket.
		current, ok := s.m.Load(identity)
		if !ok || current != entry {
			entry.mu.Unlock()
			continue
		}
		now := time.Now()
		entry.lastSeen = now
		allowed := entry.limiter.AllowN(now, 1)
		var wait time.Duration
		if !allowed {
			missing := 1 - entry.limiter.TokensAt(now)
			wait = time.Duration(missing / float64(s.rate) * float64(time.Second))
		}
		entry.mu.Unlock()
		return allowed, wait
	}
}

// sweep removes entries whose lastSeen is older than the TTL. Entry locks
// make the freshness check and CompareAndDelete atomic with allow().
func (s *rateLimiterStore) sweep(now time.Time) {
	evicted := 0
	s.m.Range(func(key, value any) bool {
		entry := value.(*rateLimiterEntry)
		entry.mu.Lock()
		if now.Sub(entry.lastSeen) > s.ttl && s.m.CompareAndDelete(key, value) {
			evicted++
		}
		entry.mu.Unlock()
		return true
	})
	if evicted > 0 {
		slog.Info("api-gateway: rate-limit store sweep", "evicted", evicted, "ttl", s.ttl.String())
	}
}

// runJanitor blocks sweeping the store every interval.
// Sweep period is intentionally shorter than TTL so a
// cold entry is detected on the first sweep after its
// lastSeen crosses the boundary.
func (s *rateLimiterStore) runJanitor(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		s.sweep(time.Now())
	}
}

// RateLimitConfig bundles the knobs for both rate
// limit middlewares. The zero value is rejected by
// NewRateLimitAuth and NewRateLimitWebhook; both
// constructors require positive rate, burst, ttl
// and sweep interval.
type RateLimitConfig struct {
	// Rate is the refill rate. RateLimitAuth uses
	// 1 per second (60 per minute); RateLimitWebhook
	// uses 0.5 per second (30 per minute). Pass a
	// rate.Limit value (rate is a type alias for
	// float64 internally).
	Rate rate.Limit
	// Burst is the bucket size. Both middlewares use
	// the same value as the rate (in tokens) so a
	// freshly-observed identity can spend the entire
	// per-minute quota immediately, then drain at the
	// configured refill rate.
	Burst int
	// TTL is the inactivity window after which an
	// entry is eligible for eviction. 10 minutes by
	// default; longer is fine but bloats the map.
	TTL time.Duration
	// SweepInterval is how often the janitor runs.
	// Must be strictly less than TTL or entries will
	// not be evicted until the next sweep after expiry.
	SweepInterval time.Duration
}

// newStore wires the limiter store plus janitor. The
// caller (one of the two constructors below) must have
// validated cfg before calling.
func newStore(cfg RateLimitConfig) *rateLimiterStore {
	store := newRateLimiterStore(cfg.Rate, cfg.Burst, cfg.TTL)
	go store.runJanitor(cfg.SweepInterval)
	return store
}

// validate returns an error for any zero or negative
// field. Called from both constructors so the failure
// surfaces at main.go startup rather than silently
// no-oping under load.
func (c RateLimitConfig) validate() error {
	if c.Rate <= 0 {
		return errInvalidRateLimit
	}
	if c.Burst <= 0 {
		return errInvalidBurst
	}
	if c.TTL <= 0 {
		return errInvalidTTL
	}
	if c.SweepInterval <= 0 {
		return errInvalidSweep
	}
	return nil
}

// errInvalidRateLimit / errInvalidBurst / errInvalidTTL /
// errInvalidSweep are sentinel errors returned by
// RateLimitConfig.validate. They satisfy errors.Is so
// main.go can match with a single check.
var (
	errInvalidRateLimit = errRateLimit("rate must be > 0")
	errInvalidBurst     = errRateLimit("burst must be > 0")
	errInvalidTTL       = errRateLimit("ttl must be > 0")
	errInvalidSweep     = errRateLimit("sweep interval must be > 0")
)

type errRateLimit string

func (e errRateLimit) Error() string { return string(e) }

// setRetryAfter writes the header in whole seconds, rounded up
// and never below 1 so clients do not retry immediately.
func setRetryAfter(c echo.Context, wait time.Duration) {
	seconds := int64(math.Ceil(wait.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	c.Response().Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
}

// NewRateLimitAuth returns an Echo middleware that
// enforces a per-user token-bucket rate limit. It MUST
// be installed AFTER Authenticate in the chain so the
// verified user id is available on the context.
//
// Behaviour:
//
//   - Key = uuid.UUID of the user from
//     UserIDFromContext(c). When the user is missing
//     (which should not happen because Authenticate
//     runs first, but is checked for defence in depth)
//     we return 401 so the missing-auth case cannot
//     bypass the limit by spoofing an empty key.
//   - On throttle: respond with the canonical
//     {error:{code:RATE_LIMITED,message:...}} envelope
//     and HTTP 429 (mapping in shared.ClassifyError).
//
// rateLimitKeyFunc derives the bucket key for a request.
// A non-nil error is returned to the client via
// shared.RespondError and the request is not counted.
type rateLimitKeyFunc func(echo.Context) (string, error)

func NewRateLimitAuth(cfg RateLimitConfig) (echo.MiddlewareFunc, error) {
	return NewRateLimitAuthWithKey(cfg, func(c echo.Context) (string, error) {
		userID, ok := UserIDFromContext(c)
		if !ok || userID == uuid.Nil {
			return "", shared.Wrap(shared.ErrUnauthorized, "rate limit requires authenticated user")
		}
		return userID.String(), nil
	})
}

// NewRateLimitAuthWithKey is the generic token-bucket
// limiter keyed by keyFunc. NewRateLimitAuth (per user)
// and NewRateLimitOptionalAuth (per user, else per IP)
// are both built on it.
func NewRateLimitAuthWithKey(cfg RateLimitConfig, keyFunc rateLimitKeyFunc) (echo.MiddlewareFunc, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if keyFunc == nil {
		return nil, errors.New("rate limit key function is nil")
	}
	store := newStore(cfg)
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			key, err := keyFunc(c)
			if err != nil {
				return shared.RespondError(c, err)
			}
			if ok, wait := store.take(key); !ok {
				setRetryAfter(c, wait)
				return shared.RespondError(c, shared.Wrap(shared.ErrRateLimited, "rate limit exceeded"))
			}
			return next(c)
		}
	}, nil
}

// NewRateLimitWebhook returns an Echo middleware that
// enforces a per-IP token-bucket rate limit. It MUST
// be installed on the /api/webhooks/zitadel route only
// (the webhook authenticates via HMAC, not JWT, so the
// only stable caller identity is the source IP).
//
// Behaviour:
//
//   - Key = c.RealIP(). This does NOT apply the trusted-proxy
//     rules, so a caller in front of a proxy can rotate the
//     bucket by spoofing X-Forwarded-For. Use it only where the
//     caller is the direct peer (Zitadel webhook). Public
//     endpoints behind nginx must use NewRateLimitOptionalAuth
//     with TRUSTED_PROXY_CIDRS instead.
//   - On throttle: 429 RATE_LIMITED envelope, same as
//     NewRateLimitAuth.
func NewRateLimitWebhook(cfg RateLimitConfig) (echo.MiddlewareFunc, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	store := newStore(cfg)
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ip := c.RealIP()
			if ip == "" {
				// Empty RealIP should not happen for a
				// real TCP request, but if it does we
				// surface 401 rather than silently
				// bypass the limit.
				return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "rate limit requires source IP"))
			}
			if ok, wait := store.take(ip); !ok {
				setRetryAfter(c, wait)
				return shared.RespondError(c, shared.Wrap(shared.ErrRateLimited, "per-IP rate limit exceeded"))
			}
			return next(c)
		}
	}, nil
}
