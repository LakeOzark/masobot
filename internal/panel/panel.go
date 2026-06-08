package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// Panel runs every N hours, collects context, calls LLM(s), records reviews.
// For tonight's MVP: skeleton only — calls happen but LLM provider stubbed.
// Phase 2: wire actual MiniMax/Gemma/Cerebras callers.
type Panel struct {
	db       *sql.DB
	interval time.Duration
}

func New(db *sql.DB, intervalHours int) *Panel {
	return &Panel{db: db, interval: time.Duration(intervalHours) * time.Hour}
}

func (p *Panel) Run(ctx context.Context) {
	shared.Info("panel", "starting", map[string]any{"interval": p.interval.String()})
	tk := time.NewTicker(p.interval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			p.runReview()
		}
	}
}

func (p *Panel) runReview() {
	now := time.Now()
	windowStart := now.Add(-p.interval).Unix()
	windowEnd := now.Unix()
	ctx := p.collectContext(windowStart, windowEnd)
	ctxJSON, _ := json.Marshal(ctx)

	// LLM CALL STUB — Phase 2 wires actual providers.
	// For now we just log + record the review with empty consensus.
	llmResponses := map[string]any{
		"_stub": "Phase 2 will populate with MiniMax/Gemma/Cerebras/OpenRouter responses",
		"context_size_bytes": len(ctxJSON),
	}
	llmJSON, _ := json.Marshal(llmResponses)
	consensus := map[string]any{
		"applied_tweaks": []any{},
		"deferred": []any{},
		"notes": "panel framework live, providers wired in Phase 2",
	}
	consensusJSON, _ := json.Marshal(consensus)
	appliedJSON, _ := json.Marshal([]any{})

	_, err := p.db.Exec(`INSERT INTO panel_reviews
		(ts, window_start, window_end, context_json, llm_responses_json, consensus_json, applied_json)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		now.Unix(), windowStart, windowEnd,
		string(ctxJSON), string(llmJSON), string(consensusJSON), string(appliedJSON))
	if err != nil {
		shared.Warn("panel", "insert err", map[string]any{"err": err.Error()})
		return
	}
	shared.Info("panel", "review recorded (stub)", map[string]any{
		"ctx_bytes": len(ctxJSON), "window_hours": int(p.interval.Hours()),
	})
}

type strategyStats struct {
	Strategy string `json:"strategy"`
	N        int    `json:"n"`
	Wins     int    `json:"wins"`
	Losses   int    `json:"losses"`
	PnL      float64 `json:"pnl"`
}

func (p *Panel) collectContext(start, end int64) map[string]any {
	out := map[string]any{
		"window_start_utc": time.Unix(start, 0).UTC().Format(time.RFC3339),
		"window_end_utc":   time.Unix(end, 0).UTC().Format(time.RFC3339),
	}

	// Per-strategy stats in this window
	var ss []strategyStats
	rows, err := p.db.Query(`SELECT strategy, COUNT(*),
		SUM(CASE WHEN result='WIN' THEN 1 ELSE 0 END),
		SUM(CASE WHEN result='LOSS' THEN 1 ELSE 0 END),
		ROUND(COALESCE(SUM(pnl_usd),0), 4)
		FROM orders WHERE ts_placed >= ? AND ts_placed < ?
		GROUP BY strategy`, start, end)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var s strategyStats
			rows.Scan(&s.Strategy, &s.N, &s.Wins, &s.Losses, &s.PnL)
			ss = append(ss, s)
		}
	}
	out["strategies"] = ss

	// Whale activity in window
	var whaleN int
	p.db.QueryRow(`SELECT COUNT(DISTINCT taker_nick) FROM kalshi_tape
		WHERE ts >= ? AND ts < ? AND taker_nick != ''`, start, end).Scan(&whaleN)
	out["unique_whales_active"] = whaleN

	// Total tick rate
	var ticks int
	p.db.QueryRow(`SELECT COUNT(*) FROM kalshi_ticks WHERE ts >= ? AND ts < ?`,
		start, end).Scan(&ticks)
	out["ticks_collected"] = ticks
	return out
}

func (p *Panel) String() string {
	return fmt.Sprintf("Panel(interval=%v)", p.interval)
}
