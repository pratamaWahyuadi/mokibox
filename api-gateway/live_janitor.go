package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/handlers"
)

// runLiveJanitor ends abandoned live streams and purges live-chat history
// past LIVE_CHAT_RETENTION. Both jobs are best-effort: a transient database
// error is logged and retried on the next tick.
func runLiveJanitor(ctx context.Context, live *handlers.LiveHandler, chat *handlers.LiveChatHandler, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sweep := func() {
		ended, err := live.SweepAbandonedStreams(ctx)
		if err != nil {
			slog.Error("live abandoned-stream sweep failed", "err", err)
		} else if ended > 0 {
			slog.Info("live abandoned-stream sweep", "ended", ended)
		}
		if chat != nil {
			purged, err := chat.PurgeExpired(ctx)
			if err != nil {
				slog.Error("live chat retention purge failed", "err", err)
			} else if purged > 0 {
				slog.Info("live chat retention purge", "deleted", purged)
			}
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
