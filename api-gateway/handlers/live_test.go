package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type stubLiveStore struct {
	create      func(context.Context, db.CreateLiveStreamParams) (db.LiveStream, error)
	get         func(context.Context, uuid.UUID) (db.LiveStream, error)
	getByPath   func(context.Context, string) (db.LiveStream, error)
	list        func(context.Context, int32) ([]db.ListActiveLiveStreamsRow, error)
	listRecent  func(context.Context, int32) ([]db.ListRecentLiveStreamsRow, error)
	getWithHost func(context.Context, uuid.UUID) (db.GetLiveStreamWithHostRow, error)
	end         func(context.Context, db.EndLiveStreamParams) (db.LiveStream, error)
}

func (s stubLiveStore) CreateLiveStream(ctx context.Context, arg db.CreateLiveStreamParams) (db.LiveStream, error) {
	return s.create(ctx, arg)
}
func (s stubLiveStore) GetLiveStream(ctx context.Context, id uuid.UUID) (db.LiveStream, error) {
	return s.get(ctx, id)
}
func (s stubLiveStore) GetLiveStreamByPath(ctx context.Context, path string) (db.LiveStream, error) {
	return s.getByPath(ctx, path)
}
func (s stubLiveStore) ListActiveLiveStreams(ctx context.Context, limit int32) ([]db.ListActiveLiveStreamsRow, error) {
	return s.list(ctx, limit)
}
func (s stubLiveStore) ListRecentLiveStreams(ctx context.Context, limit int32) ([]db.ListRecentLiveStreamsRow, error) {
	if s.listRecent == nil {
		return nil, nil
	}
	return s.listRecent(ctx, limit)
}

func (s stubLiveStore) GetLiveStreamWithHost(ctx context.Context, id uuid.UUID) (db.GetLiveStreamWithHostRow, error) {
	return s.getWithHost(ctx, id)
}
func (s stubLiveStore) EndLiveStream(ctx context.Context, arg db.EndLiveStreamParams) (db.LiveStream, error) {
	return s.end(ctx, arg)
}

func liveTestCfg(apiURL string) *shared.APIConfig {
	return &shared.APIConfig{
		LiveEnabled:    true,
		LiveRTMPHost:   "live.test",
		LiveRTMPPort:   1935,
		LivePublicURL:  "https://live.test",
		LiveTokenTTL:   time.Hour,
		MediaMTXAPIURL: apiURL,
		LiveAuthSecret: "live-test-secret",
	}
}

func liveEcho(method, path string, h echo.HandlerFunc, user *db.User) *echo.Echo {
	e := echo.New()
	e.Add(method, path, func(c echo.Context) error {
		if user != nil {
			c.Set("auth.currentUser", user)
		}
		return h(c)
	})
	return e
}

func TestLiveCreateStreamIssuesVerifiableToken(t *testing.T) {
	userID := uuid.New()
	store := stubLiveStore{
		create: func(_ context.Context, arg db.CreateLiveStreamParams) (db.LiveStream, error) {
			return db.LiveStream{
				ID:         uuid.New(),
				HostUserID: arg.HostUserID,
				Path:       arg.Path,
				Title:      arg.Title,
				Status:     "created",
				CreatedAt:  time.Now(),
			}, nil
		},
	}
	cfg := liveTestCfg("http://127.0.0.1:1")
	h, err := NewLiveHandler(store, cfg)
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	user := &db.User{ID: userID, Username: "alice"}
	e := liveEcho(http.MethodPost, "/api/live/streams", h.CreateStream, user)

	req := httptest.NewRequest(http.MethodPost, "/api/live/streams", strings.NewReader(`{"title":"hello"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Data createLiveStreamResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.Stream.Title != "hello" {
		t.Fatalf("title = %q", env.Data.Stream.Title)
	}
	if !strings.Contains(env.Data.RTMPURL, env.Data.Stream.Path) {
		t.Fatalf("rtmp url %q missing path %q", env.Data.RTMPURL, env.Data.Stream.Path)
	}
	if err := shared.VerifyLivePublishToken(env.Data.PublishToken, env.Data.Stream.Path, cfg.LiveAuthSecret); err != nil {
		t.Fatalf("publish token does not verify: %v", err)
	}
}

func TestLiveCreateStreamRejectsLongTitle(t *testing.T) {
	h, err := NewLiveHandler(stubLiveStore{}, liveTestCfg("http://127.0.0.1:1"))
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	user := &db.User{ID: uuid.New()}
	e := liveEcho(http.MethodPost, "/api/live/streams", h.CreateStream, user)
	body, _ := json.Marshal(createLiveStreamRequest{Title: strings.Repeat("a", 141)})
	req := httptest.NewRequest(http.MethodPost, "/api/live/streams", bytes.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestLiveEndStreamNotFound(t *testing.T) {
	store := stubLiveStore{
		end: func(context.Context, db.EndLiveStreamParams) (db.LiveStream, error) {
			return db.LiveStream{}, sql.ErrNoRows
		},
		get: func(context.Context, uuid.UUID) (db.LiveStream, error) {
			return db.LiveStream{}, sql.ErrNoRows
		},
	}
	h, err := NewLiveHandler(store, liveTestCfg("http://127.0.0.1:1"))
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	e := liveEcho(http.MethodPost, "/api/live/streams/:id/stop", h.EndStream, &db.User{ID: uuid.New()})
	req := httptest.NewRequest(http.MethodPost, "/api/live/streams/"+uuid.New().String()+"/stop", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestLiveEndStreamKicksPublisherAndRetry(t *testing.T) {
	streamID := uuid.New()
	ownerID := uuid.New()
	path := "u12345678_abcdef0123456789abcdef01"
	sourceID := uuid.New()
	var kicks atomic.Int32
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v3/paths/list":
			_, _ = w.Write([]byte(`{"items":[{"name":"` + path + `","ready":true,"source":{"type":"rtmpConn","id":"` + sourceID.String() + `"}}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v3/rtmpconns/kick/"+sourceID.String():
			kicks.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mtx.Close()

	endCalls := 0
	ended := db.LiveStream{ID: streamID, HostUserID: ownerID, Path: path, Status: "ended", EndedAt: sql.NullTime{Time: time.Now(), Valid: true}}
	store := stubLiveStore{
		end: func(context.Context, db.EndLiveStreamParams) (db.LiveStream, error) {
			endCalls++
			if endCalls > 1 {
				return db.LiveStream{}, sql.ErrNoRows
			}
			return ended, nil
		},
		get: func(context.Context, uuid.UUID) (db.LiveStream, error) {
			return ended, nil
		},
	}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	e := liveEcho(http.MethodPost, "/api/live/streams/:id/stop", h.EndStream, &db.User{ID: ownerID})
	for attempt := 1; attempt <= 2; attempt++ {
		req := httptest.NewRequest(http.MethodPost, "/api/live/streams/"+streamID.String()+"/stop", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d: %s", attempt, rec.Code, rec.Body.String())
		}
	}
	// Each stop performs a primary kick plus a verification kick. Both the
	// original stop and the idempotent retry must reach the publisher, so four
	// calls total is the expected minimum; fewer would leave a publish race.
	if got := kicks.Load(); got != 4 {
		t.Fatalf("kick calls = %d, want 4", got)
	}
}

func TestLiveEndStreamFailureCanBeRetried(t *testing.T) {
	streamID := uuid.New()
	ownerID := uuid.New()
	path := "u12345678_abcdef0123456789abcdef01"
	var available atomic.Bool
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !available.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer mtx.Close()

	endCalls := 0
	ended := db.LiveStream{ID: streamID, HostUserID: ownerID, Path: path, Status: "ended", EndedAt: sql.NullTime{Time: time.Now(), Valid: true}}
	store := stubLiveStore{
		end: func(context.Context, db.EndLiveStreamParams) (db.LiveStream, error) {
			endCalls++
			if endCalls > 1 {
				return db.LiveStream{}, sql.ErrNoRows
			}
			return ended, nil
		},
		get: func(context.Context, uuid.UUID) (db.LiveStream, error) {
			return ended, nil
		},
	}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	e := liveEcho(http.MethodPost, "/api/live/streams/:id/stop", h.EndStream, &db.User{ID: ownerID})

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/live/streams/"+streamID.String()+"/stop", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), string(shared.CodeLiveStopIncomplete)) {
		t.Fatalf("failed kick status = %d: %s", rec.Code, rec.Body.String())
	}
	available.Store(true)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/live/streams/"+streamID.String()+"/stop", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("retry status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestLiveListStreamsDegradesWhenMediaMTXDown(t *testing.T) {
	path := "u12345678_abcdef0123456789abcdef01"
	store := stubLiveStore{
		list: func(context.Context, int32) ([]db.ListActiveLiveStreamsRow, error) {
			return []db.ListActiveLiveStreamsRow{{
				ID:         uuid.New(),
				HostUserID: uuid.New(),
				Path:       path,
				Status:     "created",
				CreatedAt:  time.Now(),
				Username:   "alice",
			}}, nil
		},
	}
	h, err := NewLiveHandler(store, liveTestCfg("http://127.0.0.1:1"))
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	e := liveEcho(http.MethodGet, "/api/live/streams", h.ListStreams, nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/live/streams", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Streams []liveStreamJSON `json:"streams"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Streams) != 1 || env.Data.Streams[0].IsLive {
		t.Fatalf("streams = %+v, want one non-live", env.Data.Streams)
	}
}

func TestLiveListStreamsMarksReadyPaths(t *testing.T) {
	path := "u12345678_abcdef0123456789abcdef01"
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/paths/list" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write([]byte(`{"pageCount":2,"items":[{"name":"` + path + `","ready":true}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"pageCount":2,"items":[]}`))
	}))
	defer mtx.Close()

	store := stubLiveStore{
		list: func(context.Context, int32) ([]db.ListActiveLiveStreamsRow, error) {
			return []db.ListActiveLiveStreamsRow{{
				ID: uuid.New(), HostUserID: uuid.New(), Path: path,
				Status: "created", CreatedAt: time.Now(), Username: "alice",
			}}, nil
		},
	}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	e := liveEcho(http.MethodGet, "/api/live/streams", h.ListStreams, nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/live/streams", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Streams []liveStreamJSON `json:"streams"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Streams) != 1 || !env.Data.Streams[0].IsLive {
		t.Fatalf("streams = %+v, want one live", env.Data.Streams)
	}
}

func TestLiveListStreamsIncludeEndedForReplay(t *testing.T) {
	path := "u12345678_abcdef0123456789abcdef01"
	store := stubLiveStore{
		listRecent: func(context.Context, int32) ([]db.ListRecentLiveStreamsRow, error) {
			return []db.ListRecentLiveStreamsRow{{
				ID: uuid.New(), HostUserID: uuid.New(), Path: path,
				Status: "ended", CreatedAt: time.Now(), Username: "alice",
			}}, nil
		},
	}
	h, err := NewLiveHandler(store, liveTestCfg("http://127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	e := liveEcho(http.MethodGet, "/api/live/streams", h.ListStreams, nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/live/streams?include_ended=true", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Streams []liveStreamJSON `json:"streams"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Streams) != 1 || env.Data.Streams[0].Status != "ended" || env.Data.Streams[0].IsLive {
		t.Fatalf("streams = %+v, want one ended non-live replay candidate", env.Data.Streams)
	}
	wantReplay := "https://live.test/playback/list?path=" + path
	if env.Data.Streams[0].ReplayURL != wantReplay {
		t.Fatalf("replay_url = %q, want %q", env.Data.Streams[0].ReplayURL, wantReplay)
	}
	bad := httptest.NewRecorder()
	e.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/api/live/streams?include_ended=perhaps", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid include_ended status = %d", bad.Code)
	}
}

func TestLiveMediaMTXAuth(t *testing.T) {
	path := "u12345678_abcdef0123456789abcdef01"
	secret := "live-test-secret"
	store := stubLiveStore{
		getByPath: func(_ context.Context, p string) (db.LiveStream, error) {
			if p != path {
				return db.LiveStream{}, sql.ErrNoRows
			}
			return db.LiveStream{Path: path, Status: "created"}, nil
		},
	}
	h, err := NewLiveHandler(store, liveTestCfg("http://127.0.0.1:1"))
	if err != nil {
		t.Fatalf("NewLiveHandler: %v", err)
	}
	e := liveEcho(http.MethodPost, "/api/live/mediamtx/auth", h.MediaMTXAuth, nil)

	post := func(query string, body mediamtxAuthRequest) int {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/live/mediamtx/auth?"+query, bytes.NewReader(raw))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	if got := post("secret=wrong", mediamtxAuthRequest{Action: "read"}); got != http.StatusUnauthorized {
		t.Fatalf("wrong secret = %d", got)
	}
	if got := post("secret="+secret, mediamtxAuthRequest{Action: "read"}); got != http.StatusOK {
		t.Fatalf("read = %d", got)
	}
	if got := post("secret="+secret, mediamtxAuthRequest{Action: "playback", Path: path}); got != http.StatusOK {
		t.Fatalf("playback = %d", got)
	}
	if got := post("secret="+secret, mediamtxAuthRequest{Action: "delete"}); got != http.StatusForbidden {
		t.Fatalf("unknown action = %d", got)
	}
	if got := post("secret="+secret, mediamtxAuthRequest{Action: "publish", Path: "unknown"}); got != http.StatusForbidden {
		t.Fatalf("publish unknown path = %d", got)
	}
	if got := post("secret="+secret, mediamtxAuthRequest{Action: "publish", Path: path}); got != http.StatusForbidden {
		t.Fatalf("publish without token = %d", got)
	}
	token, err := shared.SignLivePublishToken(path, secret, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if got := post("secret="+secret, mediamtxAuthRequest{Action: "publish", Path: path, Token: token}); got != http.StatusOK {
		t.Fatalf("publish valid token = %d", got)
	}
	if got := post("secret="+secret, mediamtxAuthRequest{Action: "publish", Path: path, Query: "token=" + token}); got != http.StatusOK {
		t.Fatalf("publish token in query = %d", got)
	}
}

type stubLiveLifecycleStore struct {
	stubLiveStore
	paths                []string
	abandoned            []db.ListAbandonedLiveStreamsRow
	endedForHost         [][]uuid.UUID
	endCalls             int
	endedAbandoned       []string
	endAbandonedErr      error
	endAbandonedAffected int64
}

func (s *stubLiveLifecycleStore) ListLiveStreamPathsForHost(context.Context, uuid.UUID) ([]string, error) {
	if s.endCalls == 0 {
		return nil, fmt.Errorf("paths listed before streams were ended")
	}
	return s.paths, nil
}
func (s *stubLiveLifecycleStore) EndLiveStreamsForHost(context.Context, uuid.UUID) ([]uuid.UUID, error) {
	idx := s.endCalls
	s.endCalls++
	if idx < len(s.endedForHost) {
		return s.endedForHost[idx], nil
	}
	return nil, nil
}
func (s *stubLiveLifecycleStore) ListAbandonedLiveStreams(context.Context) ([]db.ListAbandonedLiveStreamsRow, error) {
	if s.abandoned != nil {
		return s.abandoned, nil
	}
	rows := make([]db.ListAbandonedLiveStreamsRow, 0, len(s.paths))
	for _, path := range s.paths {
		rows = append(rows, db.ListAbandonedLiveStreamsRow{ID: uuid.New(), Path: path})
	}
	return rows, nil
}
func (s *stubLiveLifecycleStore) EndAbandonedLiveStreamPath(_ context.Context, path string) (int64, error) {
	if s.endAbandonedErr != nil {
		return 0, s.endAbandonedErr
	}
	s.endedAbandoned = append(s.endedAbandoned, path)
	if s.endAbandonedAffected != 0 {
		return s.endAbandonedAffected, nil
	}
	return 1, nil
}

func TestLiveStopStreamsForHostEndsBeforeKickAndRetriesEnd(t *testing.T) {
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer mtx.Close()
	store := &stubLiveLifecycleStore{paths: []string{"u12345678_abcdef0123456789abcdef01"}}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.StopStreamsForHost(context.Background(), uuid.New()); err != nil {
		t.Fatalf("StopStreamsForHost: %v", err)
	}
	if store.endCalls != 2 {
		t.Fatalf("EndLiveStreamsForHost calls = %d, want initial + final pass", store.endCalls)
	}
}

func TestLiveEndStreamPublishesStreamEndedWhenKickFails(t *testing.T) {
	streamID := uuid.New()
	ownerID := uuid.New()
	path := "u12345678_abcdef0123456789abcdef01"
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer mtx.Close()
	store := stubLiveStore{
		end: func(context.Context, db.EndLiveStreamParams) (db.LiveStream, error) {
			return db.LiveStream{
				ID: streamID, HostUserID: ownerID, Path: path, Status: "ended",
				EndedAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
			}, nil
		},
		get: func(context.Context, uuid.UUID) (db.LiveStream, error) { return db.LiveStream{}, sql.ErrNoRows },
	}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	pub := &fakeLiveChatPublisher{}
	h.Chat = testLiveChatHandler(t, &stubLiveChatStore{}, pub)
	e := liveEcho(http.MethodPost, "/api/live/streams/:id/stop", h.EndStream, &db.User{ID: ownerID})
	req := httptest.NewRequest(http.MethodPost, "/api/live/streams/"+streamID.String()+"/stop", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	if len(pub.published) != 1 {
		t.Fatalf("published events = %d, want 1", len(pub.published))
	}
	if pub.published[0]["channel"] != "live:"+streamID.String() {
		t.Errorf("channel = %v", pub.published[0]["channel"])
	}
	event, _ := pub.published[0]["data"].(map[string]any)
	if event["type"] != "stream_ended" {
		t.Errorf("event = %v, want stream_ended", event)
	}
}

func TestLiveStopStreamsForHostPublishesStreamEnded(t *testing.T) {
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer mtx.Close()
	firstID, finalID := uuid.New(), uuid.New()
	store := &stubLiveLifecycleStore{
		paths:        []string{"u12345678_abcdef0123456789abcdef01"},
		endedForHost: [][]uuid.UUID{{firstID}, {finalID}},
	}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	pub := &fakeLiveChatPublisher{}
	h.Chat = testLiveChatHandler(t, &stubLiveChatStore{}, pub)
	if err := h.StopStreamsForHost(context.Background(), uuid.New()); err != nil {
		t.Fatalf("StopStreamsForHost: %v", err)
	}
	if len(pub.published) != 2 {
		t.Fatalf("published events = %d, want 2", len(pub.published))
	}
	for i, wantID := range []uuid.UUID{firstID, finalID} {
		if pub.published[i]["channel"] != "live:"+wantID.String() {
			t.Errorf("event %d channel = %v, want live:%s", i, pub.published[i]["channel"], wantID)
		}
		event, _ := pub.published[i]["data"].(map[string]any)
		if event["type"] != "stream_ended" {
			t.Errorf("event %d = %v, want stream_ended", i, event)
		}
	}
}

func TestLiveSweepAbandonedStreamsPublishesStreamEnded(t *testing.T) {
	streamID := uuid.New()
	path := "u12345678_abcdef0123456789abcdef01"
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer mtx.Close()
	store := &stubLiveLifecycleStore{
		abandoned: []db.ListAbandonedLiveStreamsRow{{ID: streamID, Path: path}},
	}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	pub := &fakeLiveChatPublisher{}
	h.Chat = testLiveChatHandler(t, &stubLiveChatStore{}, pub)
	ended, err := h.SweepAbandonedStreams(context.Background())
	if err != nil || ended != 1 {
		t.Fatalf("SweepAbandonedStreams = %d, err=%v", ended, err)
	}
	if len(pub.published) != 1 {
		t.Fatalf("published events = %d, want 1", len(pub.published))
	}
	if pub.published[0]["channel"] != "live:"+streamID.String() {
		t.Errorf("channel = %v, want live:%s", pub.published[0]["channel"], streamID)
	}
	event, _ := pub.published[0]["data"].(map[string]any)
	if event["type"] != "stream_ended" {
		t.Errorf("event = %v, want stream_ended", event)
	}
}

func TestLiveSweepAbandonedStreamsKicksReturnedPaths(t *testing.T) {
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer mtx.Close()
	store := &stubLiveLifecycleStore{paths: []string{"u12345678_abcdef0123456789abcdef01"}}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	ended, err := h.SweepAbandonedStreams(context.Background())
	if err != nil || ended != 1 {
		t.Fatalf("SweepAbandonedStreams = %d, err=%v", ended, err)
	}
	if len(store.endedAbandoned) != 1 {
		t.Fatalf("ended paths = %v, want the kicked path", store.endedAbandoned)
	}
}

func TestLiveSweepAbandonedStreamsKeepsReadyLongBroadcast(t *testing.T) {
	path := "u12345678_abcdef0123456789abcdef01"
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"name":"` + path + `","ready":true}],"pageCount":1}`))
	}))
	defer mtx.Close()
	store := &stubLiveLifecycleStore{paths: []string{path}}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	ended, err := h.SweepAbandonedStreams(context.Background())
	if err != nil || ended != 0 {
		t.Fatalf("SweepAbandonedStreams = %d, err=%v", ended, err)
	}
	if len(store.endedAbandoned) != 0 {
		t.Fatalf("ended paths = %v, want none for a ready broadcast", store.endedAbandoned)
	}
}

func TestLiveSweepAbandonedStreamsRetriesFailedKick(t *testing.T) {
	path := "u12345678_abcdef0123456789abcdef01"
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"name":"` + path + `","ready":false,"source":{"type":"rtmpConn","id":"conn-1"}}],"pageCount":1}`))
	}))
	defer mtx.Close()
	store := &stubLiveLifecycleStore{paths: []string{path}}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	ended, err := h.SweepAbandonedStreams(context.Background())
	if err == nil {
		t.Fatal("failed kick must be reported so a later sweep retries")
	}
	if ended != 0 || len(store.endedAbandoned) != 0 {
		t.Fatalf("ended=%d paths=%v, want row left non-ended for retry", ended, store.endedAbandoned)
	}
}

func TestLiveSweepAbandonedStreamsSkipsWhenMediaMTXUnavailable(t *testing.T) {
	mtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer mtx.Close()
	store := &stubLiveLifecycleStore{paths: []string{"u12345678_abcdef0123456789abcdef01"}}
	h, err := NewLiveHandler(store, liveTestCfg(mtx.URL))
	if err != nil {
		t.Fatal(err)
	}
	ended, err := h.SweepAbandonedStreams(context.Background())
	if err == nil {
		t.Fatal("MediaMTX failure must not be treated as all paths dead")
	}
	if ended != 0 || len(store.endedAbandoned) != 0 {
		t.Fatalf("ended=%d paths=%v, want no DB change", ended, store.endedAbandoned)
	}
}
