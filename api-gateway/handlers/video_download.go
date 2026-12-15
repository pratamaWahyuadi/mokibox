// Package handlers - video_download.go implements the video
// download surface introduced by issue #121:
//
//	GET   /api/videos/:id/download              - presigned MP4 URL
//	PATCH /api/videos/:id/download-permission   - owner switch
//
// The API never streams bytes through the gateway and never
// exposes an R2 object key. The download endpoint reuses the
// same visibility rule as the detail/playlist endpoints and
// then issues a short-lived presigned GET whose
// Content-Disposition is baked into the signature, so the
// browser saves `mokibox-...mp4` instead of an opaque hash.
//
// Status mapping (issue #121):
//   - 401: route-level auth (no token).
//   - 404: video missing, DELETED (also for its owner), or
//     not visible to the caller (anti-enumeration).
//   - 403 DOWNLOAD_DISABLED: visible video but the owner
//     switched downloads off.
//   - 409 DOWNLOAD_NOT_READY: visible video without a
//     completed MP4 artifact (processing/remux failed).
//   - 200: JSON envelope with the presigned URL.
package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// downloadContentType is fixed: the worker only publishes
// H.264/AAC MP4 with faststart, never the original upload.
const downloadContentType = "video/mp4"

// downloadKeyPrefix guards against a manually-edited DB row
// pointing the presigner at an unrelated object. The worker
// always writes downloads/<video_id>/video.mp4.
const downloadKeyPrefix = "downloads/"

// videoDownloadResponse is the on-the-wire shape of
// GET /api/videos/:id/download. The URL is short-lived; the
// client should follow it immediately rather than caching it.
type videoDownloadResponse struct {
	VideoID          uuid.UUID `json:"video_id"`
	DownloadURL      string    `json:"download_url"`
	Filename         string    `json:"filename"`
	SizeBytes        int64     `json:"size_bytes"`
	ExpiresInSeconds int       `json:"expires_in_seconds"`
}

// updateDownloadPermissionRequest is the body of
// PATCH /api/videos/:id/download-permission. The pointer
// distinguishes "omitted" from an explicit false.
type updateDownloadPermissionRequest struct {
	AllowDownload *bool `json:"allow_download"`
}

// updateDownloadPermissionResponse is deliberately small:
// the client already has the VideoObject from the detail
// call and only needs the new switch value.
type updateDownloadPermissionResponse struct {
	VideoID       uuid.UUID `json:"video_id"`
	AllowDownload bool      `json:"allow_download"`
}

// DownloadVideo issues a presigned GET for the dedicated MP4
// artifact. See the package comment for the full status
// matrix.
func (h *VideoHandler) DownloadVideo(c echo.Context) error {
	if h.Queries == nil || h.R2 == nil || h.Cfg == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "video handler not configured"))
	}
	viewer, ok := middleware.UserFromContext(c)
	if !ok || viewer == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	videoID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid video id"))
	}

	ctx := c.Request().Context()
	video, err := assertVideoOwnerOrVisible(ctx, h.Queries, viewer.ID, videoID)
	if err != nil {
		return shared.RespondError(c, err)
	}

	// The owner still sees the row during the 24h cleanup grace
	// period; to every client a deleted video is simply gone (#150).
	if video.Status == "DELETED" {
		return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "video not found"))
	}

	isOwner := video.UserID == viewer.ID
	// A visible video whose owner disabled downloads is a
	// deliberate 403 (the resource is visible, the action is
	// denied). Anonymous callers never reach this endpoint
	// because the route requires auth.
	if !isOwner && !video.AllowDownload {
		return shared.RespondError(c, shared.Wrap(shared.ErrDownloadDisabled, "downloads are disabled for this video"))
	}
	if video.Status != "READY" || !video.DownloadKey.Valid || video.DownloadKey.String == "" {
		return shared.RespondError(c, shared.Wrap(shared.ErrDownloadNotReady, "download artifact is not ready"))
	}
	key := video.DownloadKey.String
	if !strings.HasPrefix(key, downloadKeyPrefix) {
		slog.Error("download artifact key is outside the downloads/ prefix",
			"video_id", videoID, "key", key)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "invalid download artifact"))
	}

	size, err := h.R2.HeadObject(ctx, key)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			return shared.RespondError(c, shared.Wrap(shared.ErrDownloadNotReady, "download artifact is missing"))
		}
		slog.Error("HeadObject download artifact failed", "err", err, "video_id", videoID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "inspect download artifact"))
	}

	ttl := downloadURLTTL(h.Cfg)
	filename := downloadFilename(video.Title, video.ID)
	url, err := h.R2.PresignGetAttachment(ctx, key, filename, downloadContentType, ttl)
	if err != nil {
		slog.Error("PresignGetAttachment failed", "err", err, "video_id", videoID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "sign download URL"))
	}

	// Structured log only: issue #121 deliberately does not
	// add a downloads_count column. Never log the key or URL.
	slog.Info("video download issued",
		"video_id", videoID,
		"user_id", viewer.ID,
		"owner", isOwner,
		"size_bytes", size,
	)

	return shared.RespondOK(c, videoDownloadResponse{
		VideoID:          video.ID,
		DownloadURL:      url,
		Filename:         filename,
		SizeBytes:        size,
		ExpiresInSeconds: int(ttl.Seconds()),
	})
}

// UpdateDownloadPermission flips the per-video owner switch.
// The query itself enforces ownership + non-DELETED status;
// a zero-row result collapses to 404 so a non-owner cannot
// distinguish "not yours" from "does not exist".
func (h *VideoHandler) UpdateDownloadPermission(c echo.Context) error {
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "video handler not configured"))
	}
	viewer, ok := middleware.UserFromContext(c)
	if !ok || viewer == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	videoID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid video id"))
	}
	var req updateDownloadPermissionRequest
	if err := c.Bind(&req); err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid JSON body"))
	}
	if req.AllowDownload == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "allow_download is required"))
	}

	updated, err := h.Queries.UpdateVideoDownloadPermission(c.Request().Context(), db.UpdateVideoDownloadPermissionParams{
		ID:            videoID,
		UserID:        viewer.ID,
		AllowDownload: *req.AllowDownload,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "video not found"))
		}
		slog.Error("UpdateVideoDownloadPermission failed", "err", err, "video_id", videoID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "update download permission"))
	}

	slog.Info("video download permission changed",
		"video_id", videoID,
		"user_id", viewer.ID,
		"allow_download", updated.AllowDownload,
	)
	return shared.RespondOK(c, updateDownloadPermissionResponse{
		VideoID:       updated.ID,
		AllowDownload: updated.AllowDownload,
	})
}

// downloadURLTTL returns the configured presign lifetime with
// the documented 5-minute fallback for tests/old configs.
func downloadURLTTL(cfg *shared.APIConfig) time.Duration {
	if cfg != nil && cfg.DownloadURLTTL > 0 {
		return cfg.DownloadURLTTL
	}
	return 5 * time.Minute
}

// downloadFilename builds a stable, human-readable filename:
// <sanitized-title>-<short-id>.mp4. The id suffix keeps two
// videos with the same title from colliding in the user's
// Downloads folder. The title may contain Unicode letters; the
// R2 presigner derives the ASCII fallback and the RFC 5987
// `filename*` parameter from it.
func downloadFilename(title sql.NullString, id uuid.UUID) string {
	base := "video"
	if title.Valid && strings.TrimSpace(title.String) != "" {
		base = sanitizeDownloadFilename(title.String)
	}
	return fmt.Sprintf("%s-%s.mp4", base, id.String()[:8])
}

// sanitizeDownloadFilename keeps Unicode letters, digits and
// combining marks, maps every other run (spaces, punctuation,
// quotes, CR/LF, path separators, emoji, bidi/control
// characters) to a single "-". Bidi overrides (category Cf) and
// controls are never kept, so a title cannot spoof the file
// extension in the save dialog.
func sanitizeDownloadFilename(s string) string {
	var b strings.Builder
	lastDash := true
	runes := 0
	for _, r := range s {
		if runes >= 60 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			b.WriteRune(r)
			lastDash = false
			runes++
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
			runes++
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "video"
	}
	return out
}
