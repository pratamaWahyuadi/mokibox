package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type routeTestVerifier struct{}

func (routeTestVerifier) CheckToken(context.Context, string) (string, error) {
	return "route-test-sub", nil
}

func newRouteTestRouter(t *testing.T, dmEnabled, marketplaceEnabled bool, liveEnabled ...bool) *echo.Echo {
	t.Helper()
	r2, err := shared.NewR2Client(context.Background(), shared.R2Config{
		AccountID:       "test-account",
		AccessKeyID:     "test-access",
		SecretAccessKey: "test-secret",
		Bucket:          "test-bucket",
		Endpoint:        "https://example.invalid",
	})
	if err != nil {
		t.Fatal(err)
	}
	queue := asynq.NewClient(asynq.RedisClientOpt{Addr: "127.0.0.1:6379"})
	t.Cleanup(func() { _ = queue.Close() })
	sqlDB := &sql.DB{}
	cfg := &shared.APIConfig{
		MediaTokenSecret:         "route-test-secret",
		MediaTokenTTL:            time.Hour,
		PresignUploadExpiry:      time.Minute,
		DME2EEEnabled:            dmEnabled,
		DMInboxTTL:               168 * time.Hour,
		MarketplaceEnabled:       marketplaceEnabled,
		LiveEnabled:              len(liveEnabled) > 0 && liveEnabled[0],
		LiveRTMPHost:             "live.example.test",
		LiveRTMPPort:             1935,
		LivePublicURL:            "https://live.example.test",
		LiveTokenTTL:             time.Hour,
		MediaMTXAPIURL:           "http://127.0.0.1:1",
		LiveAuthSecret:           "route-test-live-secret",
		DownloadURLTTL:           5 * time.Minute,
		DownloadRateLimitPerHour: 20,
	}
	return NewRouter(RouterDeps{
		Queries:           db.New(sqlDB),
		DB:                sqlDB,
		R2:                r2,
		Queue:             queue,
		Cfg:               cfg,
		AuthVerifier:      routeTestVerifier{},
		WebhookSigningKey: "route-test-signing-key",
	})
}

func TestMarketplaceRoutesFollowFeatureFlag(t *testing.T) {
	wantRoutes := []struct {
		method string
		path   string
	}{
		{"GET", "/api/marketplace/categories"},
		{"POST", "/api/marketplace/listings"},
		{"GET", "/api/marketplace/listings"},
		{"GET", "/api/marketplace/listings/:id"},
		{"PUT", "/api/marketplace/listings/:id"},
		{"PATCH", "/api/marketplace/listings/:id/status"},
		{"DELETE", "/api/marketplace/listings/:id"},
		{"GET", "/api/marketplace/me/listings"},
		{"POST", "/api/marketplace/listings/:id/images/upload-intent"},
		{"POST", "/api/marketplace/listings/:id/images/:image_id/confirm"},
		{"DELETE", "/api/marketplace/listings/:id/images/:image_id"},
		{"POST", "/api/marketplace/listings/:id/favorite"},
		{"DELETE", "/api/marketplace/listings/:id/favorite"},
		{"GET", "/api/marketplace/me/favorites"},
		{"POST", "/api/marketplace/listings/:id/report"},
		{"POST", "/api/marketplace/listings/:id/contact"},
		{"DELETE", "/api/marketplace/listings/:id/contact"},
	}
	for _, enabled := range []bool{false, true} {
		router := newRouteTestRouter(t, false, enabled)
		routes := make(map[string]bool)
		for _, route := range router.Routes() {
			routes[route.Method+" "+route.Path] = true
		}
		for _, want := range wantRoutes {
			key := want.method + " " + want.path
			if routes[key] != enabled {
				t.Fatalf("enabled=%v route %s present=%v", enabled, key, routes[key])
			}
		}
	}
}

func TestUnknownAPIRouteSkipsAuthAndRateLimit(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		router := newRouteTestRouter(t, enabled, false)
		for _, path := range []string{"/api/does-not-exist", "/api/dm/does-not-exist", "/api/marketplace/does-not-exist", "/api/live/does-not-exist"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("enabled=%v unknown route %s returned %d: %s", enabled, path, rec.Code, rec.Body.String())
			}
		}
	}

	router := newRouteTestRouter(t, false, true)
	req := httptest.NewRequest(http.MethodGet, "/api/marketplace/does-not-exist", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("marketplace-enabled unknown route returned %d: %s", rec.Code, rec.Body.String())
	}

	router = newRouteTestRouter(t, false, false, true)
	req = httptest.NewRequest(http.MethodGet, "/api/live/does-not-exist", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("live-enabled unknown route returned %d: %s", rec.Code, rec.Body.String())
	}
}

func TestDMRoutesFollowFeatureFlag(t *testing.T) {
	wantRoutes := []struct {
		method string
		path   string
	}{
		{"POST", "/api/dm/device"},
		{"POST", "/api/dm/device/one-time-keys"},
		{"GET", "/api/dm/users/:id/key-bundle"},
		{"POST", "/api/dm/messages"},
		{"GET", "/api/dm/inbox"},
		{"POST", "/api/dm/inbox/:message_id/ack"},
	}
	for _, enabled := range []bool{false, true} {
		router := newRouteTestRouter(t, enabled, false)
		routes := make(map[string]bool)
		for _, route := range router.Routes() {
			routes[route.Method+" "+route.Path] = true
			if strings.HasPrefix(route.Path, "/api") && strings.Contains(route.Path, "*") &&
				route.Method != echo.RouteNotFound {
				t.Fatalf("unexpected catch-all API route %s %s", route.Method, route.Path)
			}
		}
		for _, want := range wantRoutes {
			key := want.method + " " + want.path
			if routes[key] != enabled {
				t.Fatalf("enabled=%v route %s present=%v", enabled, key, routes[key])
			}
		}
	}
}

func TestLiveRoutesFollowFeatureFlag(t *testing.T) {
	wantRoutes := []struct {
		method string
		path   string
	}{
		{"POST", "/api/live/streams"},
		{"POST", "/api/live/streams/:id/stop"},
		{"GET", "/api/live/streams"},
		{"GET", "/api/live/streams/:id"},
		{"POST", "/api/live/mediamtx/auth"},
	}
	for _, enabled := range []bool{false, true} {
		router := newRouteTestRouter(t, false, false, enabled)
		routes := make(map[string]bool)
		for _, route := range router.Routes() {
			routes[route.Method+" "+route.Path] = true
		}
		for _, want := range wantRoutes {
			key := want.method + " " + want.path
			if routes[key] != enabled {
				t.Fatalf("enabled=%v route %s present=%v", enabled, key, routes[key])
			}
		}
	}
}

// TestAdminRoutesUseAdminPrefix pins the admin group prefix. An
// earlier wiring bug mounted the admin handlers directly on the
// authenticated /api group, which made DELETE /api/admin/videos/:id
// collide with (and silently replace) the public owner route.
func TestAdminRoutesUseAdminPrefix(t *testing.T) {
	router := newRouteTestRouter(t, false, false)
	routes := make(map[string]bool)
	for _, route := range router.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	want := []struct {
		method string
		path   string
	}{
		{"DELETE", "/api/admin/videos/:id"},
		{"DELETE", "/api/admin/comments/:id"},
		{"GET", "/api/admin/users/:id"},
		{"GET", "/api/admin/users/:id/videos"},
		{"GET", "/api/admin/videos/:id"},
		{"GET", "/api/admin/comments/:id"},
		{"POST", "/api/admin/users/:id/ban"},
		{"DELETE", "/api/admin/users/:id/ban"},
		{"GET", "/api/admin/ban-appeals"},
		{"GET", "/api/admin/ban-appeals/:id"},
		{"POST", "/api/admin/ban-appeals/:id/review"},
		{"GET", "/api/users/me/ban"},
		{"POST", "/api/users/me/ban-appeal"},
	}
	for _, w := range want {
		key := w.method + " " + w.path
		if !routes[key] {
			t.Errorf("admin route %s is not registered", key)
		}
	}
	// The public owner delete must stay on the unprefixed path.
	if !routes["DELETE /api/videos/:id"] {
		t.Error("public owner route DELETE /api/videos/:id is missing")
	}
}

// TestShareRoutesAcceptGetAndHead pins issue #145: link-preview
// bots and uptime monitors probe with HEAD, so both share routes
// must be registered for GET and HEAD.
func TestShareRoutesAcceptGetAndHead(t *testing.T) {
	router := newRouteTestRouter(t, false, false)
	routes := make(map[string]bool)
	for _, route := range router.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	for _, path := range []string{"/v/:id", "/v/:id/thumbnail"} {
		for _, method := range []string{"GET", "HEAD"} {
			if !routes[method+" "+path] {
				t.Errorf("route %s %s is not registered", method, path)
			}
		}
	}
}
