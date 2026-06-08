package adapter

import (
	"context"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

func (k *Kalshi) Run(ctx context.Context) {
	shared.Info("adapter", "starting", nil)
	st, _, err := k.Get("/portfolio/balance")
	if err != nil {
		shared.Err("adapter", "balance check failed", map[string]any{"err": err.Error()})
		return
	}
	shared.Info("adapter", "kalshi reachable", map[string]any{"status": st})

	k.SeedWatchlist()

	go k.runCollector(ctx)
	go k.runTapeCollector(ctx)
	go k.runWatchlistTape(ctx)
	go k.runReconciliation(ctx)
	go k.runResultsFetcher(ctx)
	go NewWSStream(k, globalIntents).Run(ctx)

	tk := time.NewTicker(5 * time.Minute)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			shared.Info("adapter", "shutting down", nil)
			return
		case <-tk.C:
			shared.Info("adapter", "heartbeat", nil)
		}
	}
}
