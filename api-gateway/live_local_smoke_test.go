//go:build integration

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type localLiveVerifier struct{}

func (localLiveVerifier) CheckToken(_ context.Context, rawToken string) (string, error) {
	if rawToken == "" {
		return "", fmt.Errorf("empty token")
	}
	return rawToken, nil
}

func newLocalLiveRouter(t *testing.T) (*sql.DB, *shared.APIConfig, http.Handler) {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is required for the local live HTTP smoke")
	}
	sqlDB, err := shared.NewSQLDB(context.Background(), dsn, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	r2, err := shared.NewR2Client(context.Background(), shared.R2Config{
		AccountID: "smoke", AccessKeyID: "smoke", SecretAccessKey: "smoke",
		Bucket: "smoke", Endpoint: "https://example.invalid",
	})
	if err != nil {
		t.Fatal(err)
	}
	redisAddr := os.Getenv("REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = "127.0.0.1:56379"
	}
	queue := asynq.NewClient(asynq.RedisClientOpt{Addr: redisAddr})
	t.Cleanup(func() { _ = queue.Close() })
	mediaURL := os.Getenv("MEDIAMTX_API_URL")
	if mediaURL == "" {
		mediaURL = "http://127.0.0.1:1"
	}
	secret := os.Getenv("LIVE_AUTH_SECRET")
	if secret == "" {
		secret = "local-live-smoke-secret"
	}
	cfg := &shared.APIConfig{
		APIBaseURL:          "http://localhost",
		MediaTokenSecret:    "local-live-smoke-media-secret",
		MediaTokenTTL:       time.Hour,
		PresignUploadExpiry: time.Minute,
		DMInboxTTL:          168 * time.Hour,
		LiveEnabled:         true,
		LiveRTMPHost:        "127.0.0.1",
		LiveRTMPPort:        1935,
		LivePublicURL:       "http://127.0.0.1:18888",
		LiveTokenTTL:        time.Hour,
		MediaMTXAPIURL:      mediaURL,
		LiveAuthSecret:      secret,
	}
	return sqlDB, cfg, NewRouter(RouterDeps{
		Queries:      db.New(sqlDB),
		DB:           sqlDB,
		R2:           r2,
		Queue:        queue,
		Cfg:          cfg,
		AuthVerifier: localLiveVerifier{},
	})
}

func seedLocalLiveUser(t *testing.T, sqlDB *sql.DB, prefix string) db.User {
	t.Helper()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	user, err := db.New(sqlDB).CreateUser(context.Background(), db.CreateUserParams{
		ZitadelID: prefix + "-" + suffix,
		Username:  prefix + "_" + suffix,
	})
	if err != nil {
		t.Fatalf("seed live smoke user: %v", err)
	}
	t.Cleanup(func() {
		if _, err := sqlDB.ExecContext(context.Background(), "DELETE FROM users WHERE id = $1", user.ID); err != nil {
			t.Errorf("cleanup live smoke user: %v", err)
		}
	})
	return user
}

func TestLiveLocalHTTPSmoke(t *testing.T) {
	sqlDB, cfg, router := newLocalLiveRouter(t)
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/paths/list" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer mtx.Close()
	cfg.MediaMTXAPIURL = mtx.URL
	host := seedLocalLiveUser(t, sqlDB, "live_host")
	other := seedLocalLiveUser(t, sqlDB, "live_other")
	ts := httptest.NewServer(router)
	defer ts.Close()

	request := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		rec := httptest.NewRecorder()
		rec.Code = resp.StatusCode
		if _, err := rec.Body.ReadFrom(resp.Body); err != nil {
			t.Fatal(err)
		}
		return rec
	}

	if rec := request(http.MethodPost, "/api/live/streams", "", []byte(`{"title":"smoke"}`)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous create = %d: %s", rec.Code, rec.Body.String())
	}
	rec := request(http.MethodPost, "/api/live/streams", host.ZitadelID, []byte(`{"title":"Local live smoke"}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Data struct {
			Stream struct {
				ID        string `json:"id"`
				Path      string `json:"path"`
				Status    string `json:"status"`
				HLSURL    string `json:"hls_url"`
				WebRTCURL string `json:"webrtc_url"`
			} `json:"stream"`
			RTMPURL      string `json:"rtmp_url"`
			PublishToken string `json:"publish_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	streamID := created.Data.Stream.ID
	path := created.Data.Stream.Path
	if _, err := uuid.Parse(streamID); err != nil {
		t.Fatalf("stream id = %q: %v", streamID, err)
	}
	if !regexp.MustCompile(`^[a-z0-9_]{8,64}$`).MatchString(path) {
		t.Fatalf("invalid path %q", path)
	}
	if err := shared.VerifyLivePublishToken(created.Data.PublishToken, path, cfg.LiveAuthSecret); err != nil {
		t.Fatalf("created token: %v", err)
	}
	if !strings.HasSuffix(created.Data.Stream.HLSURL, "/hls/"+path+"/index.m3u8") ||
		!strings.HasSuffix(created.Data.Stream.WebRTCURL, "/"+path) ||
		!strings.HasSuffix(created.Data.RTMPURL, "/"+path) {
		t.Fatalf("invalid playback/publish URLs: %+v", created.Data)
	}

	authBody := func(action, token string) []byte {
		body, _ := json.Marshal(map[string]string{"action": action, "path": path, "token": token})
		return body
	}
	authPath := "/api/live/mediamtx/auth?secret=" + cfg.LiveAuthSecret
	if rec := request(http.MethodPost, "/api/live/mediamtx/auth?secret=wrong", "", authBody("read", "")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("callback wrong secret = %d", rec.Code)
	}
	if rec := request(http.MethodPost, authPath, "", authBody("read", "")); rec.Code != http.StatusOK {
		t.Fatalf("callback read = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodPost, authPath, "", authBody("publish", created.Data.PublishToken)); rec.Code != http.StatusOK {
		t.Fatalf("callback valid publish = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodPost, authPath, "", authBody("publish", "invalid")); rec.Code != http.StatusForbidden {
		t.Fatalf("callback invalid publish = %d", rec.Code)
	}

	if rec := request(http.MethodGet, "/api/live/streams", "", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), streamID) {
		t.Fatalf("public list = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodGet, "/api/live/streams/"+streamID, "", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), path) {
		t.Fatalf("public detail = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodPost, "/api/live/streams/"+streamID+"/stop", other.ZitadelID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner stop = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodPost, "/api/live/streams/"+streamID+"/stop", host.ZitadelID, nil); rec.Code != http.StatusOK {
		t.Fatalf("owner stop = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodPost, authPath, "", authBody("publish", created.Data.PublishToken)); rec.Code != http.StatusForbidden {
		t.Fatalf("publish after stop = %d", rec.Code)
	}
	if rec := request(http.MethodGet, "/api/live/streams", "", nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), streamID) {
		t.Fatalf("list after stop = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestStubLiveServer(t *testing.T) {
	if os.Getenv("LIVE_STUB_SERVER_ENABLED") != "1" {
		t.Skip("LIVE_STUB_SERVER_ENABLED=1 is required for the stub live server")
	}
	sqlDB, _, router := newLocalLiveRouter(t)
	host := seedLocalLiveUser(t, sqlDB, "live_stub")
	t.Logf("stub live host bearer token: %s", host.ZitadelID)
	addr := os.Getenv("LIVE_STUB_SERVER_ADDR")
	if addr == "" {
		addr = "0.0.0.0:18082"
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: router}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(listener) }()
	t.Logf("stub live server listening on %s", addr)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	select {
	case <-stop:
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			t.Fatal(err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Error(err)
	}
}
