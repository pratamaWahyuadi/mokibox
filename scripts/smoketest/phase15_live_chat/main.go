// Phase 15 live-chat smoke test (v4/v4.1).
//
// Exercises the real deployed HTTP surface plus the real Centrifugo config:
//
//  1. Host creates a live stream; a guest token is read-only, scoped to the
//     stream channel, and a present-but-invalid token is rejected.
//  2. History is public. A viewer sends a message and an idempotent retry
//     with the same client_msg_id returns 200 without duplicating the row.
//  3. Anonymous send is 401; empty/oversized bodies are 400.
//  4. A viewer cannot ban or delete. The host can ban, sending then returns
//     403, the ban is listed, and unban restores sending.
//  5. Deleting a message returns 204, history returns a tombstone, and a
//     second delete is still 204.
//  6. Ending the stream makes send 409 LIVE_CHAT_STREAM_ENDED while history
//     and guest tokens stay available (read-only).
//  7. Optional (SMOKE_CHAT_RETENTION=1 + DATABASE_URL): simulate an ended
//     stream older than retention, run the real retention SQL, and verify
//     this stream's messages and bans are gone.
//
// Requirements:
//   - SMOKE_CHAT_HOST_TOKEN   Zitadel token for the stream owner (moderator)
//   - SMOKE_CHAT_VIEWER_TOKEN Zitadel token for a different test account
//   - API_BASE_URL            e.g. https://api.mokibox.my.id
//   - SSL_CERT_FILE           local mkcert CA when testing the local stack
//   - CENTRIFUGO_TOKEN_SECRET optional: if set, the minted JWT signature is
//     verified locally and the channel claim is asserted.
//
// Run locally:
//
//	SSL_CERT_FILE=deploy/local/certs/ca/rootCA.pem \
//	API_BASE_URL=https://api.mokibox.my.id \
//	SMOKE_CHAT_HOST_TOKEN=$(bash scripts/local/token.sh test1 MokiTest1-A) \
//	SMOKE_CHAT_VIEWER_TOKEN=$(bash scripts/local/token.sh test2 MokiTest2-B) \
//	SMOKE_CHAT_RETENTION=1 DATABASE_URL=... \
//	go run ./scripts/smoketest/phase15_live_chat
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/pratamaWahyuadi/mokibox/shared"
	sdb "github.com/pratamaWahyuadi/mokibox/shared/db"
)

type smoke struct {
	base         string
	hostToken    string
	viewerToken  string
	tokenSecret  string
	http         *http.Client
	streamID     string
	channel      string
	firstMsgID   int64
	secondMsgID  int64
	viewerUserID string
	pass         int
	fail         int
}

func main() {
	base := strings.TrimRight(envOr("API_BASE_URL", "https://api.mokibox.my.id"), "/")
	s := &smoke{
		base:        base,
		hostToken:   requiredEnv("SMOKE_CHAT_HOST_TOKEN"),
		viewerToken: requiredEnv("SMOKE_CHAT_VIEWER_TOKEN"),
		tokenSecret: os.Getenv("CENTRIFUGO_TOKEN_SECRET"),
		http:        &http.Client{Timeout: 15 * time.Second},
	}
	if err := s.run(); err != nil {
		fmt.Printf("FATAL: %v\n", err)
		s.finish()
		os.Exit(1)
	}
	s.finish()
	if s.fail > 0 {
		os.Exit(1)
	}
}

func (s *smoke) finish() {
	fmt.Printf("\n%d passed, %d failed\n", s.pass, s.fail)
}

func (s *smoke) check(name string, cond bool, format string, args ...any) {
	if cond {
		s.pass++
		fmt.Printf("  PASS  %s\n", name)
		return
	}
	s.fail++
	fmt.Printf("  FAIL  %s: %s\n", name, fmt.Sprintf(format, args...))
}

func (s *smoke) run() error {
	ctx := context.Background()

	// --- create/end lifecycle ------------------------------------------------
	status, body, err := s.do(ctx, http.MethodGet, "/api/users/me", s.viewerToken, nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("GET viewer /api/users/me: status=%d err=%v body=%v", status, err, body)
	}
	s.viewerUserID = stringAt(body, "data", "id")
	s.check("viewer identity resolved", s.viewerUserID != "", "data.id missing: %v", body)

	status, body, err = s.do(ctx, http.MethodPost, "/api/live/streams", s.hostToken,
		map[string]any{"title": "chat-smoke-" + time.Now().UTC().Format("20060102T150405")})
	if err != nil || status != http.StatusCreated {
		return fmt.Errorf("create live stream: status=%d err=%v body=%v", status, err, body)
	}
	s.streamID = stringAt(body, "data", "stream", "id")
	s.channel = "live:" + s.streamID
	s.check("stream created", s.streamID != "", "stream id missing: %v", body)
	defer func() {
		if s.streamID == "" {
			return
		}
		_, _, _ = s.do(context.Background(), http.MethodPost, "/api/live/streams/"+s.streamID+"/stop", s.hostToken, nil)
	}()

	// --- guest token + invalid token ----------------------------------------
	status, body, err = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/token", "", nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("guest chat token: status=%d err=%v body=%v", status, err, body)
	}
	guestToken := stringAt(body, "data", "token")
	s.check("guest token read-only", boolAt(body, "data", "read_only") && !boolAt(body, "data", "can_send"),
		"read_only/can_send: %v", body)
	s.check("guest token has no user", at(body, "data", "me") == nil, "me: %v", body)
	s.check("guest token is channel-scoped", stringAt(body, "data", "channel") == s.channel,
		"channel: %v", body)
	if s.tokenSecret != "" {
		claims, err := shared.VerifyCentrifugoToken(guestToken, s.tokenSecret)
		s.check("guest JWT verifies", err == nil, "verify: %v", err)
		if err == nil {
			s.check("guest JWT channels claim", len(claims.Channels) == 1 && claims.Channels[0] == s.channel,
				"channels: %v", claims.Channels)
			s.check("guest JWT subject", strings.HasPrefix(claims.Sub, "guest:"), "sub: %q", claims.Sub)
		}
	}

	status, _, _ = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/token", "not-a-real-token", nil)
	s.check("invalid token is 401", status == http.StatusUnauthorized, "status: %d", status)

	// --- public history + viewer send + idempotent retry --------------------
	status, body, err = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/messages?limit=50", "", nil)
	s.check("history is public", err == nil && status == http.StatusOK, "status=%d err=%v body=%v", status, err, body)

	status, _, _ = s.do(ctx, http.MethodPost, "/api/live/streams/"+s.streamID+"/chat/messages", "",
		map[string]any{"client_msg_id": uuid.NewString(), "body": "anonymous"})
	s.check("anonymous send is 401", status == http.StatusUnauthorized, "status: %d", status)

	clientID := uuid.NewString()
	sendPath := "/api/live/streams/" + s.streamID + "/chat/messages"
	status, body, err = s.do(ctx, http.MethodPost, sendPath, s.viewerToken,
		map[string]any{"client_msg_id": clientID, "body": "smoke hello"})
	if err != nil || status != http.StatusCreated {
		return fmt.Errorf("viewer send: status=%d err=%v body=%v", status, err, body)
	}
	s.firstMsgID = int64At(body, "data", "message", "id")
	s.check("viewer send stored", s.firstMsgID > 0, "message id: %v", body)
	s.check("send response includes author.id", stringAt(body, "data", "message", "author", "id") == s.viewerUserID,
		"author: %v", body)

	status, body, err = s.do(ctx, http.MethodPost, sendPath, s.viewerToken,
		map[string]any{"client_msg_id": clientID, "body": "smoke hello"})
	s.check("idempotent retry is 200", err == nil && status == http.StatusOK,
		"status=%d err=%v body=%v", status, err, body)
	if status == http.StatusOK {
		s.check("idempotent retry reuses row", int64At(body, "data", "message", "id") == s.firstMsgID,
			"got %d want %d", int64At(body, "data", "message", "id"), s.firstMsgID)
	}

	status, _, _ = s.do(ctx, http.MethodPost, sendPath, s.viewerToken,
		map[string]any{"client_msg_id": uuid.NewString(), "body": "   "})
	s.check("empty body is 400", status == http.StatusBadRequest, "status: %d", status)
	status, _, _ = s.do(ctx, http.MethodPost, sendPath, s.viewerToken,
		map[string]any{"client_msg_id": uuid.NewString(), "body": strings.Repeat("x", 501)})
	s.check("oversized body is 400", status == http.StatusBadRequest, "status: %d", status)

	// --- moderation ----------------------------------------------------------
	banPath := "/api/live/streams/" + s.streamID + "/chat/bans"
	status, _, _ = s.do(ctx, http.MethodPost, banPath, s.viewerToken,
		map[string]any{"user_id": s.viewerUserID, "reason": "self"})
	s.check("viewer cannot ban", status == http.StatusForbidden, "status: %d", status)

	status, body, err = s.do(ctx, http.MethodPost, banPath, s.hostToken,
		map[string]any{"user_id": s.viewerUserID, "reason": "smoke ban"})
	s.check("host bans viewer", err == nil && status == http.StatusOK, "status=%d err=%v body=%v", status, err, body)
	s.check("ban response keeps ban field", at(body, "data", "ban") != nil, "body=%v", body)
	s.check("ban deletes author messages", int64ListContains(at(body, "data", "deleted_message_ids"), s.firstMsgID),
		"body=%v", body)

	status, _, _ = s.do(ctx, http.MethodPost, sendPath, s.viewerToken,
		map[string]any{"client_msg_id": uuid.NewString(), "body": "while banned"})
	s.check("banned send is 403", status == http.StatusForbidden, "status: %d", status)

	status, body, err = s.do(ctx, http.MethodGet, banPath, s.hostToken, nil)
	s.check("ban listed", err == nil && status == http.StatusOK && historyContainsID(body, s.viewerUserID),
		"status=%d err=%v body=%v", status, err, body)

	status, body, err = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/messages?limit=50", "", nil)
	s.check("banned viewer can still read", err == nil && status == http.StatusOK, "status=%d err=%v", status, err)
	s.check("banned author history is tombstoned", err == nil && historyHasTombstone(body, s.firstMsgID),
		"status=%d err=%v body=%v", status, err, body)

	status, _, _ = s.do(ctx, http.MethodDelete, banPath+"/"+s.viewerUserID, s.hostToken, nil)
	s.check("host unbans viewer", status == http.StatusNoContent, "status: %d", status)

	status, body, err = s.do(ctx, http.MethodPost, sendPath, s.viewerToken,
		map[string]any{"client_msg_id": uuid.NewString(), "body": "after unban"})
	if err != nil || status != http.StatusCreated {
		return fmt.Errorf("send after unban: status=%d err=%v body=%v", status, err, body)
	}
	s.secondMsgID = int64At(body, "data", "message", "id")

	// --- delete + tombstone --------------------------------------------------
	status, _, _ = s.do(ctx, http.MethodDelete,
		fmt.Sprintf("/api/live/streams/%s/chat/messages/%d", s.streamID, s.secondMsgID), s.viewerToken, nil)
	s.check("viewer cannot delete", status == http.StatusForbidden, "status: %d", status)

	status, _, _ = s.do(ctx, http.MethodDelete,
		fmt.Sprintf("/api/live/streams/%s/chat/messages/%d", s.streamID, s.secondMsgID), s.hostToken, nil)
	s.check("host deletes message", status == http.StatusNoContent, "status: %d", status)
	status, _, _ = s.do(ctx, http.MethodDelete,
		fmt.Sprintf("/api/live/streams/%s/chat/messages/%d", s.streamID, s.secondMsgID), s.hostToken, nil)
	s.check("delete is idempotent", status == http.StatusNoContent, "status: %d", status)

	status, body, err = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/messages?limit=50", "", nil)
	s.check("deleted message becomes tombstone", err == nil && status == http.StatusOK &&
		historyHasTombstone(body, s.secondMsgID), "status=%d err=%v body=%v", status, err, body)
	s.check("history has no duplicate for retry", historyCountID(body, s.firstMsgID) == 1, "body: %v", body)

	status, body, err = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/presence", "", nil)
	s.check("presence is public", err == nil && status == http.StatusOK, "status=%d err=%v body=%v", status, err, body)

	// --- stream ended --------------------------------------------------------
	status, body, err = s.do(ctx, http.MethodPost, "/api/live/streams/"+s.streamID+"/stop", s.hostToken, nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("stop stream: status=%d err=%v body=%v", status, err, body)
	}
	status, _, _ = s.do(ctx, http.MethodPost, sendPath, s.viewerToken,
		map[string]any{"client_msg_id": uuid.NewString(), "body": "after end"})
	s.check("send after end is 409", status == http.StatusConflict, "status: %d", status)

	status, body, err = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/token", s.viewerToken, nil)
	s.check("ended-stream token is read-only", err == nil && status == http.StatusOK &&
		boolAt(body, "data", "read_only") && !boolAt(body, "data", "can_send"),
		"status=%d err=%v body=%v", status, err, body)
	s.check("ended reason is stream_ended", stringAt(body, "data", "send_blocked_reason") == "stream_ended",
		"body: %v", body)

	status, body, err = s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/messages?limit=50", "", nil)
	s.check("history readable after end", err == nil && status == http.StatusOK, "status=%d err=%v", status, err)
	s.check("first message row retained as tombstone", historyCountID(body, s.firstMsgID) == 1 &&
		historyHasTombstone(body, s.firstMsgID), "body: %v", body)

	// Re-ban so retention has a ban row to remove too.
	status, _, _ = s.do(ctx, http.MethodPost, banPath, s.hostToken,
		map[string]any{"user_id": s.viewerUserID, "reason": "retention"})
	s.check("ban after end accepted", status == http.StatusOK, "status: %d", status)

	// --- optional retention SQL ---------------------------------------------
	if os.Getenv("SMOKE_CHAT_RETENTION") == "1" {
		if err := s.checkRetention(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *smoke) checkRetention(ctx context.Context) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return fmt.Errorf("SMOKE_CHAT_RETENTION=1 requires DATABASE_URL")
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.PingContext(ctx); err != nil {
		return fmt.Errorf("retention DB ping: %w", err)
	}
	q := sdb.New(conn)
	// Age only this smoke stream; the retention queries are global, so they
	// may also purge other old rows in the disposable test database.
	if _, err := conn.ExecContext(ctx,
		`UPDATE live_streams SET ended_at = NOW() - INTERVAL '200 hours' WHERE id = $1`, s.streamID); err != nil {
		return fmt.Errorf("age stream for retention: %w", err)
	}
	cutoff := time.Now().Add(-168 * time.Hour)
	msgs, err := q.DeleteOldLiveChatMessages(ctx, sdb.DeleteOldLiveChatMessagesParams{
		Cutoff: cutoff, RowLimit: 1000,
	})
	if err != nil {
		return fmt.Errorf("retention messages: %w", err)
	}
	bans, err := q.DeleteOldLiveChatBans(ctx, sdb.DeleteOldLiveChatBansParams{
		Cutoff: cutoff, RowLimit: 1000,
	})
	if err != nil {
		return fmt.Errorf("retention bans: %w", err)
	}
	s.check("retention deleted messages", msgs >= 1, "deleted: %d", msgs)
	s.check("retention deleted ban", bans >= 1, "deleted: %d", bans)

	var leftMsgs, leftBans int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM live_chat_messages WHERE stream_id = $1`, s.streamID).Scan(&leftMsgs); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM live_chat_bans WHERE stream_id = $1`, s.streamID).Scan(&leftBans); err != nil {
		return err
	}
	s.check("retention left no messages", leftMsgs == 0, "left: %d", leftMsgs)
	s.check("retention left no bans", leftBans == 0, "left: %d", leftBans)

	status, body, err := s.do(ctx, http.MethodGet, "/api/live/streams/"+s.streamID+"/chat/messages?limit=50", "", nil)
	s.check("history empty after retention", err == nil && status == http.StatusOK && historyLen(body) == 0,
		"status=%d err=%v body=%v", status, err, body)
	return nil
}

// ---------------------------------------------------------------------------
// HTTP helpers.
// ---------------------------------------------------------------------------

func (s *smoke) do(ctx context.Context, method, path, token string, payload any) (int, map[string]any, error) {
	var rdr io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	body := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	if resp.StatusCode >= 500 {
		return resp.StatusCode, body, fmt.Errorf("server error %d: %s", resp.StatusCode, raw)
	}
	return resp.StatusCode, body, nil
}

func stringAt(m map[string]any, path ...string) string {
	v := at(m, path...)
	s, _ := v.(string)
	return s
}

func int64At(m map[string]any, path ...string) int64 {
	switch v := at(m, path...).(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	}
	return 0
}

func boolAt(m map[string]any, path ...string) bool {
	b, _ := at(m, path...).(bool)
	return b
}

func at(m map[string]any, path ...string) any {
	var cur any = m
	for _, key := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = obj[key]
	}
	return cur
}

func int64ListContains(v any, want int64) bool {
	list, _ := v.([]any)
	for _, raw := range list {
		if f, ok := raw.(float64); ok && int64(f) == want {
			return true
		}
	}
	return false
}

func historyLen(body map[string]any) int {
	msgs, _ := at(body, "data", "messages").([]any)
	return len(msgs)
}

func historyCountID(body map[string]any, id int64) int {
	msgs, _ := at(body, "data", "messages").([]any)
	n := 0
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		if int64At(m, "id") == id {
			n++
		}
	}
	return n
}

func historyHasTombstone(body map[string]any, id int64) bool {
	msgs, _ := at(body, "data", "messages").([]any)
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		if int64At(m, "id") == id && boolAt(m, "deleted") {
			return true
		}
	}
	return false
}

func historyContainsID(body map[string]any, id string) bool {
	bans, _ := at(body, "data", "bans").([]any)
	for _, raw := range bans {
		b, _ := raw.(map[string]any)
		if stringAt(b, "user_id") == id {
			return true
		}
	}
	return false
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func requiredEnv(key string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		fmt.Fprintf(os.Stderr, "missing required env %s\n", key)
		os.Exit(2)
	}
	return v
}
