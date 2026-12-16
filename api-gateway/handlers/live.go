package handlers

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// liveStore is the subset of *db.Queries the live handlers
// need. Kept as an interface so tests can substitute a stub
// without a Postgres instance.
type liveStore interface {
	CreateLiveStream(ctx context.Context, arg db.CreateLiveStreamParams) (db.LiveStream, error)
	GetLiveStream(ctx context.Context, id uuid.UUID) (db.LiveStream, error)
	GetLiveStreamByPath(ctx context.Context, path string) (db.LiveStream, error)
	ListActiveLiveStreams(ctx context.Context, limit int32) ([]db.ListActiveLiveStreamsRow, error)
	ListRecentLiveStreams(ctx context.Context, limit int32) ([]db.ListRecentLiveStreamsRow, error)
	GetLiveStreamWithHost(ctx context.Context, id uuid.UUID) (db.GetLiveStreamWithHostRow, error)
	EndLiveStream(ctx context.Context, arg db.EndLiveStreamParams) (db.LiveStream, error)
}

// LiveHandler serves the live-streaming API and the
// MediaMTX auth callback. MediaMTX is the only consumer of
// MediaMTXAuth; it is never exposed through nginx.
type LiveHandler struct {
	Queries liveStore
	Cfg     *shared.APIConfig
	HTTP    *http.Client
	// Chat is optional; when LIVE_CHAT_ENABLED is on, every stream-ending path
	// (host stop, account lifecycle, abandoned sweep) publishes a stream_ended
	// event so connected chat clients switch to read-only immediately instead
	// of waiting for their next status poll.
	Chat *LiveChatHandler
}

const (
	liveBodyLimit             = 32 << 10
	liveStopVerificationDelay = 25 * time.Millisecond
)

// NewLiveHandler builds a LiveHandler and validates the
// configuration it depends on. Routes are only registered
// when LIVE_ENABLED=true, but the constructor still refuses
// an unusable config so a misconfigured deploy fails fast at
// boot rather than on the first broadcast.
func NewLiveHandler(q liveStore, cfg *shared.APIConfig) (*LiveHandler, error) {
	if q == nil {
		return nil, errors.New("live: nil queries")
	}
	if cfg == nil {
		return nil, errors.New("live: nil config")
	}
	if cfg.LiveAuthSecret == "" {
		return nil, errors.New("live: LIVE_AUTH_SECRET is required")
	}
	if cfg.MediaMTXAPIURL == "" {
		return nil, errors.New("live: MEDIAMTX_API_URL is required")
	}
	if cfg.LiveTokenTTL <= 0 {
		return nil, errors.New("live: LIVE_TOKEN_TTL must be > 0")
	}
	return &LiveHandler{
		Queries: q,
		Cfg:     cfg,
		HTTP:    &http.Client{Timeout: 2 * time.Second},
	}, nil
}

type createLiveStreamRequest struct {
	Title string `json:"title"`
}

type liveStreamJSON struct {
	ID          string     `json:"id"`
	HostUserID  string     `json:"host_user_id"`
	Path        string     `json:"path"`
	Title       string     `json:"title"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	Username    string     `json:"username,omitempty"`
	DisplayName string     `json:"display_name,omitempty"`
	IsLive      bool       `json:"is_live"`
	HLSURL      string     `json:"hls_url,omitempty"`
	WebRTCURL   string     `json:"webrtc_url,omitempty"`
	ReplayURL   string     `json:"replay_url,omitempty"`
}

type createLiveStreamResponse struct {
	Stream         liveStreamJSON `json:"stream"`
	RTMPURL        string         `json:"rtmp_url"`
	PublishToken   string         `json:"publish_token"`
	TokenExpiresAt time.Time      `json:"token_expires_at"`
}

// CreateStream issues a publish token bound to a freshly
// generated MediaMTX path. The host then points OBS (or any
// RTMP client) at rtmp_url with ?token=publish_token.
func (h *LiveHandler) CreateStream(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}

	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, liveBodyLimit)
	var req createLiveStreamRequest
	if err := c.Bind(&req); err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid JSON body"))
	}
	title := strings.TrimSpace(req.Title)
	if len([]rune(title)) > 140 {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError, "title is too long").
			WithDetails(shared.FieldError{Field: "title", Message: "must be at most 140 characters"}))
	}

	path, err := generateLivePath()
	if err != nil {
		slog.Error("generate live path failed", "err", err)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "generate stream path"))
	}

	stream, err := h.Queries.CreateLiveStream(c.Request().Context(), db.CreateLiveStreamParams{
		HostUserID: user.ID,
		Path:       path,
		Title:      title,
	})
	if err != nil {
		slog.Error("CreateLiveStream failed", "err", err, "user_id", user.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "create live stream"))
	}

	token, expiry, err := shared.NewLivePublishToken(stream.Path, h.Cfg.LiveAuthSecret, h.Cfg.LiveTokenTTL)
	if err != nil {
		slog.Error("NewLivePublishToken failed", "err", err, "stream_id", stream.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "issue publish token"))
	}

	return shared.RespondCreated(c, createLiveStreamResponse{
		Stream: liveStreamJSON{
			ID:          stream.ID.String(),
			HostUserID:  stream.HostUserID.String(),
			Path:        stream.Path,
			Title:       stream.Title,
			Status:      stream.Status,
			CreatedAt:   stream.CreatedAt,
			Username:    user.Username,
			DisplayName: user.DisplayName.String,
			IsLive:      false,
			HLSURL:      h.hlsURL(stream.Path),
			WebRTCURL:   h.webRTCURL(stream.Path),
			ReplayURL:   h.replayURL(stream.Path),
		},
		RTMPURL:        h.rtmpURL(stream.Path),
		PublishToken:   token,
		TokenExpiresAt: expiry.UTC(),
	})
}

// EndStream marks a stream ended. Only the host may stop it.
func (h *LiveHandler) EndStream(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	ctx := c.Request().Context()
	stream, err := h.Queries.EndLiveStream(ctx, db.EndLiveStreamParams{
		ID:         id,
		HostUserID: user.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		// Stop is idempotent for the owner. A previous call may
		// have ended the DB row but failed to disconnect the
		// publisher; loading the ended row lets this call retry
		// the MediaMTX kick instead of returning 404.
		stream, err = h.Queries.GetLiveStream(ctx, id)
		if err != nil || stream.HostUserID != user.ID || stream.Status != "ended" {
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				slog.Error("GetLiveStream during stop failed", "err", err, "stream_id", id, "user_id", user.ID)
				return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load ended live stream"))
			}
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
	} else if err != nil {
		slog.Error("EndLiveStream failed", "err", err, "stream_id", id, "user_id", user.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "end live stream"))
	}
	// Publish as soon as the row is known to be ended, before the publisher
	// kick. A failed kick still returns 503 for retry, but chat clients must
	// already switch to read-only instead of waiting for that retry.
	if h.Chat != nil {
		h.Chat.PublishStreamEnded(ctx, stream.ID)
	}
	if err := h.kickLivePathWithVerification(ctx, stream.Path); err != nil {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveStopIncomplete,
			"stream ended, but publisher disconnection failed; retry stop").
			WithCause(err).WithStatus(http.StatusServiceUnavailable))
	}
	return shared.RespondOK(c, map[string]any{
		"id":       stream.ID.String(),
		"status":   stream.Status,
		"ended_at": stream.EndedAt.Time.UTC(),
	})
}

// ListStreams returns recently created, not-ended streams.
// Liveness is resolved from MediaMTX in one API call; on
// failure every stream is reported as not live rather than
// failing the request.
func (h *LiveHandler) ListStreams(c echo.Context) error {
	limit := int32(50)
	if raw := c.QueryParam("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "limit must be between 1 and 100"))
		}
		limit = int32(n)
	}
	includeEnded := false
	if raw := c.QueryParam("include_ended"); raw != "" {
		var err error
		includeEnded, err = strconv.ParseBool(raw)
		if err != nil {
			return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "include_ended must be true or false"))
		}
	}
	var rows []db.ListActiveLiveStreamsRow
	if includeEnded {
		recent, err := h.Queries.ListRecentLiveStreams(c.Request().Context(), limit)
		if err != nil {
			slog.Error("ListRecentLiveStreams failed", "err", err)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "list live streams"))
		}
		rows = make([]db.ListActiveLiveStreamsRow, 0, len(recent))
		for _, r := range recent {
			rows = append(rows, db.ListActiveLiveStreamsRow(r))
		}
	} else {
		var err error
		rows, err = h.Queries.ListActiveLiveStreams(c.Request().Context(), limit)
		if err != nil {
			slog.Error("ListActiveLiveStreams failed", "err", err)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "list live streams"))
		}
	}
	live := h.livePaths(c.Request().Context())
	out := make([]liveStreamJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, liveStreamJSON{
			ID:          r.ID.String(),
			HostUserID:  r.HostUserID.String(),
			Path:        r.Path,
			Title:       r.Title,
			Status:      r.Status,
			CreatedAt:   r.CreatedAt,
			EndedAt:     nullTimePtr(r.EndedAt),
			Username:    r.Username,
			DisplayName: r.DisplayName.String,
			IsLive:      r.Status != "ended" && live[r.Path],
			HLSURL:      h.hlsURL(r.Path),
			WebRTCURL:   h.webRTCURL(r.Path),
			ReplayURL:   h.replayURL(r.Path),
		})
	}
	return shared.RespondOK(c, map[string]any{"streams": out})
}

// GetStream returns a single stream with its current
// liveness. Public: anyone with the id can watch.
func (h *LiveHandler) GetStream(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	row, err := h.Queries.GetLiveStreamWithHost(c.Request().Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		slog.Error("GetLiveStreamWithHost failed", "err", err, "stream_id", id)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load live stream"))
	}
	isLive := row.Status != "ended" && h.livePaths(c.Request().Context())[row.Path]
	return shared.RespondOK(c, map[string]any{
		"stream": liveStreamJSON{
			ID:          row.ID.String(),
			HostUserID:  row.HostUserID.String(),
			Path:        row.Path,
			Title:       row.Title,
			Status:      row.Status,
			CreatedAt:   row.CreatedAt,
			EndedAt:     nullTimePtr(row.EndedAt),
			Username:    row.Username,
			DisplayName: row.DisplayName.String,
			IsLive:      isLive,
			HLSURL:      h.hlsURL(row.Path),
			WebRTCURL:   h.webRTCURL(row.Path),
			ReplayURL:   h.replayURL(row.Path),
		},
	})
}

// mediamtxAuthRequest mirrors the JSON body MediaMTX posts
// to authHTTPAddress. Only the fields we use are modelled;
// unknown fields are ignored by encoding/json.
type mediamtxAuthRequest struct {
	User     string `json:"user"`
	Password string `json:"password"`
	Token    string `json:"token"`
	IP       string `json:"ip"`
	Action   string `json:"action"`
	Path     string `json:"path"`
	Protocol string `json:"protocol"`
	ID       string `json:"id"`
	Query    string `json:"query"`
}

// MediaMTXAuth is the authHTTPAddress callback. It is
// protected by a shared secret in the URL (never reachable
// from nginx) and:
//   - allows read and recorded playback for any path (streams are public)
//   - allows publish only for a known, not-ended path whose
//     token matches
//   - denies every other action
func (h *LiveHandler) MediaMTXAuth(c echo.Context) error {
	got := c.QueryParam("secret")
	if subtle.ConstantTimeCompare([]byte(got), []byte(h.Cfg.LiveAuthSecret)) != 1 {
		return c.NoContent(http.StatusUnauthorized)
	}
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, liveBodyLimit)
	var req mediamtxAuthRequest
	if err := c.Bind(&req); err != nil {
		return c.NoContent(http.StatusBadRequest)
	}
	switch req.Action {
	case "read", "playback":
		// Live reads and recorded playback are public; paths are unguessable.
		return c.NoContent(http.StatusOK)
	case "publish":
		token := req.Token
		if token == "" && req.Query != "" {
			if vals, err := url.ParseQuery(req.Query); err == nil {
				token = vals.Get("token")
			}
		}
		if req.Path == "" {
			return c.NoContent(http.StatusForbidden)
		}
		stream, err := h.Queries.GetLiveStreamByPath(c.Request().Context(), req.Path)
		if err != nil || stream.Status == "ended" {
			return c.NoContent(http.StatusForbidden)
		}
		if err := shared.VerifyLivePublishToken(token, req.Path, h.Cfg.LiveAuthSecret); err != nil {
			return c.NoContent(http.StatusForbidden)
		}
		return c.NoContent(http.StatusOK)
	default:
		return c.NoContent(http.StatusForbidden)
	}
}

type mediaMTXPath struct {
	Name   string `json:"name"`
	Ready  bool   `json:"ready"`
	Source struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"source"`
}

// livePaths returns the set of MediaMTX paths that are
// currently ready (publishing). A control-API failure
// degrades to an empty set so liveness is reported false
// instead of the whole list failing.
func (h *LiveHandler) livePaths(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	paths, err := h.mediaMTXPaths(ctx)
	if err != nil {
		slog.Warn("mediamtx paths request failed", "err", err)
		return out
	}
	for _, path := range paths {
		if path.Ready {
			out[path.Name] = true
		}
	}
	return out
}

func (h *LiveHandler) mediaMTXPaths(ctx context.Context) ([]mediaMTXPath, error) {
	base := strings.TrimRight(h.Cfg.MediaMTXAPIURL, "/") + "/v3/paths/list?itemsPerPage=1000"
	var out []mediaMTXPath
	for page := 0; ; page++ {
		endpoint := base + "&page=" + strconv.Itoa(page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		resp, err := h.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		var body struct {
			Items     []mediaMTXPath `json:"items"`
			PageCount int            `json:"pageCount"`
		}
		if resp.StatusCode == http.StatusOK {
			err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			err = fmt.Errorf("mediamtx paths returned %d", resp.StatusCode)
		}
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, body.Items...)
		if page+1 >= body.PageCount {
			return out, nil
		}
	}
}

// kickLivePathWithVerification performs a second disconnect pass shortly
// after the first. A publish callback that was already in flight when the DB
// row ended can otherwise finish just after the first pass and leave a live
// publisher behind. Retrying is idempotent and also covers an initially
// absent path.
func (h *LiveHandler) kickLivePathWithVerification(ctx context.Context, path string) error {
	if err := h.kickLivePath(ctx, path); err != nil {
		return err
	}
	timer := time.NewTimer(liveStopVerificationDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	return h.kickLivePath(ctx, path)
}

type liveHostLifecycleStore interface {
	ListLiveStreamPathsForHost(context.Context, uuid.UUID) ([]string, error)
	EndLiveStreamsForHost(context.Context, uuid.UUID) ([]uuid.UUID, error)
	ListAbandonedLiveStreams(context.Context) ([]db.ListAbandonedLiveStreamsRow, error)
	EndAbandonedLiveStreamPath(context.Context, string) (int64, error)
}

// StopStreamsForHost is idempotent. It ends every row first so new publish
// attempts are denied, then lists all paths (including already-ended rows)
// and disconnects current publishers. Listing after the end also includes a
// stream that was created concurrently with the lifecycle request, and a
// failed deactivation/delete can retry the kick instead of losing paths.
func (h *LiveHandler) StopStreamsForHost(ctx context.Context, hostUserID uuid.UUID) error {
	store, ok := h.Queries.(liveHostLifecycleStore)
	if !ok {
		return fmt.Errorf("live host lifecycle store is not configured")
	}
	endedIDs, err := store.EndLiveStreamsForHost(ctx, hostUserID)
	if err != nil {
		return fmt.Errorf("end host live streams: %w", err)
	}
	h.publishStreamEnded(ctx, endedIDs...)
	paths, err := store.ListLiveStreamPathsForHost(ctx, hostUserID)
	if err != nil {
		return fmt.Errorf("list host live paths: %w", err)
	}
	var errs []error
	for _, path := range paths {
		if err := h.kickLivePathWithVerification(ctx, path); err != nil {
			errs = append(errs, fmt.Errorf("kick live path %s: %w", path, err))
		}
	}
	// Catch a stream inserted while the kicks were in flight. Publish auth is
	// already denied for ended rows; this second end closes the remaining
	// create-during-delete window before the account row disappears.
	finalIDs, err := store.EndLiveStreamsForHost(ctx, hostUserID)
	if err != nil {
		errs = append(errs, fmt.Errorf("final end host live streams: %w", err))
	} else {
		h.publishStreamEnded(ctx, finalIDs...)
	}
	return errors.Join(errs...)
}

func (h *LiveHandler) publishStreamEnded(ctx context.Context, streamIDs ...uuid.UUID) {
	if h.Chat == nil {
		return
	}
	for _, id := range streamIDs {
		h.Chat.PublishStreamEnded(ctx, id)
	}
}

// SweepAbandonedStreams ends old streams that are no longer broadcasting.
// Liveness comes from MediaMTX (planning/03_schema.md:414-415): a row older
// than 24h may still be a legitimate long-running broadcast, so it is left
// alone while its path is ready. A row is only ended after its publisher has
// been kicked successfully; if the kick fails the row stays non-ended and a
// later sweep retries it instead of silently losing the path.
func (h *LiveHandler) SweepAbandonedStreams(ctx context.Context) (int, error) {
	store, ok := h.Queries.(liveHostLifecycleStore)
	if !ok {
		return 0, fmt.Errorf("live host lifecycle store is not configured")
	}
	candidates, err := store.ListAbandonedLiveStreams(ctx)
	if err != nil {
		return 0, fmt.Errorf("list abandoned live streams: %w", err)
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	// A failed MediaMTX request must NOT be interpreted as "all paths are
	// dead" and must not end any row.
	items, err := h.mediaMTXPaths(ctx)
	if err != nil {
		return 0, fmt.Errorf("check mediamtx liveness before abandon sweep: %w", err)
	}
	ready := make(map[string]bool, len(items))
	for _, item := range items {
		if item.Ready {
			ready[item.Name] = true
		}
	}
	var errs []error
	ended := 0
	for _, candidate := range candidates {
		if ready[candidate.Path] {
			continue
		}
		if err := h.kickLivePathWithVerification(ctx, candidate.Path); err != nil {
			errs = append(errs, fmt.Errorf("kick abandoned live path %s: %w", candidate.Path, err))
			continue
		}
		affected, err := store.EndAbandonedLiveStreamPath(ctx, candidate.Path)
		if err != nil {
			errs = append(errs, fmt.Errorf("end abandoned live path %s: %w", candidate.Path, err))
			continue
		}
		if affected == 0 {
			// Another stop/sweep ended the row while the kick was in flight;
			// that path owns the stream_ended publication.
			continue
		}
		h.publishStreamEnded(ctx, candidate.ID)
		ended++
	}
	return ended, errors.Join(errs...)
}

// kickLivePath disconnects the current publisher of path.
// MediaMTX's paths API identifies the source type and ID;
// using it avoids guessing whether the host chose RTMP, SRT,
// or WebRTC. An absent path is already stopped and therefore
// succeeds. A vanished connection (404) is also success.
func (h *LiveHandler) kickLivePath(ctx context.Context, path string) error {
	paths, err := h.mediaMTXPaths(ctx)
	if err != nil {
		return err
	}
	for _, candidate := range paths {
		if candidate.Name != path {
			continue
		}
		var resource string
		switch candidate.Source.Type {
		case "rtmpConn":
			resource = "rtmpconns"
		case "srtConn":
			resource = "srtconns"
		case "webRTCSession":
			resource = "webrtcsessions"
		case "rtspSession":
			resource = "rtspsessions"
		default:
			return fmt.Errorf("unsupported live source type %q", candidate.Source.Type)
		}
		if candidate.Source.ID == "" {
			return fmt.Errorf("live source %q has an empty id", candidate.Source.Type)
		}
		endpoint := strings.TrimRight(h.Cfg.MediaMTXAPIURL, "/") + "/v3/" + resource + "/kick/" + url.PathEscape(candidate.Source.ID)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
		if err != nil {
			return err
		}
		resp, err := h.HTTP.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
			return fmt.Errorf("mediamtx kick returned %d", resp.StatusCode)
		}
		return nil
	}
	return nil
}

func (h *LiveHandler) rtmpURL(path string) string {
	return "rtmp://" + h.Cfg.LiveRTMPHost + ":" + strconv.Itoa(h.Cfg.LiveRTMPPort) + "/" + path
}

func (h *LiveHandler) hlsURL(path string) string {
	return strings.TrimRight(h.Cfg.LivePublicURL, "/") + "/hls/" + path + "/index.m3u8"
}

func (h *LiveHandler) webRTCURL(path string) string {
	return strings.TrimRight(h.Cfg.LivePublicURL, "/") + "/" + path
}

// replayURL points at the MediaMTX recording list for this path. The
// list contains start/duration spans; the demo picks one and requests
// the MP4 from /playback/get. Keeping the URL in the API response means
// clients do not have to hardcode the playback host or path format
// (planning/04_api_contracts.md:246).
func (h *LiveHandler) replayURL(path string) string {
	return strings.TrimRight(h.Cfg.LivePublicURL, "/") + "/playback/list?path=" + url.QueryEscape(path)
}

func nullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

// generateLivePath returns a lowercase, unguessable
// MediaMTX path: "u" + 8 hex + "_" + 32 hex (42 chars),
// matching the live_streams.path CHECK constraint.
func generateLivePath() (string, error) {
	var b [20]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "u" + hex.EncodeToString(b[:4]) + "_" + hex.EncodeToString(b[4:]), nil
}
