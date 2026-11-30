package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/handlers"
)

func runLiveJanitor(ctx context.Context, live *handlers.LiveHandler, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sweep := func() {
		ended, err := live.SweepAbandonedStreams(ctx)
		if err != nil {
			slog.Error("live abandoned-stream sweep failed", "err", err)
		} else if ended > 0 {
			slog.Info("live abandoned-stream sweep", "ended", ended)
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
