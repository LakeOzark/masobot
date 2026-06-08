package strategies

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/crustaison/masobot/internal/market"
	"github.com/crustaison/masobot/internal/shared"
)

// PatternL is the merged Pattern L + Pattern 90 engine.
// Places 1¢ × 3 NO bids AND 99¢ × 3 YES bids on every active window's late portion.
// Whales (reverend, missing.ox, szg, etc.) prove this works at 95-100% WR.
//
// Lottery on both sides: most rests expire unfilled (no cost), the few that
// fill when no_ask flashes to 1¢ (or yes_ask flashes to 99¢) print +$0.95-0.99/contract.
type PatternL struct {
	enabled       bool
	contractsRest int
	slMinSecs     int
	slMaxSecs     int
	db            *sql.DB
	liveYesMaker  map[string]int
	liveNoMaker   map[string]int
	liveNoBuyer   map[string]int
	// Hard kill-switch on cumulative LIVE pnl since reset.
	// When sum(pnl_usd) on live orders placed after budgetResetTs
	// drops below -budgetUSD, no more live fires until reset.
	budgetUSD       float64
	budgetResetTs   int64
	liveCoinBudget  map[string]float64 // per-coin kill switch (max cumulative loss per coin)
	// Sudden-death per-coin kill: after boostResetTs, if a coin
	// accrues >= liveCoinLossKill[coin] losses, it stops firing.
	// Lets us scale aggressively with a hard tripwire.
	boostResetTs     int64
	liveCoinLossKill map[string]int
}

func NewPatternL(db *sql.DB) *PatternL {
	return &PatternL{
		enabled:       true,
		contractsRest: 1, // masobot: conservative 1 contract per fire
		slMinSecs:     5,
		slMaxSecs:     100,
		db:            db,
		// masobot: 1 contract on all enabled coins (BNB starts disabled)
		liveYesMaker: map[string]int{"DOGE": 1, "XRP": 1, "ETH": 1, "SOL": 1},
		liveNoMaker:  map[string]int{"ETH": 1, "SOL": 1, "BTC": 1},
		liveNoBuyer:  map[string]int{"DOGE": 1, "XRP": 1, "ETH": 1, "SOL": 1},
		budgetUSD:     2.00, // masobot: $2 daily global L budget — protects new bot from blow-up
		budgetResetTs: 1779645253,
		liveCoinBudget: map[string]float64{
			"HYPE": 1.00,
			"DOGE": 1.00,
			"XRP":  1.00,
			"ETH":  1.00,
			"SOL":  1.00,
			"BTC":  1.00,
		},
		// 1 loss on any coin shuts it off for the day. Tight protection.
		boostResetTs:     1780343667,
		liveCoinLossKill: map[string]int{"HYPE": 1, "DOGE": 1, "XRP": 1, "ETH": 1, "SOL": 1, "BTC": 1},
	}
}



// liveBudgetExceeded returns true if cumulative pnl on LIVE pattern_l orders
// placed after budgetResetTs is below -budgetUSD. Skips all live fires once
// this trips. Cleared by resetting budgetResetTs to a newer timestamp.
func (s *PatternL) liveBudgetExceeded() bool {
	if s.db == nil || s.budgetUSD <= 0 {
		return false
	}
	var pnl float64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(pnl_usd), 0)
		FROM orders
		WHERE strategy LIKE 'pattern_l.%'
		  AND live_order_id != ''
		  AND ts_placed >= ?
		  AND pnl_usd IS NOT NULL`, s.budgetResetTs).Scan(&pnl)
	if err != nil {
		return false
	}
	return pnl <= -s.budgetUSD
}


// liveCoinKillByLossCount returns true if the coin has accumulated at least
// liveCoinLossKill[coin] losses (result='LOSS') on LIVE pattern_l orders since
// boostResetTs. Used as a sudden-death tripwire for boosted coins.
func (s *PatternL) liveCoinKillByLossCount(coin string) bool {
	if s.db == nil || s.boostResetTs == 0 {
		return false
	}
	maxLosses, ok := s.liveCoinLossKill[coin]
	if !ok || maxLosses <= 0 {
		return false
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*)
		FROM orders
		WHERE coin = ?
		  AND strategy LIKE 'pattern_l.%'
		  AND live_order_id != ''
		  AND ts_placed >= ?
		  AND result = 'LOSS' `, coin, s.boostResetTs).Scan(&n)
	if err != nil {
		return false
	}
	return n >= maxLosses
}

// liveCoinBudgetExceeded returns true if cumulative LIVE pnl on this specific coin
// (across all pattern_l.* legs) has fallen below the per-coin budget.
// Independent of the global liveBudgetExceeded — both must pass for a fire.
func (s *PatternL) liveCoinBudgetExceeded(coin string) bool {
	if s.db == nil {
		return false
	}
	budget, ok := s.liveCoinBudget[coin]
	if !ok || budget <= 0 {
		return false
	}
	var pnl float64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(pnl_usd), 0)
		FROM orders
		WHERE strategy LIKE 'pattern_l.%'
		  AND coin=?
		  AND live_order_id != ''
		  AND ts_placed >= ?
		  AND pnl_usd IS NOT NULL`, coin, s.budgetResetTs).Scan(&pnl)
	return pnl <= -budget
}

// liveSpot pulls latest underlying USD.
// 2026-06-02: prefer Coinbase WS spot (sub-second fresh) over coin_spot
// (Kalshi 1Hz poll). Fixes stale-spot drift gate misses on SOL/HYPE-style
// spike-to-gate flip losses.
func (s *PatternL) liveSpot(coin string) float64 {
	if s.db == nil {
		return 0
	}
	var usd float64
	err := s.db.QueryRow(`SELECT price FROM coinbase_spot WHERE coin=? AND ts_ms > ?`,
		coin, time.Now().UnixMilli()-5000).Scan(&usd)
	if err == nil && usd > 0 {
		return usd
	}
	_ = s.db.QueryRow(`SELECT usd FROM coin_spot WHERE coin=? ORDER BY ts DESC LIMIT 1`, coin).Scan(&usd)
	return usd
}

// spotBefore returns latest spot price at least secondsAgo ago. 0 if missing.
func (s *PatternL) spotBefore(coin string, secondsAgo int) float64 {
	if s.db == nil {
		return 0
	}
	cutoff := time.Now().Unix() - int64(secondsAgo)
	var usd float64
	_ = s.db.QueryRow(`SELECT usd FROM coin_spot WHERE coin=? AND ts <= ? ORDER BY ts DESC LIMIT 1`, coin, cutoff).Scan(&usd)
	return usd
}

// durableLockYes returns true if yb has been at-or-above gate continuously
// for the last 30 seconds. Blocks "yb just spiked to gate" fires that often
// flip in the final cycle seconds.
func (s *PatternL) durableLockYes(ticker string, gate float64) bool {
	if s.db == nil {
		return true
	}
	var minYb float64
	var cnt int
	cutoff := time.Now().Unix() - 30
	_ = s.db.QueryRow(
		`SELECT COALESCE(MIN(yes_bid),0), COUNT(*) FROM kalshi_ticks WHERE ticker=? AND ts >= ?`,
		ticker, cutoff,
	).Scan(&minYb, &cnt)
	if cnt < 5 {
		return false
	}
	return minYb >= gate
}

// durableLockNo: yb has been at-or-below gate for last 30s.
func (s *PatternL) durableLockNo(ticker string, gate float64) bool {
	if s.db == nil {
		return true
	}
	var maxYb float64
	var cnt int
	cutoff := time.Now().Unix() - 30
	_ = s.db.QueryRow(
		`SELECT COALESCE(MAX(yes_bid),1), COUNT(*) FROM kalshi_ticks WHERE ticker=? AND ts >= ?`,
		ticker, cutoff,
	).Scan(&maxYb, &cnt)
	if cnt < 5 {
		return false
	}
	return maxYb <= gate
}

func (s *PatternL) Name() string  { return "pattern_l" }
func (s *PatternL) Enabled() bool { return s.enabled }

func (s *PatternL) Evaluate(now time.Time, snap shared.MarketSnapshot, state *market.State) []shared.OrderIntent {
	sl := snap.SecsLeft(now)
	if sl < s.slMinSecs || sl > s.slMaxSecs {
		return nil
	}
	var out []shared.OrderIntent

	// 2026-05-25 retuned after ox trade-history analysis:
	//  - yes_bid ≥ 0.95 (was 0.90) — match ox; book must be FULLY locked (99/1),
	//    not just 0.87-0.90 partial. The 2026-05-24 BTC loss happened at 0.87
	//    yes_bid so 0.95 gate prevents it cleanly.
	//  - strikeBufferBp 2bp (was 8bp) — book lock IS the signal; the 8bp
	//    spot-vs-strike check was redundant on top of a fully-locked book and
	//    was killing 70%+ of fires. Keep a tiny 2bp safety against bad data.
	//  - slMax 120 (was 30) — fire whenever the book is locked, not just last 30s.
	// no_maker / no_buyer mirror all of the above.
	const yesDriftMin = 0.95
	const noDriftMax  = 0.05
	const strikeBufferBp = 0.0002 // 2 basis points
	// BTC-specific tighter buffer after 2026-05-26 23:13 loss (2.9bp wasnt enough)
	coinBufferBp := strikeBufferBp
	// BTC 15bp buffer REMOVED 2026-05-31 — was blocking all BTC fires.
	// 1-loss-kill switch now active; per-coin loss protection is in liveCoinLossKill. // 15bp for BTC — 5bp wasn't enough; -$5 hit on 2026-05-27 19:29 from spot flip

	// Per-coin gate overrides — BNB has lost twice (May 24 + May 25), both on
	// yes_maker fills at yes_bid ≈ 0.96. BNB flips in the last 1-2 min more
	// often than other coins. Tighten to require near-perfect lock.
	yesGate := yesDriftMin
	noGate := noDriftMax
	if snap.Coin == "BNB" {
		yesGate = 0.98 // require deeper lock for BNB (1 prior loss)
		noGate  = 0.02
	}
	// 2026-05-26: SOL added to tightened gate after $1.60 loss.
	// Loss cause: smart-money dump at $0.80 ask we couldn't see in snapshot.
	if snap.Coin == "SOL" {
		yesGate = 0.97 // require deeper lock for SOL
		noGate  = 0.03
	}

	// Universal spread gate: skip if ya - yb > 2¢ at snapshot time.
	// A wide spread signals smart money may have dumped lower asks we can't
	// see in the snapshot — when we cross our limit, we'd fill against the
	// hidden cheap ask (the SOL 14:58 loss filled at $0.80 vs intended $0.99).
	if snap.YesAsk > 0 && snap.YesBid > 0 && (snap.YesAsk - snap.YesBid) > 0.02 {
		return nil
	}

	spot := s.liveSpot(snap.Coin)
	strike := snap.CoinPrice // collector stored floor_strike here
	yesBuffer := 0.0
	noBuffer := 0.0
	if strike > 0 && spot > 0 {
		yesBuffer = (spot - strike) / strike // positive if spot above strike (YES territory)
		noBuffer = (strike - spot) / strike  // positive if spot below strike (NO territory)
	}

	// Trend gate: skip yes_maker if spot has dropped toward strike in last 60s
	// (BNB loss 17:57 had spot 660.94→660.83 in 3min before fire; trend-aware
	// gate would have blocked it).
	spot60 := s.spotBefore(snap.Coin, 60)
	yesTrendOk := true
	noTrendOk := true
	if spot60 > 0 {
		ret60bp := (spot - spot60) / spot60 * 10000
		if ret60bp < -1.0 { // dropped ≥1bp toward strike from above
			yesTrendOk = false
		}
		if ret60bp > 1.0 { // rose ≥1bp toward strike from below
			noTrendOk = false
		}
	}
	if snap.YesBid >= yesGate && yesBuffer >= coinBufferBp && yesTrendOk && s.durableLockYes(snap.Ticker, yesGate) {
		yesContracts := s.contractsRest
		yesLive := false
		if n, ok := s.liveYesMaker[snap.Coin]; ok && n > 0 {
			yesLive = true
			yesContracts = n
		}
		if yesLive && (s.liveBudgetExceeded() || s.liveCoinBudgetExceeded(snap.Coin) || s.liveCoinKillByLossCount(snap.Coin)) {
			yesLive = false
		}
		// Book-stability gate (2026-05-30) — added after XRP -$6.20 whip loss.
		// If yes_bid has moved > 2¢ in last 30s, the lock isn't stable yet.
		// Brittle locks (rapid rise) are vulnerable to reverse-cascade sweeps
		// that fill yes_maker rest at deep avg prices.
		if yesLive {
			var ybPast float64
			_ = s.db.QueryRow(`SELECT yes_bid FROM kalshi_ticks WHERE ticker=? AND ts <= strftime('%s','now','-30 seconds') ORDER BY ts DESC LIMIT 1`, snap.Ticker).Scan(&ybPast)
			if ybPast > 0 {
				diff := snap.YesBid - ybPast
				if diff < 0 { diff = -diff }
				if diff > 0.02 {
					yesLive = false
					// warn removed 2026-05-31 — fires every tick, log spam
				}
			}
		}
		// Phantom regime protective flag (2026-05-29).
		//
		// HISTORY: pattern_l was implicitly protected for weeks by its kill switch
		// using `pnl_usd < 0` (which counted phantoms as losses). Today's fix to
		// `result='LOSS'` removed that accidental protection and would have eaten
		// a -1.50 HYPE whip 90 min later. This flag restores the protection
		// with explicit semantics. See internal/shared/phantom.go for full theory.
		//
		// EMPIRICAL: phantoms correlate with elevated whip-loss risk for ~4h on
		// the same coin (post-phantom 4h NO rate 64.1% vs 59.8% baseline).
		// 4h window matches empirical edge persistence.
		if yesLive && shared.CoinInPhantomRegime(s.db, snap.Coin, 14400) {
			yesLive = false
			shared.Warn("pattern_l", "phantom regime; suppressing live yes_maker", map[string]any{"coin": snap.Coin})
		}
		// Adaptive sub-cent: if yes_ask is in the sub-cent zone (0.99 < ya ≤ 0.993)
		// our integer 99¢ buy won't match. Bid AT the ya price in sub-cent so we
		// cross. Cap at 0.993 (= 99.3¢) — beyond that, margin <0.7¢ requires
		// >99.3% WR which is risky. Skip those fires.
		yesLimitDollars := 0.0 // 0 means use LimitCents path (= 99¢)
		if snap.YesAsk > 0.99 {
			if snap.YesAsk > 0.993 {
				// margin too thin — skip this fire
				goto skipYesFire
			}
			yesLimitDollars = snap.YesAsk // match the sub-cent ask
		}
		out = append(out, shared.OrderIntent{
			Strategy:     s.Name() + ".yes_maker",
			Coin:         snap.Coin,
			Ticker:       snap.Ticker,
			Side:         "yes",
			LimitCents:   99,
			LimitDollars: yesLimitDollars,
			Contracts:    yesContracts,
			Mode:         "maker_rest",
			Reason:       fmt.Sprintf("yes_drift_confirmed sl=%ds yb=%.3f ya=%.4f spot=%.2f strike=%.2f buf_bp=%.1f live=%v contracts=%d limit=%.3f", sl, snap.YesBid, snap.YesAsk, spot, strike, yesBuffer*10000, yesLive, yesContracts, yesLimitDollars),
			Live:         yesLive,
			CreatedAt:    now,
		})
		skipYesFire:
	}
	if snap.YesAsk > 0 && snap.YesAsk <= noGate && noBuffer >= coinBufferBp && noTrendOk && s.durableLockNo(snap.Ticker, noGate) {
		// (1) no_maker DISABLED 2026-05-31: vacuum owns the sub-cent role.
		// pattern_l = single 99¢ extreme-end alpha (yes_maker + no_buyer only).

		// (2) no_buyer — BUY NO at 99¢ (mirror of yes_maker). When NO is the
		// certainty side, ox loads up at 99¢ — that's the bulk of NO fills in
		// the trade history. Same gates, taker instead of maker.
		nbContracts := s.contractsRest
		nbLive := false
		if n, ok := s.liveNoBuyer[snap.Coin]; ok && n > 0 {
			nbLive = true
			nbContracts = n
		}
		if nbLive && (s.liveBudgetExceeded() || s.liveCoinBudgetExceeded(snap.Coin) || s.liveCoinKillByLossCount(snap.Coin)) {
			nbLive = false
		}
		// Adaptive sub-cent for no_buyer (mirror of yes_maker):
		// no_ask = 1 - snap.YesBid. If no_ask > 0.99 our integer 99¢ won't match.
		noLimitDollars := 0.0
		noAsk := 1.0 - snap.YesBid
		if noAsk > 0.99 {
			if noAsk > 0.993 {
				goto skipNoBuyer
			}
			noLimitDollars = noAsk
		}
		out = append(out, shared.OrderIntent{
			Strategy:     s.Name() + ".no_buyer",
			Coin:         snap.Coin,
			Ticker:       snap.Ticker,
			Side:         "no",
			LimitCents:   99,
			LimitDollars: noLimitDollars,
			Contracts:    nbContracts,
			Mode:         "taker",
			Reason:       fmt.Sprintf("no_certainty sl=%ds ya=%.3f yb=%.3f no_ask=%.4f spot=%.2f strike=%.2f buf_bp=%.1f live=%v contracts=%d limit=%.3f", sl, snap.YesAsk, snap.YesBid, noAsk, spot, strike, noBuffer*10000, nbLive, nbContracts, noLimitDollars),
			Live:         nbLive,
			CreatedAt:    now,
		})
		skipNoBuyer:
	}
	return out
}
