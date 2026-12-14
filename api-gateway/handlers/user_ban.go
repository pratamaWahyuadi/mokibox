package handlers

import (
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
)

// userBanStatusResponse is the self-service view of the caller's ban
// period. It is one of the four paths a banned account may still
// reach (middleware.banExemptPath), so it must never require anything
// beyond the already-resolved user row.
type userBanStatusResponse struct {
	IsBanned    bool       `json:"is_banned"`
	BanID       *uuid.UUID `json:"ban_id"`
	Reason      string     `json:"reason"`
	BannedAt    *string    `json:"banned_at"`
	BannedUntil *string    `json:"banned_until"`
}

// GetBanStatus handles GET /api/users/me/ban. A banned account uses
// this to show the reason and remaining duration; a clean account gets
// is_banned=false. Expired bans are treated as clean even if the
// columns have not been cleared yet, matching the SQL predicate used
// by every public read.
func (h *UserHandler) GetBanStatus(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}

	resp := userBanStatusResponse{}
	if !shared.BanActive(user.BannedAt, user.BannedUntil) {
		return shared.RespondOK(c, resp)
	}

	resp.IsBanned = true
	resp.Reason = user.BanReason
	if user.BanID.Valid {
		banID := user.BanID.UUID
		resp.BanID = &banID
	}
	bannedAt := rfc3339(user.BannedAt.Time)
	resp.BannedAt = &bannedAt
	if user.BannedUntil.Valid {
		bannedUntil := rfc3339(user.BannedUntil.Time)
		resp.BannedUntil = &bannedUntil
	}
	return shared.RespondOK(c, resp)
}
