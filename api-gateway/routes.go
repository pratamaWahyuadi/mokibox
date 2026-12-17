// Package api-gateway wires Echo routes for the
// public API. routes.go is the single source of truth
// for which URL paths the gateway exposes and which
// middleware protects them.
//
// Phase 3 issue B (commit phase-3.2) registered the
// user profile endpoints; phase 3 issue C extended
// routes.go with the Zitadel Actions V2 webhook
// (mounted OUTSIDE the auth group). Phase 4 added the
// upload-intent and confirm endpoints inside the auth
// group. Phase 6 issue A added the home feed behind
// the auth group; issue B added the video detail /
// status / playlist endpoints; issue C added the
// follow endpoints. The current full route set is:
//   - GET  /healthz                          (no auth)
//   - POST /api/webhooks/zitadel             (no JWT auth;
//     signature verified inside the handler)
//   - GET  /api/users/me                     (auth)
//   - PUT  /api/users/me                     (auth)
//   - PUT  /api/users/me/username            (auth; 7d cooldown)
//   - POST /api/users/me/avatar/upload-intent (auth)
//   - POST /api/users/me/avatar/confirm       (auth)
//   - GET  /api/users/:id                    (auth)
//   - GET  /api/users/:id/videos             (auth)
//   - POST /api/users/:id/follow             (auth)
//   - DELETE /api/users/:id/follow           (auth)
//   - GET  /api/users/:id/followers          (auth)
//   - GET  /api/users/:id/following          (auth)
//   - GET  /api/feed/home                    (auth OPTIONAL:
//     anonymous public timeline; valid token = personal;
//     invalid token = 401 fail-closed; combined per-user/
//     per-IP limiter)
//   - GET  /api/search                        (auth OPTIONAL,
//     same semantics as /api/feed/home)
//   - GET  /api/hashtags/search?q=             (auth OPTIONAL;
//     HASHTAGS_ENABLED)
//   - GET  /api/hashtags/trending              (auth OPTIONAL;
//     HASHTAGS_ENABLED)
//   - GET  /api/hashtags/:name                 (auth OPTIONAL;
//     HASHTAGS_ENABLED)
//   - GET  /api/hashtags/:name/videos          (auth OPTIONAL;
//     HASHTAGS_ENABLED)
//   - POST /api/videos/upload-intent         (auth)
//   - POST /api/videos/confirm               (auth)
//   - GET  /api/videos/:id                   (auth OPTIONAL:
//     anonymous public READY only; #120)
//   - GET  /api/videos/:id/status            (auth)
//   - GET  /api/videos/:id/playlist.m3u8     (auth+token)
//   - GET  /v/:id                            (no auth; OG HTML #120)
//   - GET  /v/:id/thumbnail                  (no auth; stable OG image #120)
//   - DELETE /api/videos/:id                 (auth, owner only)
//   - POST /api/videos/:id/like              (auth)
//   - DELETE /api/videos/:id/like            (auth)
//   - POST /api/videos/:id/view              (auth)
//   - POST /api/videos/:id/comments          (auth)
//   - GET  /api/videos/:id/comments          (auth)
//   - DELETE /api/comments/:id               (auth, owner only)
//   - POST /api/comments/:id/reply           (auth)
//   - GET  /api/notifications                (auth)
//   - PUT  /api/notifications/read-all       (auth)
//   - DELETE /api/users/me                   (auth)
//   - /api/marketplace/*                      (auth; MARKETPLACE_ENABLED)
//   - POST /api/chat/token                   (auth; CHAT_JWT_SECRET set)
//   - POST /api/chat/dm, /api/chat/resolve   (auth; CHAT_AS_TOKEN set)
//   - POST /api/dm/device                    (auth + feature flag)
//   - POST /api/dm/device/one-time-keys      (auth + feature flag)
//   - GET  /api/dm/users/:id/key-bundle      (auth + feature flag)
//   - POST /api/dm/messages                  (auth + feature flag)
//   - GET  /api/dm/inbox                     (auth + feature flag)
//   - POST /api/dm/inbox/:message_id/ack     (auth + feature flag)
//   - POST /api/dm/blocks/:id                 (auth + feature flag)
//   - DELETE /api/dm/blocks/:id               (auth + feature flag)
//   - POST /api/live/streams                  (auth; LIVE_ENABLED)
//   - POST /api/live/streams/:id/stop         (auth; LIVE_ENABLED)
//   - GET  /api/live/streams                  (no auth; LIVE_ENABLED)
//   - GET  /api/live/streams/:id              (no auth; LIVE_ENABLED)
//   - POST /api/live/mediamtx/auth            (URL secret; internal only)
//   - GET  /api/docs/swagger.json             (no auth; raw OpenAPI spec)
//   - GET  /api/docs/                         (no auth; minimal Swagger UI index)
//   - GET  /api/docs                          (no auth; same as above)
//
// Phase 9 finalises the global HTTP error handler, the
// body validator, and the production main.go that
// calls NewRouter.
package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"golang.org/x/time/rate"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/handlers"
	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// RouterDeps bundles the runtime dependencies that
// NewRouter needs to wire the HTTP layer. Each field
// corresponds to a long-lived client that has already
// been initialised and connected. Keeping the inputs
// flat (rather than taking a single fat struct) means
// main.go in phase 9 can assemble them inline without
// inventing a new config wrapper.
//
// DB is the single *sql.DB pool (via pgx stdlib);
// sufficient for both sqlc Queries and Queries.WithTx.
type RouterDeps struct {
	Queries *db.Queries
	DB      *sql.DB
	R2      *shared.R2Client
	Queue   *asynq.Client
	Cfg     *shared.APIConfig
	// AuthVerifier is the production TokenVerifier built
	// from the Zitadel issuer. Phase 9 will build it in
	// main.go via middleware.NewZitadelVerifier and pass
	// it in here. Tests can pass a stub that satisfies
	// middleware.TokenVerifier.
	AuthVerifier middleware.TokenVerifier
	// LiveChat is the optional chat handler. main.go builds it once so the
	// same instance serves HTTP and the retention janitor; tests may leave it
	// nil and NewRouter constructs one from Cfg.
	LiveChat *handlers.LiveChatHandler
	// WebhookSigningKey is the ZITADEL_TARGET_SIGNING_KEY
	// used to verify the HMAC on every Actions V2 call.
	// Kept as a separate field (not buried in Cfg) so
	// tests can inject a fixed key without depending on
	// the env loader.
	WebhookSigningKey string
}

// NewRouter returns a fully wired *echo.Echo with the
// phase-3 routes registered. It does not start the
// server; main.go is responsible for e.Start.
//
// The function does not own the dependencies it
// receives - the caller (main.go) is expected to keep
// the DB pool, Asynq client, etc. alive for the
// lifetime of the process and to close them on
// shutdown.
func NewRouter(d RouterDeps) *echo.Echo {
	e := echo.New()
	// nginx overwrites X-Real-IP with the immediate client address. Do not use
	// the default X-Forwarded-For extractor: clients can supply that header and
	// spoof their way around per-IP throttles. The gateway itself is not
	// published directly, so X-Real-IP is trusted only at this trusted edge.
	e.IPExtractor = echo.ExtractIPFromRealIPHeader()

	// Central HTTPErrorHandler safety net for Echo
	// framework errors (404, 405, body-bind failure)
	// and any error that reaches Echo without going
	// through shared.RespondError. See error_handler.go
	// for the full contract. Phase 3-8 handlers continue
	// to use shared.RespondError; this only catches what
	// slips past that path.
	e.HTTPErrorHandler = HTTPErrorHandler

	// Request body validator. Per LLD section 12
	// (Fase 9), wire go-playground/validator/v10 as the
	// Echo validator. Handlers that take a JSON body
	// call c.Validate(&req) after c.Bind(&req); failures
	// are translated by RequestValidator into the
	// canonical shared.APIError{CodeValidationError,
	// Details:[]FieldError} envelope. See
	// request_validator.go for the translation rules.
	e.Validator = NewRequestValidator()

	// Health probe (no auth, no auth middleware). Kept
	// trivial so the orchestrator's docker healthcheck
	// can hit it cheaply.
	e.GET("/healthz", handlers.HealthHandler)

	// Webhook: mounted on the root Echo (NOT under the
	// JWT auth group) because Actions V2 authenticates
	// the call via the ZITADEL-Signature HMAC header
	// rather than a Bearer token. Rate limiting lives
	// in phase 9 (middleware.RateLimitWebhook) - the
	// route is registered without it now so a future
	// commit can insert the middleware without touching
	// this file.
	wh := handlers.NewWebhookHandler(d.Queries, d.DB, d.Queue, d.WebhookSigningKey)
	webhookRateLimit, err := middleware.NewRateLimitWebhook(middleware.RateLimitConfig{
		Rate:          rate.Limit(0.5), // 30 per minute
		Burst:         30,
		TTL:           10 * time.Minute,
		SweepInterval: 5 * time.Minute,
	})
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewRateLimitWebhook: %v", err))
	}
	e.POST("/api/webhooks/zitadel", wh.Handle, webhookRateLimit)

	// Authenticated API group. Everything under /api/*
	// (except the webhook) requires a valid Zitadel JWT
	// and resolves to a *db.User on the Echo context.
	// A per-user rate limit (60/min, burst 60) is applied
	// AFTER Authenticate so the user id is available on
	// the context; auth-failure paths short-circuit before
	// the rate limit runs (an attacker cannot exhaust a
	// victim's bucket via invalid tokens).
	authRateLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
		Rate:          rate.Limit(1), // 60 per minute
		Burst:         60,
		TTL:           10 * time.Minute,
		SweepInterval: 5 * time.Minute,
	})
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewRateLimitAuth: %v", err))
	}
	authenticate := middleware.Authenticate(middleware.AuthenticateConfig{
		Verifier: d.AuthVerifier,
		Queries:  d.Queries,
	})
	api := e.Group("/api", authenticate, authRateLimit)

	// Fitur A (K1): auth-OPTIONAL middleware for the two
	// public read endpoints. Absent header -> anonymous;
	// present-but-invalid token -> 401 fail-closed (same
	// resolveUser as Authenticate; no weakening).
	authenticateOptional := middleware.AuthenticateOptional(middleware.AuthenticateConfig{
		Verifier: d.AuthVerifier,
		Queries:  d.Queries,
	})

	// Fitur A (K5): combined per-user/per-IP limiters for
	// /api/search and /api/feed/home. Refill rate comes
	// from env (SEARCH_RATE_LIMIT_PER_MIN default 60,
	// FEED_RATE_LIMIT_PER_MIN default 120); anonymous
	// bursts are fixed (15/40). Empty/invalid env values
	// fall back to the defaults without crashing.
	searchPerMin := middleware.DefaultSearchRateLimitPerMin
	feedPerMin := middleware.DefaultFeedRateLimitPerMin
	trustedProxyCIDRs := middleware.DefaultTrustedProxyCIDRs
	if d.Cfg != nil {
		if d.Cfg.SearchRateLimitPerMin > 0 {
			searchPerMin = d.Cfg.SearchRateLimitPerMin
		}
		if d.Cfg.FeedRateLimitPerMin > 0 {
			feedPerMin = d.Cfg.FeedRateLimitPerMin
		}
		if d.Cfg.TrustedProxyCIDRs != "" {
			trustedProxyCIDRs = d.Cfg.TrustedProxyCIDRs
		}
	}
	searchRateLimit, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
		Rate:          rate.Limit(float64(searchPerMin) / 60.0),
		Burst:         middleware.SearchRateLimitBurstAnon,
		TTL:           10 * time.Minute,
		SweepInterval: 5 * time.Minute,
	}, trustedProxyCIDRs)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewRateLimitOptionalAuth for search: %v", err))
	}
	feedRateLimit, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
		Rate:          rate.Limit(float64(feedPerMin) / 60.0),
		Burst:         middleware.FeedRateLimitBurstAnon,
		TTL:           10 * time.Minute,
		SweepInterval: 5 * time.Minute,
	}, trustedProxyCIDRs)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewRateLimitOptionalAuth for feed: %v", err))
	}

	// Issue #120: /api/videos/:id became auth-optional and the
	// public /v/* share surface is anonymous. Reuse the feed
	// rate/burst configuration but give it a separate bucket so
	// opening a share link cannot exhaust the home feed quota.
	detailRateLimit, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
		Rate:          rate.Limit(float64(feedPerMin) / 60.0),
		Burst:         middleware.FeedRateLimitBurstAnon,
		TTL:           10 * time.Minute,
		SweepInterval: 5 * time.Minute,
	}, trustedProxyCIDRs)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewRateLimitOptionalAuth for video detail: %v", err))
	}

	if d.Cfg != nil && d.Cfg.DME2EEEnabled {
		apiDelivery := e.Group("/api", authenticate)
		dmHandler, err := handlers.NewDMHandler(d.Queries, d.DB, d.Cfg.DMInboxTTL)
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewDMHandler: %v", err))
		}
		dmControlLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
			Rate:          rate.Limit(1.0 / 3.0),
			Burst:         20,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for DM control: %v", err))
		}
		dmDeliveryLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
			Rate:          rate.Limit(10),
			Burst:         120,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for DM delivery: %v", err))
		}
		dmKeyBundleLimit, err := middleware.NewRateLimitAuthWithKey(middleware.RateLimitConfig{
			Rate:          rate.Limit(0.2),
			Burst:         5,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		}, func(c echo.Context) (string, error) {
			userID, ok := middleware.UserIDFromContext(c)
			if !ok || userID == uuid.Nil {
				return "", shared.Wrap(shared.ErrUnauthorized, "rate limit requires authenticated user")
			}
			return "dm:key:" + userID.String() + ":" + c.Param("id"), nil
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuthWithKey for DM key bundle: %v", err))
		}
		dmControl := api.Group("/dm", dmControlLimit)
		dmDelivery := apiDelivery.Group("/dm", dmDeliveryLimit)
		dmControl.POST("/device", dmHandler.RegisterDevice)
		dmControl.POST("/device/one-time-keys", dmHandler.UploadOneTimeKeys)
		dmControl.GET("/users/:id/key-bundle", dmHandler.GetKeyBundle, dmKeyBundleLimit)
		dmControl.POST("/blocks/:id", dmHandler.BlockUser)
		dmControl.DELETE("/blocks/:id", dmHandler.UnblockUser)
		dmDelivery.POST("/messages", dmHandler.SendMessage)
		dmDelivery.GET("/inbox", dmHandler.PollInbox)
		dmDelivery.POST("/inbox/:message_id/ack", dmHandler.AcknowledgeMessage)
	}

	// Issue #131: Zitadel session -> Tuwunel login JWT. Off unless
	// CHAT_JWT_SECRET is set. Tight per-user limit: one exchange per login.
	if d.Cfg != nil && d.Cfg.ChatJWTSecret != "" {
		chatLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
			Rate:          rate.Limit(1.0 / 6.0), // 10 per minute
			Burst:         5,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for chat token: %v", err))
		}
		chatH := handlers.NewChatHandler(d.Cfg.ChatJWTSecret, d.Cfg.ChatJWTIssuer, d.Cfg.ChatJWTAudience, d.Cfg.ChatJWTTTL)
		api.POST("/chat/token", chatH.IssueToken, chatLimit)
	}

	// Chat DM by user id (Matrix application service). Off unless
	// CHAT_AS_TOKEN is set.
	if d.Cfg != nil && d.Cfg.ChatASToken != "" {
		chatDMLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
			Rate:          rate.Limit(20.0 / 60.0), // 20 per minute
			Burst:         20,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for chat dm: %v", err))
		}
		matrix, err := shared.NewMatrixClient(d.Cfg.ChatMatrixURL, d.Cfg.ChatASToken, d.Cfg.ChatServerName)
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewMatrixClient: %v", err))
		}
		chatDM, err := handlers.NewChatDMHandler(d.Queries, d.DB, matrix, d.R2, d.Cfg)
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewChatDMHandler: %v", err))
		}
		api.POST("/chat/dm", chatDM.StartDM, chatDMLimit)
		api.POST("/chat/resolve", chatDM.ResolveUsers, chatDMLimit)
	}

	uh, err := handlers.NewUserHandler(d.Queries, d.R2, d.Queue, d.Cfg)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewUserHandler: %v", err))
	}
	api.GET("/users/me", uh.GetMe)
	api.PUT("/users/me", uh.UpdateMe)
	api.PUT("/users/me/username", uh.UpdateUsername)
	api.GET("/users/:id", uh.GetUserProfile)
	api.GET("/users/:id/videos", uh.GetUserVideos)

	avatarH, err := handlers.NewAvatarHandler(d.Queries, d.R2, d.Queue, d.Cfg)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewAvatarHandler: %v", err))
	}
	api.POST("/users/me/avatar/upload-intent", avatarH.UploadIntent)
	api.POST("/users/me/avatar/confirm", avatarH.ConfirmUpload)

	// Phase 6.C: follow endpoints. POST/DELETE are
	// idempotent (FollowUser is ON CONFLICT DO
	// NOTHING; DeleteFollow silently no-ops). The
	// list endpoints honour the private-account
	// visibility rule (404, not 403).
	api.POST("/users/:id/follow", uh.FollowUser)
	api.DELETE("/users/:id/follow", uh.UnfollowUser)
	api.GET("/users/:id/followers", uh.ListFollowers)
	api.GET("/users/:id/following", uh.ListFollowing)

	// Phase 4: upload-intent + confirm. Both sit
	// inside the auth group so the *db.User on the
	// context is always populated. Constructor returns
	// an error if any dependency is missing; the
	// startup of main.go is responsible for surfacing
	// that error before the server begins accepting
	// traffic.
	vh, err := handlers.NewVideoHandler(d.Queries, d.DB, d.R2, d.Queue, d.Cfg)
	if err != nil {
		// We cannot return an error from NewRouter
		// (its signature is fixed by phase 3) so the
		// misconfiguration is surfaced via echo's
		// panic-on-startup path: log and let main.go
		// handle the missing-route by panicking before
		// serving. In practice main.go checks these
		// deps before calling NewRouter so the panic
		// here is unreachable but kept defensive.
		panic(fmt.Sprintf("api-gateway: NewVideoHandler: %v", err))
	}
	api.POST("/videos/upload-intent", vh.UploadIntent)
	api.POST("/videos/confirm", vh.ConfirmUpload)

	// Phase 6.A: home feed. Fitur A moves it OUT of the
	// auth group and makes auth OPTIONAL
	// (middleware.AuthenticateOptional): anonymous callers
	// get the public timeline, a valid token gets the
	// personal feed unchanged, a present-but-invalid token
	// is 401 fail-closed. The combined per-user/per-IP
	// limiter (K5) runs AFTER AuthenticateOptional so a
	// logged-in user is keyed per user id, not per IP.
	fh, err := handlers.NewFeedHandler(d.Queries, d.R2, d.Cfg)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewFeedHandler: %v", err))
	}
	e.GET("/api/feed/home", fh.HomeFeed, authenticateOptional, feedRateLimit)

	searchH, err := handlers.NewSearchHandler(d.Queries, d.R2, d.Cfg)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewSearchHandler: %v", err))
	}
	e.GET("/api/search", searchH.Search, authenticateOptional, searchRateLimit)

	// Hashtag read surface (issue #110). Auth OPTIONAL like
	// the feed/search: anonymous sees public videos only.
	// The handlers return 404 when HASHTAGS_ENABLED is off,
	// so the routes can be registered unconditionally.
	// Static /search and /trending are registered before the
	// :name routes so Echo's matcher cannot shadow them.
	hashtagH, err := handlers.NewHashtagHandler(d.Queries, d.R2, d.Cfg)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewHashtagHandler: %v", err))
	}
	e.GET("/api/hashtags/search", hashtagH.SearchHashtags, authenticateOptional, searchRateLimit)
	e.GET("/api/hashtags/trending", hashtagH.TrendingHashtags, authenticateOptional, feedRateLimit)
	e.GET("/api/hashtags/:name", hashtagH.GetHashtag, authenticateOptional, feedRateLimit)
	e.GET("/api/hashtags/:name/videos", hashtagH.ListHashtagVideos, authenticateOptional, feedRateLimit)

	// Phase 6.B: video read endpoints. All three
	// share the same VideoHandler from video.go.
	// - /videos/:id               - full VideoObject
	//                              (auth OPTIONAL since #120:
	//                              anonymous sees public READY
	//                              videos; per-viewer fields
	//                              stay false)
	// - /videos/:id/status        - processing status
	//                              (owner only)
	// - /videos/:id/playlist.m3u8 - signed HLS playlist
	//                              (auth OR media
	//                              token; returns raw
	//                              application/vnd.apple.mpegurl,
	//                              NOT the JSON envelope)
	e.GET("/api/videos/:id", vh.GetVideoDetail, authenticateOptional, detailRateLimit)
	api.GET("/videos/:id/status", vh.GetVideoStatus)
	// HLS playlist lives at the SAME path but registered
	// outside the /api group: the player (hls.js) fetches
	// it anonymously with a ?token= media token. The
	// Authenticate middleware on /api would otherwise
	// 401 any non-JWT request — and hls.js running in
	// the browser cannot attach Authorization headers
	// without breaking the R2 presigned signature
	// (SignedHeaders=host only — extra header = 400).
	// The handler itself still verifies either JWT or
	// ?token=; visibility rules apply to both.
	e.GET("/api/videos/:id/playlist.m3u8", vh.GetPlaylist,
		middleware.AuthenticateOptional(middleware.AuthenticateConfig{
			Verifier: d.AuthVerifier,
			Queries:  d.Queries,
		}),
		webhookRateLimit)

	// Issue #120: public video share surface. The canonical
	// share URL is <PUBLIC_WEB_URL>/v/:id (defaults to the API
	// host). Crawlers get escaped OG/Twitter HTML; humans are
	// redirected to the SPA by the page when PUBLIC_APP_URL is
	// set. The thumbnail endpoint exists so the og:image URL is
	// stable instead of an expiring R2 signature. Both routes
	// are anonymous and per-IP rate limited; failures are 404
	// with no metadata.
	//
	// HEAD is registered next to GET (#145): link-preview bots,
	// uptime monitors and CDNs probe with HEAD, and Go's server
	// drops the body for HEAD automatically.
	shareMethods := []string{http.MethodGet, http.MethodHead}
	e.Match(shareMethods, "/v/:id", vh.SharePage, detailRateLimit)
	e.Match(shareMethods, "/v/:id/thumbnail", vh.ShareThumbnail, detailRateLimit)

	// Phase 8.B: delete video (owner only). The
	// handler tombstones the row (status=DELETED +
	// deleted_at=NOW()) and enqueues cleanup:video
	// with ProcessIn(24h). 204 on success. Non-owner
	// gets 404 (anti-enumeration), missing video
	// also 404.
	api.DELETE("/videos/:id", vh.DeleteVideo)

	// Phase 7.A: like / unlike / view tracking.
	// Like and unlike mutate the denormalised
	// likes_count inside a tx (insert/delete +
	// counter + notification commit together).
	// Both are idempotent and return the current
	// counter. View tracking is a single atomic
	// increment with no per-user dedup
	// (FR-FEED-05). All three enforce the video
	// visibility rule (404 on unauthorised).
	sh, err := handlers.NewSocialHandler(d.Queries, d.DB, d.R2, d.Cfg)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewSocialHandler: %v", err))
	}
	api.POST("/videos/:id/like", sh.LikeVideo)
	api.DELETE("/videos/:id/like", sh.UnlikeVideo)
	api.POST("/videos/:id/view", sh.TrackView)

	// Phase 7.B: comments. Create + reply mutate
	// comments_count inside a tx; delete removes the
	// whole subtree and decrements by the recursive
	// count. The list endpoint applies the same video
	// visibility rule so a private video's comments
	// never leak (404 on unauthorised).
	api.POST("/videos/:id/comments", sh.CreateComment)
	api.GET("/videos/:id/comments", sh.ListComments)
	api.DELETE("/comments/:id", sh.DeleteComment)
	api.POST("/comments/:id/reply", sh.ReplyComment)

	// Phase 7.C: notification inbox. Read-only + a
	// single UPDATE, so the handler only needs
	// Queries (no *sql.DB). Payload is forwarded as
	// opaque JSON produced by the follow/like/comment
	// paths; this endpoint never inspects it.
	nh := handlers.NewNotificationHandler(d.Queries)
	api.GET("/notifications", nh.List)
	api.PUT("/notifications/read-all", nh.MarkAllRead)

	// Phase 8.A: self-service account deletion.
	// Single route, single tx, no R2 in the request
	// path (cleanup:objects is enqueued after the tx
	// commits, not before). 204 on success; the
	// tombstone keeps the UNIQUE(id) intact so a
	// stale JWT cannot create a fresh local row via
	// the get-or-create path.
	ah, err := handlers.NewAccountHandler(d.Queries, d.DB, d.Queue)
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewAccountHandler: %v", err))
	}
	api.DELETE("/users/me", ah.DeleteMe)

	marketplaceEnabled := d.Cfg != nil && d.Cfg.MarketplaceEnabled
	if marketplaceEnabled {
		mh, err := handlers.NewMarketplaceHandler(d.Queries, d.DB, d.R2, d.Cfg)
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewMarketplaceHandler: %v", err))
		}
		marketplaceWriteLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
			Rate:          rate.Limit(0.2), // 12 per minute
			Burst:         10,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for marketplace writes: %v", err))
		}
		marketplaceImageLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
			Rate:          rate.Limit(1), // 60 per minute; one listing can need 16+ image calls
			Burst:         30,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for marketplace images: %v", err))
		}
		marketplace := api.Group("/marketplace")
		marketplace.GET("/categories", mh.Categories)
		marketplace.POST("/listings", mh.CreateListing, marketplaceWriteLimit)
		marketplace.GET("/listings", mh.Browse)
		marketplace.GET("/listings/:id", mh.GetListing)
		marketplace.PUT("/listings/:id", mh.UpdateListing, marketplaceWriteLimit)
		marketplace.PATCH("/listings/:id/status", mh.UpdateListingStatus, marketplaceWriteLimit)
		marketplace.DELETE("/listings/:id", mh.DeleteListing, marketplaceWriteLimit)
		marketplace.GET("/me/listings", mh.MyListings)
		marketplace.GET("/users/:seller_user_id/listings", mh.SellerListings)
		marketplace.POST("/listings/:id/images/upload-intent", mh.UploadImageIntent, marketplaceImageLimit)
		marketplace.POST("/listings/:id/images/:image_id/confirm", mh.ConfirmImage, marketplaceImageLimit)
		marketplace.DELETE("/listings/:id/images/:image_id", mh.DeleteImage, marketplaceImageLimit)
		marketplace.POST("/listings/:id/images/:image_id/cover", mh.SetCoverImage, marketplaceImageLimit)
		marketplace.POST("/listings/:id/favorite", mh.Favorite, marketplaceWriteLimit)
		marketplace.DELETE("/listings/:id/favorite", mh.Unfavorite, marketplaceWriteLimit)
		marketplace.GET("/me/favorites", mh.MyFavorites)
		marketplace.POST("/listings/:id/report", mh.Report, marketplaceWriteLimit)
		marketplace.POST("/listings/:id/contact", mh.ContactSeller, marketplaceWriteLimit)
		marketplace.DELETE("/listings/:id/contact", mh.RevokeContact, marketplaceWriteLimit)
		marketplace.GET("/moderation/reports", mh.ListReports)
		marketplace.POST("/moderation/reports/:id/review", mh.ReviewReport, marketplaceWriteLimit)
	}

	// Live streaming (MediaMTX). Publishing is authenticated;
	// listing and watching are public so a shared link works
	// without a login. The MediaMTX auth callback is mounted
	// on the root Echo and protected by a URL secret; nginx
	// blocks it from the outside (see deploy/nginx/*.conf).
	liveEnabled := d.Cfg != nil && d.Cfg.LiveEnabled
	if liveEnabled {
		lh, err := handlers.NewLiveHandler(d.Queries, d.Cfg)
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewLiveHandler: %v", err))
		}
		// Account lifecycle paths use the same MediaMTX client so disabled or
		// deleted hosts cannot leave an orphaned publisher behind.
		wh.Live = lh
		ah.Live = lh
		liveWriteLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
			Rate:          rate.Limit(0.1), // 6 per minute
			Burst:         5,
			TTL:           10 * time.Minute,
			SweepInterval: 5 * time.Minute,
		})
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for live writes: %v", err))
		}
		// Live reads are public, so the limiter must not trust a
		// client-supplied X-Forwarded-For: nginx is the only proxy
		// allowed to set it (TRUSTED_PROXY_CIDRS). The optional-auth
		// limiter keys anonymous callers by that resolved IP and
		// authenticated callers by user id.
		liveReadLimit, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
			Rate: rate.Limit(2), Burst: 30, TTL: 10 * time.Minute, SweepInterval: 5 * time.Minute,
		}, trustedProxyCIDRs)
		if err != nil {
			panic(fmt.Sprintf("api-gateway: NewRateLimitOptionalAuth for live reads: %v", err))
		}
		api.POST("/live/streams", lh.CreateStream, liveWriteLimit)
		api.POST("/live/streams/:id/stop", lh.EndStream, liveWriteLimit)
		e.GET("/api/live/streams", lh.ListStreams, liveReadLimit)
		e.GET("/api/live/streams/:id", lh.GetStream, liveReadLimit)
		e.POST("/api/live/mediamtx/auth", lh.MediaMTXAuth)

		// Live chat (Centrifugo). Sending, moderation, and token minting are
		// disabled unless LIVE_CHAT_ENABLED=true; reading is possible with a
		// guest token so the history stays visible to anonymous viewers.
		if d.Cfg.LiveChatEnabled {
			lch := d.LiveChat
			if lch == nil {
				lch, err = handlers.NewLiveChatHandler(d.Queries, d.Cfg)
				if err != nil {
					panic(fmt.Sprintf("api-gateway: NewLiveChatHandler: %v", err))
				}
			}
			lh.Chat = lch
			chatTokenLimit, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
				Rate: rate.Limit(1), Burst: 20, TTL: 10 * time.Minute, SweepInterval: 5 * time.Minute,
			}, trustedProxyCIDRs)
			if err != nil {
				panic(fmt.Sprintf("api-gateway: NewRateLimitOptionalAuth for live chat token: %v", err))
			}
			chatSendLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
				Rate: rate.Limit(0.5), Burst: 10, TTL: 10 * time.Minute, SweepInterval: 5 * time.Minute,
			})
			if err != nil {
				panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for live chat send: %v", err))
			}
			// History and presence get their own looser limiters with
			// optional auth so logged-in viewers are keyed by user id and
			// anonymous viewers behind one NAT share only the anonymous IP
			// bucket. Presence polling every 10s from many tabs must not
			// exhaust the stream metadata read bucket.
			chatHistoryLimit, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
				Rate: rate.Limit(10), Burst: 60, TTL: 10 * time.Minute, SweepInterval: 5 * time.Minute,
			}, trustedProxyCIDRs)
			if err != nil {
				panic(fmt.Sprintf("api-gateway: NewRateLimitOptionalAuth for live chat history: %v", err))
			}
			chatPresenceLimit, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
				Rate: rate.Limit(5), Burst: 60, TTL: 10 * time.Minute, SweepInterval: 5 * time.Minute,
			}, trustedProxyCIDRs)
			if err != nil {
				panic(fmt.Sprintf("api-gateway: NewRateLimitOptionalAuth for live chat presence: %v", err))
			}
			// Moderation actions can burst during a spam raid: 5 rps with
			// burst 50 keeps a host/moderator responsive while still capping
			// abuse.
			chatModerateLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
				Rate: rate.Limit(5), Burst: 50, TTL: 10 * time.Minute, SweepInterval: 5 * time.Minute,
			})
			if err != nil {
				panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for live chat moderation: %v", err))
			}
			e.GET("/api/live/streams/:id/chat/token", lch.GetToken, authenticateOptional, chatTokenLimit)
			e.GET("/api/live/streams/:id/chat/messages", lch.ListMessages, authenticateOptional, chatHistoryLimit)
			e.GET("/api/live/streams/:id/chat/presence", lch.Presence, authenticateOptional, chatPresenceLimit)
			api.POST("/live/streams/:id/chat/messages", lch.SendMessage, chatSendLimit)
			api.DELETE("/live/streams/:id/chat/messages/:message_id", lch.DeleteMessage, chatModerateLimit)
			api.GET("/live/streams/:id/chat/bans", lch.ListBans, chatModerateLimit)
			api.POST("/live/streams/:id/chat/bans", lch.BanUser, chatModerateLimit)
			api.DELETE("/live/streams/:id/chat/bans/:user_id", lch.UnbanUser, chatModerateLimit)
		}
	}

	// Video download (issue #121). The 404/403/409 decision is made
	// by the handler (visibility-first). Rate limit is per authenticated
	// user and separate from feed/upload buckets.
	downloadPerHour := d.Cfg.DownloadRateLimitPerHour
	if downloadPerHour <= 0 {
		downloadPerHour = middleware.DefaultDownloadRateLimitPerHour
	}
	downloadRateLimit, err := middleware.NewRateLimitAuth(middleware.RateLimitConfig{
		Rate:          rate.Limit(float64(downloadPerHour) / 3600.0),
		Burst:         middleware.DownloadRateLimitBurst,
		TTL:           2 * time.Hour,
		SweepInterval: 10 * time.Minute,
	})
	if err != nil {
		panic(fmt.Sprintf("api-gateway: NewRateLimitAuth for video downloads: %v", err))
	}
	api.GET("/videos/:id/download", vh.DownloadVideo, downloadRateLimit)
	api.PATCH("/videos/:id/download-permission", vh.UpdateDownloadPermission)

	// Public API-contract docs: the raw OpenAPI spec and a
	// minimal Swagger UI index, mounted outside the auth
	// group so the contract is readable anonymously.
	// Spec lives in api-gateway/docs/swagger.json (go:embed
	// into docs.go), covering every route above.
	registerDocsRoutes(e, d.Cfg)

	notFound := func(c echo.Context) error { return echo.ErrNotFound }
	e.RouteNotFound("/api/*", notFound)
	if marketplaceEnabled {
		e.RouteNotFound("/api/marketplace/*", notFound)
	}
	if d.Cfg != nil && d.Cfg.DME2EEEnabled {
		e.RouteNotFound("/api/dm/*", notFound)
	}
	if liveEnabled {
		e.RouteNotFound("/api/live/*", notFound)
	}

	return e
}
