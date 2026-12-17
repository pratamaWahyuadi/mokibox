package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// ---------------------------------------------------------------------------
// In-memory store + publisher. The handler keeps its own authorization
// decisions, so these tests exercise the real middleware in front of it.
// ---------------------------------------------------------------------------

type stubLiveChatStore struct {
	stream   db.LiveStream
	user     db.User
	existing *db.LiveChatMessage
	listed   []db.LiveChatMessage
	ban      *db.LiveChatBan
	bans     []db.ListActiveLiveChatBansRow

	insertedCalls  int
	inserted       db.LiveChatMessage
	softDeleted    *db.LiveChatMessage
	upserted       *db.LiveChatBan
	deletedBans    int
	bulkDeletedIDs []int64
	bulkDeleteArgs []db.SoftDeleteLiveChatMessagesByUserParams
	bulkDeleteErr  error

	purgeMessageCalls []db.DeleteOldLiveChatMessagesParams
	purgeBanCalls     []db.DeleteOldLiveChatBansParams
	purgeMessages     int64
	purgeBans         int64
}

func (s *stubLiveChatStore) GetLiveStream(context.Context, uuid.UUID) (db.LiveStream, error) {
	if s.stream.ID == uuid.Nil {
		return db.LiveStream{}, sql.ErrNoRows
	}
	return s.stream, nil
}

func (s *stubLiveChatStore) GetUserByID(context.Context, uuid.UUID) (db.User, error) {
	if s.user.ID == uuid.Nil {
		return db.User{}, sql.ErrNoRows
	}
	return s.user, nil
}

func (s *stubLiveChatStore) GetLiveChatMessageByClientID(context.Context, db.GetLiveChatMessageByClientIDParams) (db.LiveChatMessage, error) {
	if s.existing == nil {
		return db.LiveChatMessage{}, sql.ErrNoRows
	}
	return *s.existing, nil
}

func (s *stubLiveChatStore) InsertLiveChatMessage(_ context.Context, arg db.InsertLiveChatMessageParams) (db.LiveChatMessage, error) {
	s.insertedCalls++
	if s.existing != nil {
		return db.LiveChatMessage{}, sql.ErrNoRows
	}
	s.inserted = db.LiveChatMessage{
		ID:             42,
		StreamID:       arg.StreamID,
		UserID:         uuid.NullUUID{UUID: arg.UserID, Valid: true},
		AuthorName:     arg.AuthorName,
		AuthorUsername: arg.AuthorUsername,
		AuthorRole:     arg.AuthorRole,
		Body:           arg.Body,
		ClientMsgID:    arg.ClientMsgID,
		CreatedAt:      time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
	}
	return s.inserted, nil
}

func (s *stubLiveChatStore) MarkLiveChatMessagePublished(_ context.Context, arg db.MarkLiveChatMessagePublishedParams) (db.LiveChatMessage, error) {
	row := s.inserted
	row.ID = arg.ID
	row.PublishedAt = sql.NullTime{Time: time.Date(2026, 12, 12, 10, 0, 1, 0, time.UTC), Valid: true}
	s.inserted = row
	return row, nil
}

func (s *stubLiveChatStore) ListLiveChatMessages(context.Context, db.ListLiveChatMessagesParams) ([]db.LiveChatMessage, error) {
	return s.listed, nil
}

func (s *stubLiveChatStore) GetLiveChatMessage(context.Context, db.GetLiveChatMessageParams) (db.LiveChatMessage, error) {
	return db.LiveChatMessage{}, sql.ErrNoRows
}

func (s *stubLiveChatStore) SoftDeleteLiveChatMessage(_ context.Context, arg db.SoftDeleteLiveChatMessageParams) (db.LiveChatMessage, error) {
	row := db.LiveChatMessage{
		ID:        arg.ID,
		StreamID:  arg.StreamID,
		DeletedAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
		DeletedBy: arg.DeletedBy,
	}
	s.softDeleted = &row
	return row, nil
}

func (s *stubLiveChatStore) SoftDeleteLiveChatMessagesByUser(_ context.Context, arg db.SoftDeleteLiveChatMessagesByUserParams) ([]int64, error) {
	s.bulkDeleteArgs = append(s.bulkDeleteArgs, arg)
	if s.bulkDeleteErr != nil {
		return nil, s.bulkDeleteErr
	}
	return s.bulkDeletedIDs, nil
}

func (s *stubLiveChatStore) GetActiveLiveChatBan(context.Context, db.GetActiveLiveChatBanParams) (db.LiveChatBan, error) {
	if s.ban == nil {
		return db.LiveChatBan{}, sql.ErrNoRows
	}
	if s.ban.ExpiresAt.Valid && !s.ban.ExpiresAt.Time.After(time.Now()) {
		return db.LiveChatBan{}, sql.ErrNoRows
	}
	return *s.ban, nil
}

func (s *stubLiveChatStore) UpsertLiveChatBan(_ context.Context, arg db.UpsertLiveChatBanParams) (db.LiveChatBan, error) {
	ban := db.LiveChatBan{
		StreamID:  arg.StreamID,
		UserID:    arg.UserID,
		CreatedBy: arg.CreatedBy,
		Reason:    arg.Reason,
		CreatedAt: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
		ExpiresAt: arg.ExpiresAt,
	}
	s.upserted = &ban
	return ban, nil
}

func (s *stubLiveChatStore) ListActiveLiveChatBans(context.Context, uuid.UUID) ([]db.ListActiveLiveChatBansRow, error) {
	return s.bans, nil
}

func (s *stubLiveChatStore) DeleteLiveChatBan(context.Context, db.DeleteLiveChatBanParams) error {
	s.deletedBans++
	return nil
}

func (s *stubLiveChatStore) DeleteOldLiveChatMessages(_ context.Context, arg db.DeleteOldLiveChatMessagesParams) (int64, error) {
	s.purgeMessageCalls = append(s.purgeMessageCalls, arg)
	return s.purgeMessages, nil
}

func (s *stubLiveChatStore) DeleteOldLiveChatBans(_ context.Context, arg db.DeleteOldLiveChatBansParams) (int64, error) {
	s.purgeBanCalls = append(s.purgeBanCalls, arg)
	return s.purgeBans, nil
}

type fakeLiveChatPublisher struct {
	published  []map[string]any
	publishErr error
	statsCalls int
	clients    int
	users      int
}

func (f *fakeLiveChatPublisher) Publish(_ context.Context, channel string, data any) error {
	f.published = append(f.published, map[string]any{"channel": channel, "data": data})
	return f.publishErr
}

func (f *fakeLiveChatPublisher) PresenceStats(context.Context, string) (int, int, error) {
	f.statsCalls++
	return f.clients, f.users, nil
}

// ---------------------------------------------------------------------------
// Harness.
// ---------------------------------------------------------------------------

const testLiveChatTokenSecret = "01234567890123456789012345678901"

func testLiveChatConfig() *shared.APIConfig {
	return &shared.APIConfig{
		LiveEnabled:           true,
		LiveChatEnabled:       true,
		CentrifugoAPIURL:      "http://centrifugo:8001",
		CentrifugoWSURL:       "wss://api.example.test/centrifugo/connection/websocket",
		CentrifugoAPIKey:      "test-api-key",
		CentrifugoTokenSecret: testLiveChatTokenSecret,
		LiveChatTokenTTL:      time.Hour,
		LiveChatRetention:     168 * time.Hour,
		LiveChatPresenceTTL:   5 * time.Second,
	}
}

func testLiveChatHandler(t *testing.T, store *stubLiveChatStore, pub *fakeLiveChatPublisher) *LiveChatHandler {
	t.Helper()
	h, err := NewLiveChatHandlerWithPublisher(store, testLiveChatConfig(), pub)
	if err != nil {
		t.Fatalf("NewLiveChatHandlerWithPublisher: %v", err)
	}
	return h
}

func liveChatEcho(h *LiveChatHandler, user *db.User, optional bool, method, path string, handler echo.HandlerFunc) *echo.Echo {
	e := echo.New()
	cfg := middleware.AuthenticateConfig{Verifier: testVerifier{sub: "test-sub"}}
	if user != nil {
		cfg.Queries = testUserStore{user: *user}
	}
	if optional {
		e.Use(middleware.AuthenticateOptional(cfg))
	} else {
		e.Use(middleware.Authenticate(cfg))
	}
	e.Add(method, path, handler)
	return e
}

func liveChatRequest(e *echo.Echo, method, target, body string, auth bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	if auth {
		req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func liveChatStream() db.LiveStream {
	return db.LiveStream{
		ID:         testVideoID,
		HostUserID: testOwnerID,
		Path:       "stream-path",
		Title:      "Live",
		Status:     "created",
	}
}

// ---------------------------------------------------------------------------
// Invalid stream id.
// ---------------------------------------------------------------------------

func TestLiveChatInvalidStreamIDWritesOneValidationEnvelope(t *testing.T) {
	viewer := viewerUser()
	h := testLiveChatHandler(t, &stubLiveChatStore{}, &fakeLiveChatPublisher{})
	banTarget := uuid.NewString()

	tests := []struct {
		name     string
		method   string
		route    string
		target   string
		body     string
		handler  echo.HandlerFunc
		optional bool
	}{
		{"token", http.MethodGet, "/api/live/streams/:id/chat/token", "/api/live/streams/abc/chat/token", "", h.GetToken, true},
		{"history", http.MethodGet, "/api/live/streams/:id/chat/messages", "/api/live/streams/abc/chat/messages", "", h.ListMessages, true},
		{"presence", http.MethodGet, "/api/live/streams/:id/chat/presence", "/api/live/streams/abc/chat/presence", "", h.Presence, true},
		{"send", http.MethodPost, "/api/live/streams/:id/chat/messages", "/api/live/streams/abc/chat/messages", `{"client_msg_id":"` + uuid.NewString() + `","body":"hi"}`, h.SendMessage, false},
		{"delete", http.MethodDelete, "/api/live/streams/:id/chat/messages/:message_id", "/api/live/streams/abc/chat/messages/1", "", h.DeleteMessage, false},
		{"list bans", http.MethodGet, "/api/live/streams/:id/chat/bans", "/api/live/streams/abc/chat/bans", "", h.ListBans, false},
		{"ban", http.MethodPost, "/api/live/streams/:id/chat/bans", "/api/live/streams/abc/chat/bans", `{"user_id":"` + banTarget + `"}`, h.BanUser, false},
		{"unban", http.MethodDelete, "/api/live/streams/:id/chat/bans/:user_id", "/api/live/streams/abc/chat/bans/" + banTarget, "", h.UnbanUser, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var user *db.User
			if !tt.optional {
				user = &viewer
			}
			e := liveChatEcho(h, user, tt.optional, tt.method, tt.route, tt.handler)
			rec := liveChatRequest(e, tt.method, tt.target, tt.body, user != nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			// json.Unmarshal rejects trailing data, so this catches the old
			// behaviour where the handler wrote VALIDATION_ERROR and then
			// continued to write NOT_FOUND into the same response.
			var env struct {
				Error struct {
					Code shared.ErrorCode `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("response must be exactly one JSON envelope: %v; body=%s", err, rec.Body.String())
			}
			if env.Error.Code != shared.CodeValidationError {
				t.Fatalf("code = %s, want %s; body=%s", env.Error.Code, shared.CodeValidationError, rec.Body.String())
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Token.
// ---------------------------------------------------------------------------

func TestLiveChatGetToken_GuestIsReadOnlyAndChannelScoped(t *testing.T) {
	stream := liveChatStream()
	store := &stubLiveChatStore{stream: stream}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, nil, true, http.MethodGet, "/api/live/streams/:id/chat/token", h.GetToken)

	rec := liveChatRequest(e, http.MethodGet, "/api/live/streams/"+stream.ID.String()+"/chat/token", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got liveChatTokenData
	decodeData(t, rec, &got)
	if !got.ReadOnly || got.CanSend || got.CanModerate {
		t.Fatalf("guest flags = read_only:%v can_send:%v can_moderate:%v", got.ReadOnly, got.CanSend, got.CanModerate)
	}
	if got.Me != nil {
		t.Errorf("guest me = %+v, want nil", got.Me)
	}
	if got.Channel != "live:"+stream.ID.String() {
		t.Errorf("channel = %q", got.Channel)
	}
	claims, err := shared.VerifyCentrifugoToken(got.Token, testLiveChatTokenSecret)
	if err != nil {
		t.Fatalf("verify token: %v", err)
	}
	if len(claims.Channels) != 1 || claims.Channels[0] != got.Channel {
		t.Errorf("channels claim = %v, want [%s]", claims.Channels, got.Channel)
	}
	if !strings.HasPrefix(claims.Sub, "guest:") {
		t.Errorf("guest subject = %q", claims.Sub)
	}
}

func TestLiveChatGetToken_GuestSubjectStableAcrossRefresh(t *testing.T) {
	stream := liveChatStream()
	h := testLiveChatHandler(t, &stubLiveChatStore{stream: stream}, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, nil, true, http.MethodGet, "/api/live/streams/:id/chat/token", h.GetToken)
	guestID := uuid.NewString()
	url := "/api/live/streams/" + stream.ID.String() + "/chat/token?guest_id="

	for i := 0; i < 2; i++ {
		rec := liveChatRequest(e, http.MethodGet, url+guestID, "", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
		}
		var got liveChatTokenData
		decodeData(t, rec, &got)
		claims, err := shared.VerifyCentrifugoToken(got.Token, testLiveChatTokenSecret)
		if err != nil {
			t.Fatal(err)
		}
		if claims.Sub != "guest:"+guestID {
			t.Fatalf("subject = %q, want guest:%s", claims.Sub, guestID)
		}
	}

	if rec := liveChatRequest(e, http.MethodGet, url+"bukan-uuid", "", false); rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("invalid guest_id status = %d, want 4xx", rec.Code)
	}
}

func TestLiveChatGetToken_UserCanSendAndModeratorFlag(t *testing.T) {
	stream := liveChatStream()
	user := viewerUser()
	cfg := testLiveChatConfig()
	cfg.LiveChatModeratorIDs = []uuid.UUID{user.ID}
	store := &stubLiveChatStore{stream: stream, user: user}
	h, err := NewLiveChatHandlerWithPublisher(store, cfg, &fakeLiveChatPublisher{})
	if err != nil {
		t.Fatal(err)
	}
	e := liveChatEcho(h, &user, true, http.MethodGet, "/api/live/streams/:id/chat/token", h.GetToken)

	rec := liveChatRequest(e, http.MethodGet, "/api/live/streams/"+stream.ID.String()+"/chat/token", "", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got liveChatTokenData
	decodeData(t, rec, &got)
	if got.ReadOnly || !got.CanSend || !got.CanModerate {
		t.Fatalf("user flags = read_only:%v can_send:%v can_moderate:%v", got.ReadOnly, got.CanSend, got.CanModerate)
	}
	if got.Me == nil || got.Me.Role != "moderator" {
		t.Fatalf("me = %+v", got.Me)
	}
	claims, err := shared.VerifyCentrifugoToken(got.Token, testLiveChatTokenSecret)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Sub != user.ID.String() {
		t.Errorf("subject = %q, want %q", claims.Sub, user.ID)
	}
	if claims.Info["role"] != "moderator" {
		t.Errorf("info role = %v", claims.Info["role"])
	}
}

func TestLiveChatGetToken_EndedStreamIsReadOnly(t *testing.T) {
	stream := liveChatStream()
	stream.Status = "ended"
	user := viewerUser()
	store := &stubLiveChatStore{stream: stream, user: user}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, &user, true, http.MethodGet, "/api/live/streams/:id/chat/token", h.GetToken)

	rec := liveChatRequest(e, http.MethodGet, "/api/live/streams/"+stream.ID.String()+"/chat/token", "", true)
	var got liveChatTokenData
	decodeData(t, rec, &got)
	if !got.ReadOnly || got.CanSend {
		t.Fatalf("ended stream flags = read_only:%v can_send:%v", got.ReadOnly, got.CanSend)
	}
	if got.SendBlockedReason == nil || *got.SendBlockedReason != "stream_ended" {
		t.Errorf("send_blocked_reason = %v", got.SendBlockedReason)
	}
}

// ---------------------------------------------------------------------------
// Send.
// ---------------------------------------------------------------------------

func TestLiveChatSendMessage_StoresThenPublishes(t *testing.T) {
	stream := liveChatStream()
	user := viewerUser()
	store := &stubLiveChatStore{stream: stream, user: user}
	pub := &fakeLiveChatPublisher{}
	h := testLiveChatHandler(t, store, pub)
	e := liveChatEcho(h, &user, false, http.MethodPost, "/api/live/streams/:id/chat/messages", h.SendMessage)

	clientID := uuid.NewString()
	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/messages",
		`{"client_msg_id":"`+clientID+`","body":"halo dunia"}`, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if store.insertedCalls != 1 {
		t.Fatalf("insert calls = %d, want 1", store.insertedCalls)
	}
	if len(pub.published) != 1 {
		t.Fatalf("publish calls = %d, want 1", len(pub.published))
	}
	if pub.published[0]["channel"] != "live:"+stream.ID.String() {
		t.Errorf("published channel = %v", pub.published[0]["channel"])
	}
	event := pub.published[0]["data"].(map[string]any)
	if event["type"] != "message" {
		t.Errorf("event type = %v", event["type"])
	}
	message, ok := event["message"].(liveChatMessageJSON)
	if !ok {
		t.Fatalf("published message type = %T", event["message"])
	}
	if message.Author == nil || message.Author.ID != user.ID.String() {
		t.Errorf("published author = %+v, want id %s", message.Author, user.ID)
	}
	var sent struct {
		Message liveChatMessageJSON `json:"message"`
	}
	decodeData(t, rec, &sent)
	if sent.Message.Author == nil || sent.Message.Author.ID != user.ID.String() {
		t.Errorf("response author = %+v, want id %s", sent.Message.Author, user.ID)
	}
}

func TestLiveChatSendMessage_RetryWithSameClientIDIsIdempotent(t *testing.T) {
	stream := liveChatStream()
	user := viewerUser()
	clientID := uuid.New()
	existing := db.LiveChatMessage{
		ID: 7, StreamID: stream.ID,
		UserID:         uuid.NullUUID{UUID: user.ID, Valid: true},
		AuthorName:     user.Username,
		AuthorUsername: user.Username,
		AuthorRole:     "viewer",
		Body:           "halo",
		ClientMsgID:    clientID,
		CreatedAt:      time.Now().UTC(),
		PublishedAt:    sql.NullTime{Time: time.Now().UTC(), Valid: true},
	}
	store := &stubLiveChatStore{stream: stream, user: user, existing: &existing}
	pub := &fakeLiveChatPublisher{}
	h := testLiveChatHandler(t, store, pub)
	e := liveChatEcho(h, &user, false, http.MethodPost, "/api/live/streams/:id/chat/messages", h.SendMessage)

	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/messages",
		`{"client_msg_id":"`+clientID.String()+`","body":"halo"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if store.insertedCalls != 1 {
		t.Errorf("insert calls = %d, want 1", store.insertedCalls)
	}
	if len(pub.published) != 0 {
		t.Errorf("already-published message must not be republished, got %d", len(pub.published))
	}
}

func TestLiveChatSendMessage_EndedStreamIs409(t *testing.T) {
	stream := liveChatStream()
	stream.Status = "ended"
	user := viewerUser()
	store := &stubLiveChatStore{stream: stream, user: user}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, &user, false, http.MethodPost, "/api/live/streams/:id/chat/messages", h.SendMessage)

	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/messages",
		`{"client_msg_id":"`+uuid.NewString()+`","body":"hai"}`, true)
	assertErrCode(t, rec, http.StatusConflict, shared.CodeLiveChatStreamEnded)
	if store.insertedCalls != 0 {
		t.Errorf("ended stream must not insert")
	}
}

func TestLiveChatSendMessage_BannedUserIs403(t *testing.T) {
	stream := liveChatStream()
	user := viewerUser()
	store := &stubLiveChatStore{
		stream: stream,
		user:   user,
		ban:    &db.LiveChatBan{StreamID: stream.ID, UserID: user.ID},
	}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, &user, false, http.MethodPost, "/api/live/streams/:id/chat/messages", h.SendMessage)

	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/messages",
		`{"client_msg_id":"`+uuid.NewString()+`","body":"hai"}`, true)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if store.insertedCalls != 0 {
		t.Error("banned user must not insert")
	}
}

func TestLiveChatSendMessage_AnonymousIs401(t *testing.T) {
	stream := liveChatStream()
	store := &stubLiveChatStore{stream: stream}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, nil, false, http.MethodPost, "/api/live/streams/:id/chat/messages", h.SendMessage)

	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/messages",
		`{"client_msg_id":"`+uuid.NewString()+`","body":"hai"}`, false)
	assertErrCode(t, rec, http.StatusUnauthorized, shared.CodeUnauthorized)
}

// ---------------------------------------------------------------------------
// History / delete / bans.
// ---------------------------------------------------------------------------

func TestLiveChatListMessages_ChronologicalWithTombstones(t *testing.T) {
	stream := liveChatStream()
	now := time.Now().UTC()
	messages := []db.LiveChatMessage{
		{ID: 3, StreamID: stream.ID, AuthorName: "c", AuthorUsername: "c", AuthorRole: "viewer", Body: "third", DeletedAt: sql.NullTime{Time: now, Valid: true}, CreatedAt: now},
		{ID: 2, StreamID: stream.ID, UserID: uuid.NullUUID{UUID: testViewerID, Valid: true}, AuthorName: "b", AuthorUsername: "b", AuthorRole: "viewer", Body: "second", CreatedAt: now},
		{ID: 1, StreamID: stream.ID, UserID: uuid.NullUUID{UUID: testViewerID, Valid: true}, AuthorName: "a", AuthorUsername: "a", AuthorRole: "viewer", Body: "first", CreatedAt: now},
	}
	store := &stubLiveChatStore{stream: stream, listed: messages}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, nil, true, http.MethodGet, "/api/live/streams/:id/chat/messages", h.ListMessages)

	rec := liveChatRequest(e, http.MethodGet, "/api/live/streams/"+stream.ID.String()+"/chat/messages?limit=3", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Messages []json.RawMessage `json:"messages"`
		HasMore  bool              `json:"has_more"`
	}
	decodeData(t, rec, &got)
	if len(got.Messages) != 3 {
		t.Fatalf("messages = %d, want 3", len(got.Messages))
	}
	var first, second, third map[string]any
	_ = json.Unmarshal(got.Messages[0], &first)
	_ = json.Unmarshal(got.Messages[1], &second)
	_ = json.Unmarshal(got.Messages[2], &third)
	if first["body"] != "first" || second["body"] != "second" {
		t.Errorf("order = %v / %v", first["body"], second["body"])
	}
	firstAuthor, _ := first["author"].(map[string]any)
	if firstAuthor["id"] != testViewerID.String() {
		t.Errorf("history author.id = %v, want %s", firstAuthor["id"], testViewerID)
	}
	if third["deleted"] != true || third["body"] != nil {
		t.Errorf("tombstone = %v", third)
	}
	if !got.HasMore {
		t.Error("has_more must be true when the page is full")
	}
}

func TestLiveChatDeleteMessage_ViewerForbiddenHostAllowed(t *testing.T) {
	stream := liveChatStream()
	viewer := viewerUser()
	store := &stubLiveChatStore{stream: stream, user: viewer}
	pub := &fakeLiveChatPublisher{}
	h := testLiveChatHandler(t, store, pub)
	e := liveChatEcho(h, &viewer, false, http.MethodDelete, "/api/live/streams/:id/chat/messages/:message_id", h.DeleteMessage)

	rec := liveChatRequest(e, http.MethodDelete, "/api/live/streams/"+stream.ID.String()+"/chat/messages/9", "", true)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer delete status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if store.softDeleted != nil {
		t.Error("viewer must not soft-delete")
	}

	host := db.User{ID: stream.HostUserID, IsActive: true, Username: "host"}
	store.user = host
	e = liveChatEcho(h, &host, false, http.MethodDelete, "/api/live/streams/:id/chat/messages/:message_id", h.DeleteMessage)
	rec = liveChatRequest(e, http.MethodDelete, "/api/live/streams/"+stream.ID.String()+"/chat/messages/9", "", true)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("host delete status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if store.softDeleted == nil || store.softDeleted.ID != 9 {
		t.Fatalf("soft deleted = %+v", store.softDeleted)
	}
	if len(pub.published) != 1 {
		t.Fatalf("delete publish calls = %d, want 1", len(pub.published))
	}
}

func TestLiveChatBanUser_RejectsHostModeratorAndSelf(t *testing.T) {
	stream := liveChatStream()
	host := db.User{ID: stream.HostUserID, IsActive: true, Username: "host"}
	cases := []struct {
		name   string
		target uuid.UUID
	}{
		{"host", stream.HostUserID},
		{"self", host.ID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubLiveChatStore{stream: stream, user: host}
			h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
			e := liveChatEcho(h, &host, false, http.MethodPost, "/api/live/streams/:id/chat/bans", h.BanUser)
			rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/bans",
				`{"user_id":"`+tc.target.String()+`"}`, true)
			assertErrCode(t, rec, http.StatusUnprocessableEntity, shared.CodeValidationError)
			if store.upserted != nil {
				t.Error("invalid ban must not be stored")
			}
		})
	}

	moderator := viewerUser()
	cfg := testLiveChatConfig()
	cfg.LiveChatModeratorIDs = []uuid.UUID{moderator.ID}
	store := &stubLiveChatStore{stream: stream, user: host}
	h, err := NewLiveChatHandlerWithPublisher(store, cfg, &fakeLiveChatPublisher{})
	if err != nil {
		t.Fatal(err)
	}
	e := liveChatEcho(h, &host, false, http.MethodPost, "/api/live/streams/:id/chat/bans", h.BanUser)
	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/bans",
		`{"user_id":"`+moderator.ID.String()+`"}`, true)
	assertErrCode(t, rec, http.StatusUnprocessableEntity, shared.CodeValidationError)
}

func TestLiveChatBanUser_DeletesAndPublishesAllAuthorMessages(t *testing.T) {
	stream := liveChatStream()
	host := db.User{ID: stream.HostUserID, IsActive: true, Username: "host"}
	target := viewerUser()
	store := &stubLiveChatStore{
		stream:         stream,
		user:           target,
		bulkDeletedIDs: []int64{11, 12},
	}
	pub := &fakeLiveChatPublisher{}
	h := testLiveChatHandler(t, store, pub)
	e := liveChatEcho(h, &host, false, http.MethodPost, "/api/live/streams/:id/chat/bans", h.BanUser)

	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/bans",
		`{"user_id":"`+target.ID.String()+`","reason":"spam"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Ban               *liveChatBanJSON `json:"ban"`
		DeletedMessageIDs []int64          `json:"deleted_message_ids"`
	}
	decodeData(t, rec, &got)
	if got.Ban == nil || got.Ban.UserID != target.ID.String() {
		t.Fatalf("ban response = %+v", got)
	}
	if len(got.DeletedMessageIDs) != 2 || got.DeletedMessageIDs[0] != 11 || got.DeletedMessageIDs[1] != 12 {
		t.Fatalf("deleted_message_ids = %v, want [11 12]", got.DeletedMessageIDs)
	}
	if len(store.bulkDeleteArgs) != 1 {
		t.Fatalf("bulk delete calls = %d, want 1", len(store.bulkDeleteArgs))
	}
	arg := store.bulkDeleteArgs[0]
	if arg.StreamID != stream.ID || arg.UserID != target.ID || !arg.DeletedBy.Valid || arg.DeletedBy.UUID != host.ID {
		t.Errorf("bulk delete arg = %+v", arg)
	}
	if len(pub.published) != 2 {
		t.Fatalf("published events = %d, want 2", len(pub.published))
	}
	for i, wantID := range []int64{11, 12} {
		if pub.published[i]["channel"] != "live:"+stream.ID.String() {
			t.Errorf("event %d channel = %v", i, pub.published[i]["channel"])
		}
		event, _ := pub.published[i]["data"].(map[string]any)
		if event["type"] != "message_deleted" || event["message_id"] != wantID {
			t.Errorf("event %d = %v, want message_deleted %d", i, event, wantID)
		}
	}
}

func TestLiveChatBanUser_BulkPublishFailureReturns503(t *testing.T) {
	stream := liveChatStream()
	host := db.User{ID: stream.HostUserID, IsActive: true, Username: "host"}
	target := viewerUser()
	store := &stubLiveChatStore{
		stream:         stream,
		user:           target,
		bulkDeletedIDs: []int64{11},
	}
	pub := &fakeLiveChatPublisher{publishErr: sql.ErrConnDone}
	h := testLiveChatHandler(t, store, pub)
	e := liveChatEcho(h, &host, false, http.MethodPost, "/api/live/streams/:id/chat/bans", h.BanUser)

	rec := liveChatRequest(e, http.MethodPost, "/api/live/streams/"+stream.ID.String()+"/chat/bans",
		`{"user_id":"`+target.ID.String()+`"}`, true)
	assertErrCode(t, rec, http.StatusServiceUnavailable, shared.CodeLiveChatPublishFailed)
	if rec.Header().Get("Retry-After") != "2" {
		t.Errorf("Retry-After = %q, want 2", rec.Header().Get("Retry-After"))
	}
	if store.upserted == nil || len(store.bulkDeleteArgs) != 1 {
		t.Error("ban and bulk delete must be persisted before publish")
	}
}

func TestLiveChatUnbanUser_Idempotent(t *testing.T) {
	stream := liveChatStream()
	host := db.User{ID: stream.HostUserID, IsActive: true, Username: "host"}
	store := &stubLiveChatStore{stream: stream, user: host}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	e := liveChatEcho(h, &host, false, http.MethodDelete, "/api/live/streams/:id/chat/bans/:user_id", h.UnbanUser)

	rec := liveChatRequest(e, http.MethodDelete, "/api/live/streams/"+stream.ID.String()+"/chat/bans/"+viewerUser().ID.String(), "", true)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if store.deletedBans != 1 {
		t.Errorf("delete calls = %d, want 1", store.deletedBans)
	}
}

// ---------------------------------------------------------------------------
// Presence cache and retention.
// ---------------------------------------------------------------------------

func TestLiveChatPresence_CachesWithinTTL(t *testing.T) {
	stream := liveChatStream()
	store := &stubLiveChatStore{stream: stream}
	pub := &fakeLiveChatPublisher{clients: 4, users: 3}
	h := testLiveChatHandler(t, store, pub)
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	e := liveChatEcho(h, nil, true, http.MethodGet, "/api/live/streams/:id/chat/presence", h.Presence)

	for i := 0; i < 2; i++ {
		rec := liveChatRequest(e, http.MethodGet, "/api/live/streams/"+stream.ID.String()+"/chat/presence", "", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
		}
	}
	if pub.statsCalls != 1 {
		t.Errorf("presence stats calls = %d, want 1 (cached)", pub.statsCalls)
	}

	now = now.Add(6 * time.Second)
	rec := liveChatRequest(e, http.MethodGet, "/api/live/streams/"+stream.ID.String()+"/chat/presence", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status after TTL = %d", rec.Code)
	}
	if pub.statsCalls != 2 {
		t.Errorf("presence stats calls after TTL = %d, want 2", pub.statsCalls)
	}
}

func TestLiveChatPresence_SweepsExpiredEntries(t *testing.T) {
	stream := liveChatStream()
	store := &stubLiveChatStore{stream: stream}
	pub := &fakeLiveChatPublisher{clients: 1, users: 1}
	h := testLiveChatHandler(t, store, pub)
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	for i := 0; i < liveChatPresenceSweepThreshold+44; i++ {
		h.presence[uuid.New()] = liveChatPresenceEntry{expires: now.Add(-time.Second)}
	}

	if _, err := h.presenceFor(context.Background(), stream.ID); err != nil {
		t.Fatalf("presenceFor: %v", err)
	}
	if len(h.presence) != 1 {
		t.Errorf("presence cache size = %d, want 1 after expired sweep", len(h.presence))
	}
	if pub.statsCalls != 1 {
		t.Errorf("presence stats calls = %d, want 1", pub.statsCalls)
	}
}

func TestLiveChatPurgeExpired_UsesRetentionCutoffAndBatches(t *testing.T) {
	stream := liveChatStream()
	store := &stubLiveChatStore{stream: stream, purgeMessages: 2, purgeBans: 1}
	h := testLiveChatHandler(t, store, &fakeLiveChatPublisher{})
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }

	total, err := h.PurgeExpired(context.Background())
	if err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	if total != 3 {
		t.Errorf("purged = %d, want 3", total)
	}
	if len(store.purgeMessageCalls) != 1 || len(store.purgeBanCalls) != 1 {
		t.Fatalf("purge calls = %d messages, %d bans; want 1 each", len(store.purgeMessageCalls), len(store.purgeBanCalls))
	}
	want := now.Add(-168 * time.Hour)
	if !store.purgeMessageCalls[0].Cutoff.Equal(want) {
		t.Errorf("message cutoff = %s, want %s", store.purgeMessageCalls[0].Cutoff, want)
	}
	if store.purgeMessageCalls[0].RowLimit != liveChatRetentionBatch {
		t.Errorf("message batch = %d, want %d", store.purgeMessageCalls[0].RowLimit, liveChatRetentionBatch)
	}
}

func TestNewLiveChatHandler_RejectsIncompleteConfig(t *testing.T) {
	store := &stubLiveChatStore{}
	cases := []struct {
		name string
		mod  func(*shared.APIConfig)
	}{
		{"flag-off", func(c *shared.APIConfig) { c.LiveChatEnabled = false }},
		{"live-off", func(c *shared.APIConfig) { c.LiveEnabled = false }},
		{"bad-api-url", func(c *shared.APIConfig) { c.CentrifugoAPIURL = "ftp://x" }},
		{"bad-ws-url", func(c *shared.APIConfig) { c.CentrifugoWSURL = "http://x" }},
		{"empty-api-key", func(c *shared.APIConfig) { c.CentrifugoAPIKey = "" }},
		{"short-token-secret", func(c *shared.APIConfig) { c.CentrifugoTokenSecret = "short" }},
		{"zero-token-ttl", func(c *shared.APIConfig) { c.LiveChatTokenTTL = 0 }},
		{"zero-retention", func(c *shared.APIConfig) { c.LiveChatRetention = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testLiveChatConfig()
			tc.mod(cfg)
			if _, err := NewLiveChatHandlerWithPublisher(store, cfg, &fakeLiveChatPublisher{}); err == nil {
				t.Fatal("expected constructor error")
			}
		})
	}
}
