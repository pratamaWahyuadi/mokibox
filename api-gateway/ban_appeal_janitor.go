package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// staleBanAppealCloser is the single query the appeal janitor needs.
// It lives in api-gateway rather than the transcoder worker because
// the worker DB role has no access to users.
type staleBanAppealCloser interface {
	CloseStaleBanAppeals(ctx context.Context) (int64, error)
}

// runBanAppealJanitor closes open appeals whose ban period is no
// longer active (timed ban expired, admin unbanned, or the account
// was deleted). Closing is idempotent; failures are logged and
// retried on the next tick.
func runBanAppealJanitor(ctx context.Context, store staleBanAppealCloser, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sweep := func() {
		closed, err := closeStaleBanAppeals(ctx, store)
		if err != nil {
			slog.Error("ban appeal expiry sweep failed", "err", err)
		} else if closed > 0 {
			slog.Info("ban appeal expiry sweep", "closed", closed)
		}
	}
	sweep()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}

func closeStaleBanAppeals(ctx context.Context, store staleBanAppealCloser) (int64, error) {
	if store == nil {
		return 0, fmt.Errorf("ban appeal store is nil")
	}
	closed, err := store.CloseStaleBanAppeals(ctx)
	if err != nil {
		return 0, fmt.Errorf("close stale ban appeals: %w", err)
	}
	return closed, nil
}
