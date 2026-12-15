package shared

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MatrixClient talks to the Tuwunel homeserver as a registered
// application service. It never logs the AS token and never sends
// it anywhere but the configured homeserver URL.
//
// Impersonation: every call that must act as a user passes
// ?user_id=@localpart:server, which the homeserver only honours for
// IDs inside the application service's user namespace.
type MatrixClient struct {
	base       string
	asToken    string
	serverName string
	hc         *http.Client
}

// MatrixError is a non-2xx answer from the homeserver.
type MatrixError struct {
	Status  int
	Errcode string
}

func (e *MatrixError) Error() string {
	return fmt.Sprintf("matrix: status %d %s", e.Status, e.Errcode)
}

// NewMatrixClient validates its inputs; baseURL is the internal
// homeserver URL (for example http://tuwunel:8008).
func NewMatrixClient(baseURL, asToken, serverName string) (*MatrixClient, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("matrix: invalid homeserver URL")
	}
	if len(asToken) < 32 {
		return nil, errors.New("matrix: application service token must be at least 32 characters")
	}
	if strings.TrimSpace(serverName) == "" {
		return nil, errors.New("matrix: server name is required")
	}
	return &MatrixClient{
		base:       strings.TrimRight(u.String(), "/"),
		asToken:    asToken,
		serverName: serverName,
		hc:         &http.Client{Timeout: 10 * time.Second},
	}, nil
}

// ServerName is the Matrix server name used in user IDs.
func (m *MatrixClient) ServerName() string { return m.serverName }

// UserID builds @<localpart lower-cased>:<server>.
func (m *MatrixClient) UserID(localpart string) string {
	return "@" + strings.ToLower(localpart) + ":" + m.serverName
}

func (m *MatrixClient) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	target := m.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.asToken)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.hc.Do(req)
	if err != nil {
		return fmt.Errorf("matrix request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Errcode string `json:"errcode"`
		}
		_ = json.Unmarshal(raw, &e)
		return &MatrixError{Status: resp.StatusCode, Errcode: e.Errcode}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("matrix response: %w", err)
		}
	}
	return nil
}

// EnsureUser makes sure @localpart exists, creating it through the
// application service when the person never opened chat.
func (m *MatrixClient) EnsureUser(ctx context.Context, localpart string) error {
	err := m.do(ctx, http.MethodPost, "/_matrix/client/v3/register", nil,
		map[string]string{"type": "m.login.application_service", "username": strings.ToLower(localpart)}, nil)
	var me *MatrixError
	if errors.As(err, &me) && me.Errcode == "M_USER_IN_USE" {
		return nil
	}
	return err
}

// CreateDirectRoom creates a direct room owned by creator and
// invites peer. Encryption is deliberately not enabled.
func (m *MatrixClient) CreateDirectRoom(ctx context.Context, creatorLocalpart, peerLocalpart string) (string, error) {
	var out struct {
		RoomID string `json:"room_id"`
	}
	err := m.do(ctx, http.MethodPost, "/_matrix/client/v3/createRoom",
		url.Values{"user_id": {m.UserID(creatorLocalpart)}},
		map[string]any{
			"is_direct": true,
			"preset":    "trusted_private_chat",
			"invite":    []string{m.UserID(peerLocalpart)},
		}, &out)
	if err != nil {
		return "", err
	}
	if out.RoomID == "" {
		return "", errors.New("matrix: createRoom returned no room_id")
	}
	return out.RoomID, nil
}

// MarkDirect records roomID under peer in the user's m.direct
// account data (the homeserver does not do it on its own), keeping
// existing entries.
func (m *MatrixClient) MarkDirect(ctx context.Context, userLocalpart, peerMatrixID, roomID string) error {
	userID := m.UserID(userLocalpart)
	path := "/_matrix/client/v3/user/" + url.PathEscape(userID) + "/account_data/m.direct"
	q := url.Values{"user_id": {userID}}

	direct := map[string][]string{}
	if err := m.do(ctx, http.MethodGet, path, q, nil, &direct); err != nil {
		var me *MatrixError
		if !errors.As(err, &me) || me.Status != http.StatusNotFound {
			return err
		}
		direct = map[string][]string{}
	}
	for _, existing := range direct[peerMatrixID] {
		if existing == roomID {
			return nil
		}
	}
	direct[peerMatrixID] = append(direct[peerMatrixID], roomID)
	return m.do(ctx, http.MethodPut, path, q, direct, nil)
}
