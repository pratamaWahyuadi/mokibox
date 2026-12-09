package handlers

import (
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
)

// ChatHandler exchanges an authenticated Zitadel session for a short-lived
// JWT that Tuwunel accepts as a login token (issue #131).
//
// Sub mapping decision: the JWT `sub` is the Zitadel `sub` (users.zitadel_id).
// Tuwunel lower-cases it into the Matrix localpart, so the Matrix ID is
// @<zitadel_id>:<server_name>: stable, unique, and independent of the
// random local username.
type ChatHandler struct {
	secret   string
	issuer   string
	audience string
	ttl      time.Duration
	now      func() time.Time
}

// NewChatHandler builds the handler from validated config.
func NewChatHandler(secret, issuer, audience string, ttl time.Duration) *ChatHandler {
	return &ChatHandler{secret: secret, issuer: issuer, audience: audience, ttl: ttl, now: time.Now}
}

type chatTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
	UserID    string `json:"matrix_localpart"`
}

// IssueToken handles POST /api/chat/token (auth required).
func (h *ChatHandler) IssueToken(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "user not in context"))
	}
	token, exp, err := shared.SignChatJWT(user.ZitadelID, h.issuer, h.audience, h.secret, h.ttl, h.now())
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "sign chat token"))
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return shared.RespondOK(c, chatTokenResponse{
		Token:     token,
		ExpiresAt: exp.UTC().Format(time.RFC3339),
		UserID:    strings.ToLower(user.ZitadelID),
	})
}
