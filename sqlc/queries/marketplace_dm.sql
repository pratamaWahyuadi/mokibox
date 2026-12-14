-- Marketplace contact grants a temporary DM channel between buyer and
-- seller even when they do not mutually follow. This is the marketplace
-- variant of the mutual-follow check; DM blocks always win.
-- name: IsDMRecipientAllowed :one
SELECT EXISTS (
    SELECT 1
    FROM users sender
    JOIN users recipient ON recipient.id = $2
    WHERE sender.id = $1
      AND sender.is_active = TRUE
      AND recipient.is_active = TRUE
      AND NOT user_is_banned(recipient.banned_at, recipient.banned_until)
      AND NOT EXISTS (
          SELECT 1 FROM dm_blocks
          WHERE (blocker_id = sender.id AND blocked_id = recipient.id)
             OR (blocker_id = recipient.id AND blocked_id = sender.id)
      )
      AND (
          (
              EXISTS (
                  SELECT 1 FROM follows
                  WHERE follower_id = sender.id AND followee_id = recipient.id
              )
              AND EXISTS (
                  SELECT 1 FROM follows
                  WHERE follower_id = recipient.id AND followee_id = sender.id
              )
          )
          OR EXISTS (
              SELECT 1 FROM marketplace_contacts c
              WHERE ((c.buyer_user_id = sender.id AND c.seller_user_id = recipient.id)
                     OR (c.buyer_user_id = recipient.id AND c.seller_user_id = sender.id))
                 AND c.revoked_at IS NULL
                 AND c.expires_at > NOW()
          )
      )
);
