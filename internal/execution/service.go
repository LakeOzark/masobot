package execution

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"fmt"
	"time"

	"github.com/crustaison/masobot/internal/adapter"
	"github.com/crustaison/masobot/internal/shared"
)

// Service consumes OrderIntents and places them with Kalshi (for live)
// or simulates placement (for paper). Single Kalshi writer — eliminates
// the v2 SQLITE_BUSY storms.
type Service struct {
	db       *sql.DB
	kalshi   *adapter.Kalshi
	in       <-chan shared.OrderIntent
	dedupe   map[string]time.Time // (strategy|ticker|side) -> last_placed_ts
	dedupeMu sync.Mutex

	// 2026-06-02: DB-write health gate. If a successful Kalshi POST is followed
	// by a failed orders-table INSERT, set this until N minutes from now.
	// While set, all new LIVE intents are downgraded to PAPER — prevents the
	// scenario where disk-full silently disables dedupe + budget caps.
	dbBlackoutMu    sync.Mutex
	dbBlackoutUntil time.Time
}

func NewService(db *sql.DB, k *adapter.Kalshi, in <-chan shared.OrderIntent) *Service {
	return &Service{db: db, kalshi: k, in: in, dedupe: make(map[string]time.Time)}
}

func (s *Service) Run(ctx context.Context) {
	shared.Info("execution", "starting", nil)
	for {
		select {
		case <-ctx.Done():
			shared.Info("execution", "shutting down", nil)
			return
		case intent, ok := <-s.in:
			if !ok {
				return
			}
			go s.handle(intent)
		}
	}
}

func (s *Service) handle(intent shared.OrderIntent) {
	key := fmt.Sprintf("%s|%s|%s", intent.Strategy, intent.Ticker, intent.Side)
	// DB-backed dedupe — survives restarts. Skip if same (strategy,ticker,side)
	// was placed in the last 15 minutes (covers an entire window).
	// 2026-05-31: vacuum exempt — IOC needs to fire multiple times per cycle.
	// Its 5s IOC expiry + per-coin budget cap bound risk without dedupe.
	if !strings.HasPrefix(intent.Strategy, "pattern_no_vacuum_ioc") && !strings.HasPrefix(intent.Strategy, "pattern_no_vacuum_v2") && !strings.HasPrefix(intent.Strategy, "pattern_inline_subcent_ask") && !strings.HasPrefix(intent.Strategy, "pattern_coin_btc") && !strings.HasPrefix(intent.Strategy, "pattern_rkg") && !strings.HasPrefix(intent.Strategy, "pattern_coin_eth") && !strings.HasPrefix(intent.Strategy, "pattern_coin_sol") && !strings.HasPrefix(intent.Strategy, "pattern_coin_hype") && !strings.HasPrefix(intent.Strategy, "pattern_coin_doge") && !strings.HasPrefix(intent.Strategy, "pattern_coin_xrp") && !strings.HasPrefix(intent.Strategy, "pattern_coin_bnb") {  // sweep_3c removed 2026-06-01: AWS-only
		var recent int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM orders
			WHERE strategy=? AND ticker=? AND side=?
			  AND ts_placed >= ?`,
			intent.Strategy, intent.Ticker, intent.Side,
			time.Now().Add(-15*time.Minute).Unix()).Scan(&recent)
		if recent > 0 {
			return
		}
	}
	s.dedupeMu.Lock()
	s.dedupe[key] = time.Now()
	s.dedupeMu.Unlock()

	// 2026-05-30 USER LOCKDOWN: live emission disabled for ALL strategies except pattern_no_vacuum_ioc.
	// All other strategies forced to paper mode. Remove this block to restore live emit for all.
	// 2026-06-01: pattern_no_vacuum_ioc/v2 PAUSED live — 0.7% live WR, -$2.61 / 144 fills.
	// Stays in dedupe-exempt list above (no-op since no longer live).
	// 2026-06-01 Option A: GOLD STANDARD ONLY — pattern_l + pattern_lc live, everything else paper.
	if intent.Live && !strings.HasPrefix(intent.Strategy, "pattern_l.") && !strings.HasPrefix(intent.Strategy, "pattern_lc.")  {  // gazelle_sweep added 2026-06-03 (v0.1 verification, \$0.50/cycle cap)
		intent.Live = false
	}
	// 2026-06-02: per-strategy per-coin daily spend cap (LIVE orders only).
	// Once cumulative LIVE spend for (strategy_prefix, coin) reaches cap today,
	// further intents go to paper. Cap resets at CDT midnight.
	if intent.Live && intent.Coin != "" {
		var cap_ float64
		var prefix string
		switch {
		case strings.HasPrefix(intent.Strategy, "pattern_cheap_grid"):
			prefix = "pattern_cheap_grid"; cap_ = 2.00
		case strings.HasPrefix(intent.Strategy, "pattern_final_sniper"):
			prefix = "pattern_final_sniper"; cap_ = 2.00
		case strings.HasPrefix(intent.Strategy, "pattern_coin_btc"):
			prefix = "pattern_coin_btc"; cap_ = 2.00
		case strings.HasPrefix(intent.Strategy, "pattern_coin_eth"):
			prefix = "pattern_coin_eth"; cap_ = 2.00
		case strings.HasPrefix(intent.Strategy, "pattern_sweep_3c"):
			prefix = "pattern_sweep_3c"; cap_ = 1.00
		}
		if cap_ > 0 && s.db != nil {
			cdtMidnight := time.Now().UTC().Add(-5 * time.Hour)
			cdtMidnight = time.Date(cdtMidnight.Year(), cdtMidnight.Month(), cdtMidnight.Day(), 5, 0, 0, 0, time.UTC)
			var spent float64
			_ = s.db.QueryRow("SELECT COALESCE(SUM(count_filled * avg_fill_price), 0) FROM orders WHERE strategy LIKE ? AND coin=? AND ts_placed >= ? AND live_order_id IS NOT NULL AND live_order_id != ''",
				prefix+"%", intent.Coin, cdtMidnight.Unix()).Scan(&spent)
			if spent >= cap_ {
				intent.Live = false
			}
		}
	}
	if !intent.Live {
		s.recordPaperPlace(intent)
		return
	}
	// Live placement
	s.placeLive(intent)
}

func (s *Service) recordPaperPlace(intent shared.OrderIntent) {
	body, _ := json.Marshal(intent)
	now := time.Now().Unix()
	clientOID := randHex(8)
	_, err := s.db.Exec(`INSERT INTO orders
		(ts_placed, strategy, mode, coin, ticker, side, action, limit_price_cents,
		 count_requested, client_order_id, status, intent_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		now, intent.Strategy, intent.Mode, intent.Coin, intent.Ticker, intent.Side,
		"buy", intent.LimitCents, intent.Contracts, clientOID, "placed", string(body))
	if err != nil {
		shared.Warn("execution", "paper insert err", map[string]any{"err": err.Error()})
		return
	}
}

func (s *Service) placeLive(intent shared.OrderIntent) {
	// 2026-06-02 DB-blackout fail-safe: if recent INSERT failed,
	// downgrade further LIVE fires to PAPER so dedupe/budget remain enforceable.
	s.dbBlackoutMu.Lock()
	blackoutActive := time.Now().Before(s.dbBlackoutUntil)
	s.dbBlackoutMu.Unlock()
	if blackoutActive {
		shared.Warn("execution", "DB blackout active; downgrading to paper", map[string]any{
			"strategy": intent.Strategy, "coin": intent.Coin, "ticker": intent.Ticker,
		})
		intent.Live = false
		s.recordPaperPlace(intent)
		return
	}
	yesPrice := intent.LimitCents
	if intent.Side == "no" {
		yesPrice = 100 - intent.LimitCents
	}
	if yesPrice < 1 {
		yesPrice = 1
	}
	if yesPrice > 99 {
		yesPrice = 99
	}
	clientOID := randHex(12)
	body := map[string]any{
		"ticker":          intent.Ticker,
		"client_order_id": fmt.Sprintf("v3_%s_%s", clientOID, intent.Strategy[:8]),
		"type":            "limit",
		"action":          "buy",
		"side":            intent.Side,
		"count":           intent.Contracts,
		"yes_price":       yesPrice,
	}
	// Sub-cent pricing: when LimitDollars is set, also send yes_price_dollars
	// (e.g., 0.001 = 0.1¢). Kalshi crypto markets use 0.1¢ ticks below $0.10
	// and above $0.90, penny ticks in between. The dollar field is what allows
	// us to express 0.1¢ — integer yes_price can only express whole cents.
	if intent.LimitDollars > 0 {
		yesPriceDollars := intent.LimitDollars
		if intent.Side == "no" {
			yesPriceDollars = 1.0 - intent.LimitDollars
		}
		// Clamp to valid Kalshi range
		if yesPriceDollars < 0.001 {
			yesPriceDollars = 0.001
		}
		if yesPriceDollars > 0.999 {
			yesPriceDollars = 0.999
		}
		// Round to 3 decimals (the finest granularity Kalshi supports)
		yesPriceDollars = float64(int(yesPriceDollars*1000+0.5)) / 1000.0
		delete(body, "yes_price"); body["yes_price_dollars"] = fmt.Sprintf("%.3f", yesPriceDollars)
	}
	// IOC mode — order expires immediately if not fully matched. Used by
	// pattern_l_discover to lift available asks at trigger moment instead of
	// resting at the floor.
	if intent.Mode == "ioc" {
		body["expiration_ts"] = time.Now().Unix() + 60
	}
	if intent.Mode == "ioc_15" {
		body["expiration_ts"] = time.Now().Unix() + 15
	}
	// taker_ioc — 2026-05-30: new mode for true taker behavior.
	// Existing Mode=="taker" was BROKEN (rested as maker because no
	// expiration_ts was set). New strategies opt-in to true taker via this
	// mode; existing strategies remain on legacy buggy behavior until verified.
	if intent.Mode == "taker_ioc" {
		// +5s window (was +1) — absorbs network latency/clock skew.
		// Kalshi rejects with EXPIRED_TIMESTAMP if our timestamp already past.
		// Wide enough for reliable acceptance, short enough for IOC semantics.
		body["expiration_ts"] = time.Now().Unix() + 5
	}
	st, resp, err := s.kalshi.Post("/portfolio/orders", body)
	if err != nil {
		shared.Warn("execution", "live POST err", map[string]any{"err": err.Error()})
		return
	}
	respStr := string(resp)
	now := time.Now().Unix()
	intentJSON, _ := json.Marshal(intent)
	var liveOID string
	var status string
	if st >= 200 && st < 300 {
		var parsed struct {
			Order struct {
				OrderID string `json:"order_id"`
			} `json:"order"`
		}
		if json.Unmarshal(resp, &parsed) == nil {
			liveOID = parsed.Order.OrderID
		}
		status = "placed"
		shared.Info("execution", "LIVE placed", map[string]any{
			"strategy": intent.Strategy, "coin": intent.Coin, "ticker": intent.Ticker,
			"side": intent.Side, "limit": intent.LimitCents, "contracts": intent.Contracts,
			"oid": liveOID,
		})
	} else {
		status = "rejected"
		shared.Warn("execution", "LIVE rejected", map[string]any{
			"status": st, "resp": respStr[:min(200, len(respStr))],
		})
	}
	_, dbErr := s.db.Exec(`INSERT INTO orders
		(ts_placed, strategy, mode, coin, ticker, side, action, limit_price_cents,
		 count_requested, client_order_id, live_order_id, status, intent_json, response_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		now, intent.Strategy, intent.Mode, intent.Coin, intent.Ticker, intent.Side,
		"buy", intent.LimitCents, intent.Contracts, clientOID, liveOID, status,
		string(intentJSON), respStr)
	if dbErr != nil {
		// CRITICAL: order placed on Kalshi but not recorded locally. Without this
		// log row, dedupe + budget caps become blind to this fire and may permit
		// further fires that should have been blocked.
		shared.Err("execution", "CRITICAL: LIVE order DB INSERT failed; entering blackout", map[string]any{
			"err": dbErr.Error(), "oid": liveOID, "strategy": intent.Strategy,
			"ticker": intent.Ticker, "coin": intent.Coin, "contracts": intent.Contracts,
		})
		s.dbBlackoutMu.Lock()
		s.dbBlackoutUntil = time.Now().Add(5 * time.Minute)
		s.dbBlackoutMu.Unlock()
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func min(a, b int) int { if a < b { return a }; return b }
