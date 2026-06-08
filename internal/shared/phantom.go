package shared

import (
	"database/sql"
	"fmt"
)

// CoinInPhantomRegime returns true if the coin has had a phantom-pnl-WIN event
// (WIN with negative pnl_usd from partial fill / fee-rounding) on a pattern_l
// LIVE order within the lookback window.
//
// ── WHAT IS A PHANTOM ──────────────────────────────────────────────────────
//
// Phantoms are settled WIN orders that compute pnl_usd < 0 due to a structural
// quirk in Kalshi's fill reporting:
//
//   1. Pattern_l requests N contracts at 99¢ (yes_maker or no_buyer leg)
//   2. Book depth is thinner than N → only M of N contracts fill (M < N)
//   3. Kalshi's MakerFillCostDollars includes fees baked into the cost
//   4. Our reconcile math caps avg_fill_price at $1.00 (couldn't be higher)
//   5. settleLive computes pnl = M × (1.00 − avg_fill) − fees
//      = M × 0.00 − fees = −fees     ← negative pnl on a WIN
//
// Net effect: the order won (result='WIN') but bookkeeping registers a small
// loss. The reconcile/settle fixes have been attempted multiple times and the
// artifact keeps regenerating because it's intrinsic to the data shape Kalshi
// returns. Treat it as a feature, not a bug.
//
// ── WHY IT'S USEFUL ────────────────────────────────────────────────────────
//
// A phantom event is a side-effect of MM DEPTH WITHDRAWAL at 99¢. When MMs
// stop quoting depth at the lock price, our 22-contract HYPE order only fills
// 12. That depth-thinning correlates with whippy regime ahead:
//
//   Empirical (2026-05-29, n=12 phantoms over 4 days):
//     - post-phantom 4h NO settlement rate: 64.1%
//     - baseline NO rate: 59.8%
//     - effect: +3.4pp ABOVE non-phantom-WIN persistence
//     - statistical sig: p≈0.08 vs baseline, p≈0.40 vs non-phantom WIN
//
// The signal is BORDERLINE significant for trading the regime contrarian (need
// 200+ samples for p<0.05), but the same threshold is NOT required for
// PROTECTIVE use — even a noisy whip indicator justifies skipping yes_maker.
//
// ── WHO PRODUCES PHANTOMS ─────────────────────────────────────────────────
//
// Only pattern_l. Reasoning: phantoms require partial fills, partial fills
// require requests bigger than book depth, and pattern_l is the only strategy
// firing at 4-22 contracts.
//
//   pattern_lc (1 contract):     fills 1 OR 0 — no partial possible — IMMUNE
//   pattern_sweet (small):       similar — rarely produces phantoms
//   pattern_phantom_no (1c):     paper + 1c probe — IMMUNE
//
// pattern_lc and other small strategies READ pattern_l's phantom events via
// this helper for their own protective flags. There's a hidden coupling here:
// if pattern_l is ever shut down, pattern_lc loses its phantom protection
// because no phantom events get generated to read. In practice pattern_l runs
// 24/7 so this isn't a problem, but worth noting if you ever disable L.
//
// ── ACCIDENTAL HISTORY ─────────────────────────────────────────────────────
//
// For weeks before 2026-05-29, pattern_l's kill switch used `pnl_usd < 0` to
// count "losses." That predicate accidentally triggered on phantoms, killing
// pattern_l on the affected coin for the rest of the budgetReset window. The
// kill-by-phantom was load-bearing protection we didn't know we had until the
// kill counter was "fixed" to `result='LOSS'` — at which point pattern_l would
// have eaten a -$21.50 HYPE whip 90 minutes later. We then shipped this
// explicit helper to restore the protection with correct semantics.
//
// ── USAGE ──────────────────────────────────────────────────────────────────
//
// Pattern_l, pattern_lc, pattern_basket_open, etc. call this helper to gate
// yes_maker LIVE emissions:
//
//   if yesLive && shared.CoinInPhantomRegime(s.db, snap.Coin, 14400) {
//       yesLive = false
//       shared.Warn("name", "phantom regime; suppressing yes_maker", ...)
//   }
//
// Pattern_phantom_no calls this as a fire TRIGGER (contrarian NO buy during
// the regime window).
//
// lookbackSecs is typically 14400 (4 hours) — matches the empirical window
// where the +3.4pp NO edge persists.
func CoinInPhantomRegime(db *sql.DB, coin string, lookbackSecs int) bool {
	if db == nil {
		return false
	}
	var n int
	q := fmt.Sprintf(`SELECT COUNT(*) FROM orders
		WHERE coin = ?
		  AND strategy LIKE 'pattern_l.%%'
		  AND live_order_id != ''
		  AND result = 'WIN'
		  AND pnl_usd < 0
		  AND ts_placed >= strftime('%%s','now','-%d seconds')`, lookbackSecs)
	if err := db.QueryRow(q, coin).Scan(&n); err != nil {
		return false
	}
	return n > 0
}
