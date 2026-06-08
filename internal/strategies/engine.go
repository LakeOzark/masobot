package strategies

import (
	"database/sql"
	"context"
	"time"

	"github.com/crustaison/masobot/internal/market"
	"github.com/crustaison/masobot/internal/shared"
)

type Engine struct {
	db         *sql.DB
	state      *market.State
	strategies []Strategy
	Out        chan shared.OrderIntent
}

func NewEngine(db *sql.DB, state *market.State) *Engine {
	return &Engine{
		db: db,
		state: state,
		strategies: []Strategy{
			// masobot — starter bot with the two production strategies only.
			// pattern_l and pattern_lc are the gold-standard 99%+ WR engines.
			// Add more later as you learn how they work.
			NewPatternL(db),
			NewPatternLC(db),
		},
		Out: make(chan shared.OrderIntent, 512),
	}
}

func (e *Engine) Run(ctx context.Context) {
	shared.Info("engine", "starting", map[string]any{"strategies": len(e.strategies)})
	tk := time.NewTicker(1 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			shared.Info("engine", "shutting down", nil)
			close(e.Out)
			return
		case <-tk.C:
			now := time.Now()
			// 2026-06-03: pause during Kalshi WEEKLY maintenance window
			// (Thursday 3-5 AM ET = Thursday 7-9 UTC). Confirmed by user 2026-06-03.
			utc := now.UTC()
			if utc.Weekday() == time.Thursday && utc.Hour() >= 7 && utc.Hour() < 9 {
				continue
			}
			snaps := e.state.ActiveTickers()
			intents := 0
			for _, snap := range snaps {
				for _, strat := range e.strategies {
					if !strat.Enabled() {
						continue
					}
					for _, intent := range strat.Evaluate(now, snap, e.state) {
						select {
						case e.Out <- intent:
							intents++
						default:
							shared.Warn("engine", "channel full", nil)
						}
					}
				}
			}
			if intents > 0 {
				shared.Info("engine", "evaluated", map[string]any{"snaps": len(snaps), "intents": intents})
			}
		}
	}
}

// FastFire evaluates ALL strategies against a single new snapshot SYNCHRONOUSLY.
// Designed to be called from state.OnNewTicker hook so we hit the queue within
// ~100ms of a ticker becoming available, not waiting for the engine tick.
func (e *Engine) FastFire(snap shared.MarketSnapshot) {
	now := time.Now()
	for _, strat := range e.strategies {
		if !strat.Enabled() {
			continue
		}
		for _, intent := range strat.Evaluate(now, snap, e.state) {
			select {
			case e.Out <- intent:
			default:
				shared.Warn("engine", "FastFire channel full", map[string]any{"ticker": snap.Ticker})
			}
		}
	}
}
