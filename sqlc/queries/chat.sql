-- Chat DM (Matrix application service). See migrations/022_chat_dm.sql.

-- name: LockChatDMPair :exec
-- Serialises concurrent POST /api/chat/dm for the same pair
-- until the surrounding transaction ends.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(pair_key)::text, 0));

-- name: GetChatDMRoom :one
SELECT room_id
FROM chat_dm_rooms
WHERE user_low = sqlc.arg(user_low) AND user_high = sqlc.arg(user_high);

-- name: InsertChatDMRoom :exec
INSERT INTO chat_dm_rooms (user_low, user_high, room_id)
VALUES (sqlc.arg(user_low), sqlc.arg(user_high), sqlc.arg(room_id));

-- name: IsChatBlockedEitherWay :one
SELECT EXISTS (
    SELECT 1 FROM dm_blocks
    WHERE (blocker_id = sqlc.arg(user_a) AND blocked_id = sqlc.arg(user_b))
       OR (blocker_id = sqlc.arg(user_b) AND blocked_id = sqlc.arg(user_a))
)::boolean AS blocked;

-- name: HasActiveMarketplaceContactPair :one
-- True when the two users hold a live (not revoked, not expired)
-- contact grant for this listing, in either buyer/seller order.
SELECT EXISTS (
    SELECT 1 FROM marketplace_contacts c
    WHERE c.listing_id = sqlc.arg(listing_id)
      AND c.revoked_at IS NULL
      AND c.expires_at > NOW()
      AND ((c.buyer_user_id = sqlc.arg(user_a) AND c.seller_user_id = sqlc.arg(user_b))
        OR (c.buyer_user_id = sqlc.arg(user_b) AND c.seller_user_id = sqlc.arg(user_a)))
)::boolean AS granted;

-- name: ListActiveUsersByZitadelIDs :many
-- Matrix localparts are the lower-cased Zitadel sub.
SELECT *
FROM users
WHERE is_active = TRUE
  AND lower(zitadel_id) = ANY(sqlc.arg(zitadel_ids)::text[]);
