package handlers

import (
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

const banAppealMessageMaxRunes = 2000

// userBanStatusResponse is the self-service view of the caller's ban
// period. It is one of the four paths a banned account may still
// reach (middleware.banExemptPath), so it must never require anything
// beyond the already-resolved user row.
type userBanStatusResponse struct {
	IsBanned    bool               `json:"is_banned"`
	BanID       *uuid.UUID         `json:"ban_id"`
	Reason      string             `json:"reason"`
	BannedAt    *string            `json:"banned_at"`
	BannedUntil *string            `json:"banned_until"`
	Appeal      *banAppealResponse `json:"appeal"`
}

// banAppealResponse is the user-facing view of one appeal. Banned
// users may only see their own appeal through GET /users/me/ban and
// POST /users/me/ban-appeal.
type banAppealResponse struct {
	ID           uuid.UUID `json:"id"`
	BanID        uuid.UUID `json:"ban_id"`
	Status       string    `json:"status"`
	Message      string    `json:"message"`
	ReviewReason string    `json:"review_reason,omitempty"`
	ReviewedAt   *string   `json:"reviewed_at"`
	CreatedAt    string    `json:"created_at"`
}

func banAppealResponseFromDB(row db.BanAppeal) banAppealResponse {
	resp := banAppealResponse{
		ID:           row.ID,
		BanID:        row.BanID,
		Status:       row.Status,
		Message:      row.Message,
		ReviewReason: row.ReviewReason,
		CreatedAt:    rfc3339(row.CreatedAt),
	}
	if row.ReviewedAt.Valid {
		v := rfc3339(row.ReviewedAt.Time)
		resp.ReviewedAt = &v
	}
	return resp
}

// GetBanStatus handles GET /api/users/me/ban. A banned account uses
// this to show the reason and remaining duration; a clean account gets
// is_banned=false. Expired bans are treated as clean even if the
// columns have not been cleared yet, matching the SQL predicate used
// by every public read. The latest appeal for the current ban period,
// if any, is included so the client can show its status.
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
	if user.BanID.Valid && h.Queries != nil {
		appeal, err := h.Queries.GetLatestBanAppealForUser(c.Request().Context(), db.GetLatestBanAppealForUserParams{
			UserID: user.ID,
			BanID:  user.BanID.UUID,
		})
		switch {
		case err == nil:
			item := banAppealResponseFromDB(appeal)
			resp.Appeal = &item
		case errors.Is(err, sql.ErrNoRows):
			// No appeal yet for this ban period.
		default:
			slog.Error("get ban appeal failed", "err", err, "user_id", user.ID)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load ban appeal"))
		}
	}
	return shared.RespondOK(c, resp)
}

type submitBanAppealRequest struct {
	Message string `json:"message"`
}

// SubmitBanAppeal handles POST /api/users/me/ban-appeal. A banned
// account gets one appeal per ban period; the ban_id minted at ban
// time makes the unique index authoritative even under concurrent
// submissions. The path is ban-exempt in the middleware so a freshly
// banned user can still reach it.
func (h *UserHandler) SubmitBanAppeal(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	if !shared.BanActive(user.BannedAt, user.BannedUntil) || !user.BanID.Valid {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "account is not banned"))
	}
	var req submitBanAppealRequest
	if err := c.Bind(&req); err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid JSON body"))
	}
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "message is required"))
	}
	if len([]rune(req.Message)) > banAppealMessageMaxRunes {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "message is too long"))
	}
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "user handler not configured"))
	}
	appeal, err := h.Queries.CreateBanAppeal(c.Request().Context(), db.CreateBanAppealParams{
		BanID:   user.BanID.UUID,
		UserID:  user.ID,
		Message: req.Message,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return shared.RespondError(c, shared.Wrap(shared.ErrAppealConflict, "an appeal for this ban period already exists"))
		}
		slog.Error("create ban appeal failed", "err", err, "user_id", user.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "create ban appeal"))
	}
	return shared.RespondCreated(c, banAppealResponseFromDB(appeal))
}
