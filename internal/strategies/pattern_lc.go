package strategies

import (
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/crustaison/masobot/internal/market"
	"github.com/crustaison/masobot/internal/shared"
)

// PatternLC is an L-copy with per-coin slMaxSecs caps. Runs alongside pattern_l
// without touching it. Independent budgets, kill switches, and DB writes.
//
// Shipped 2026-05-28 evening. Tests the may27 sl=60 recommendation surgically:
// BTC sl-cap 60 (skip the -$8.62/30d bleed in sl=60-120 zone),
// SOL sl-cap 90 (skip -$1.26/30d in sl=90-120),
// other coins unchanged at sl=100 (they profit there per slope data).
//
// $1 total budget, 1 contract per leg per fire. Cannot harm pattern_l.
type PatternLC struct {
	enabled       bool
	contractsRest int
	slMinSecs     int
	slMaxSecs     int            // fallback default
	slMaxByCoin   map[string]int // NEW — per-coin override; absent = use slMaxSecs
	db            *sql.DB
	liveYesMaker  map[string]int
	liveNoBuyer   map[string]int
	// no_maker leg dropped from LC — proved 0% WR over 6 fires in L's 30d data.
	budgetUSD       float64
	budgetResetTs   int64
	liveCoinBudget  map[string]float64

	// Sudden-death per-coin kill: after boostResetTs, if a coin
	// accrues >= liveCoinLossKill[coin] losses, it stops firing.
	boostResetTs     int64
	liveCoinLossKill map[string]int

	// 2026-06-02: per-(ticker, leg) dedupe — fire once per cycle.
	// Previous behavior relied on coin_budget cap as soft brake; broke when
	// DB writes failed (disk full → cap query saw $0 spent → unbounded fires).
	firedMu    sync.Mutex
	firedByKey map[string]int64 // key = ticker+"|"+leg, val = cycle close unix
}

func NewPatternLC(db *sql.DB) *PatternLC {
	return &PatternLC{
		enabled:       true,
		contractsRest: 1,
		slMinSecs:     5,
		slMaxSecs:     105, // 2026-06-04: was 100, bumped to catch slightly earlier lock opportunities
		slMaxByCoin: map[string]int{
			"BTC": 60,  // tight — bleeds at 60-120 (-$12.13/30d on L)
			"SOL": 90,  // skip 90-120 loss zone
			"ETH": 105,
			"XRP": 105,
			"DOGE": 105,
			"BNB": 100,
			"HYPE": 100,
		},
		db: db,
		// masobot: 1 contract on all enabled coins
		liveYesMaker: map[string]int{"DOGE": 1, "XRP": 1, "ETH": 1, "SOL": 1},
		liveNoBuyer:  map[string]int{"DOGE": 1, "XRP": 1, "ETH": 1, "SOL": 1},
		budgetUSD:     2.00, // masobot: $2 daily LC budget
		budgetResetTs: 1780343926,
		liveCoinBudget: map[string]float64{
			"DOGE": 1.00, "XRP": 1.00,
			"ETH":  1.00, "SOL": 1.00,
		},
		boostResetTs:     1780343667,
		liveCoinLossKill: map[string]int{"DOGE": 1, "XRP": 1, "ETH": 1, "SOL": 1},
		firedByKey:       make(map[string]int64),
	}
}

// liveCoinKillByLossCount — 1 loss = coin killed until boostResetTs is moved forward.
func (s *PatternLC) liveCoinKillByLossCount(coin string) bool {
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
		  AND strategy LIKE 'pattern_lc.%'
		  AND live_order_id != ''
		  AND ts_placed >= ?
		  AND result = 'LOSS' `, coin, s.boostResetTs).Scan(&n)
	if err != nil {
		return false
	}
	return n >= maxLosses
}

// liveBudgetExceeded — same shape as L's, but filters on pattern_lc.%
func (s *PatternLC) liveBudgetExceeded() bool {
	if s.db == nil || s.budgetUSD <= 0 {
		return false
	}
	var pnl float64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(pnl_usd), 0)
		FROM orders
		WHERE strategy LIKE 'pattern_lc.%'
		  AND live_order_id != ''
		  AND ts_placed >= ?
		  AND pnl_usd IS NOT NULL`, s.budgetResetTs).Scan(&pnl)
	if err != nil {
		return false
	}
	return pnl <= -s.budgetUSD
}

// liveCoinBudgetExceeded — per-coin sub-budget on pattern_lc.%
func (s *PatternLC) liveCoinBudgetExceeded(coin string) bool {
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
		WHERE strategy LIKE 'pattern_lc.%'
		  AND coin=?
		  AND live_order_id != ''
		  AND ts_placed >= ?
		  AND pnl_usd IS NOT NULL`, coin, s.budgetResetTs).Scan(&pnl)
	return pnl <= -budget
}

// liveSpot prefers Coinbase WS (5s fresh), coin_spot fallback. 2026-06-02.
func (s *PatternLC) liveSpot(coin string) float64 {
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

func (s *PatternLC) spotBefore(coin string, secondsAgo int) float64 {
	if s.db == nil {
		return 0
	}
	cutoff := time.Now().Unix() - int64(secondsAgo)
	var usd float64
	_ = s.db.QueryRow(`SELECT usd FROM coin_spot WHERE coin=? AND ts <= ? ORDER BY ts DESC LIMIT 1`, coin, cutoff).Scan(&usd)
	return usd
}

// checkAndMarkFired returns true if the (ticker, leg) pair has already fired
// for the current cycle. Otherwise marks it fired and returns false. Also GCs
// expired keys (cycles whose closeUTC has passed) on each call.
func (s *PatternLC) checkAndMarkFired(ticker, leg string, closeUnix int64) bool {
	key := ticker + "|" + leg
	s.firedMu.Lock()
	defer s.firedMu.Unlock()
	nowUnix := time.Now().Unix()
	for k, cu := range s.firedByKey {
		if cu < nowUnix {
			delete(s.firedByKey, k)
		}
	}
	if _, exists := s.firedByKey[key]; exists {
		return true
	}
	s.firedByKey[key] = closeUnix
	return false
}

// durableLockYes/No: yb at extreme for ≥30s before firing. 2026-06-02.
func (s *PatternLC) durableLockYes(ticker string, gate float64) bool {
	if s.db == nil { return true }
	var minYb float64; var cnt int
	cutoff := time.Now().Unix() - 30
	_ = s.db.QueryRow(`SELECT COALESCE(MIN(yes_bid),0), COUNT(*) FROM kalshi_ticks WHERE ticker=? AND ts >= ?`, ticker, cutoff).Scan(&minYb, &cnt)
	if cnt < 5 { return false }
	return minYb >= gate
}
func (s *PatternLC) durableLockNo(ticker string, gate float64) bool {
	if s.db == nil { return true }
	var maxYb float64; var cnt int
	cutoff := time.Now().Unix() - 30
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(yes_bid),1), COUNT(*) FROM kalshi_ticks WHERE ticker=? AND ts >= ?`, ticker, cutoff).Scan(&maxYb, &cnt)
	if cnt < 5 { return false }
	return maxYb <= gate
}

func (s *PatternLC) Name() string  { return "pattern_lc" }
func (s *PatternLC) Enabled() bool { return s.enabled }

func (s *PatternLC) Evaluate(now time.Time, snap shared.MarketSnapshot, state *market.State) []shared.OrderIntent {
	sl := snap.SecsLeft(now)
	// Per-coin sl cap: use override if present, else fallback
	cap := s.slMaxSecs
	if c, ok := s.slMaxByCoin[snap.Coin]; ok {
		cap = c
	}
	if sl < s.slMinSecs || sl > cap {
		return nil
	}
	var out []shared.OrderIntent

	const yesDriftMin = 0.95
	const noDriftMax = 0.05
	const strikeBufferBp = 0.0002
	coinBufferBp := strikeBufferBp
	if snap.Coin == "BTC" {
		coinBufferBp = 0.0015
	}

	yesGate := yesDriftMin
	noGate := noDriftMax
	if snap.Coin == "BNB" {
		yesGate = 0.98
		noGate = 0.02
	}
	if snap.Coin == "SOL" {
		yesGate = 0.97
		noGate = 0.03
	}

	if snap.YesAsk > 0 && snap.YesBid > 0 && (snap.YesAsk-snap.YesBid) > 0.02 {
		return nil
	}

	spot := s.liveSpot(snap.Coin)
	strike := snap.CoinPrice
	yesBuffer := 0.0
	noBuffer := 0.0
	if strike > 0 && spot > 0 {
		yesBuffer = (spot - strike) / strike
		noBuffer = (strike - spot) / strike
	}

	spot60 := s.spotBefore(snap.Coin, 60)
	yesTrendOk := true
	noTrendOk := true
	if spot60 > 0 {
		ret60bp := (spot - spot60) / spot60 * 10000
		if ret60bp < -1.0 {
			yesTrendOk = false
		}
		if ret60bp > 1.0 {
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
		// Phantom regime protective flag (2026-05-29).
		//
		// LC IS STRUCTURALLY IMMUNE to producing phantoms (1-contract size can't
		// partial-fill), so this flag READS pattern_l's phantom events as the
		// regime signal. Hidden coupling: if pattern_l is disabled, lc loses
		// this protection — there'd be no phantoms in the data pool. In practice
		// L runs 24/7. See internal/shared/phantom.go for the full mechanics.
		if yesLive && shared.CoinInPhantomRegime(s.db, snap.Coin, 14400) {
			yesLive = false
			shared.Warn("pattern_lc", "phantom regime; suppressing live yes_maker", map[string]any{"coin": snap.Coin})
		}
		yesLimitDollars := 0.0
		if snap.YesAsk > 0.99 {
			if snap.YesAsk > 0.993 {
				goto skipYesFire
			}
			yesLimitDollars = snap.YesAsk
		}
		// Per-cycle dedupe: only fire once per ticker per leg.
		if s.checkAndMarkFired(snap.Ticker, "yes_maker", snap.CloseUTC.Unix()) {
			goto skipYesFire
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
			Reason:       fmt.Sprintf("LC yes sl=%ds cap=%ds yb=%.3f ya=%.4f spot=%.2f strike=%.2f buf_bp=%.1f live=%v contracts=%d limit=%.3f", sl, cap, snap.YesBid, snap.YesAsk, spot, strike, yesBuffer*10000, yesLive, yesContracts, yesLimitDollars),
			Live:         yesLive,
			CreatedAt:    now,
		})
	skipYesFire:
	}

	if snap.YesAsk > 0 && snap.YesAsk <= noGate && noBuffer >= coinBufferBp && noTrendOk && s.durableLockNo(snap.Ticker, noGate) {
		nbContracts := s.contractsRest
		nbLive := false
		if n, ok := s.liveNoBuyer[snap.Coin]; ok && n > 0 {
			nbLive = true
			nbContracts = n
		}
		if nbLive && (s.liveBudgetExceeded() || s.liveCoinBudgetExceeded(snap.Coin) || s.liveCoinKillByLossCount(snap.Coin)) {
			nbLive = false
		}
		noLimitDollars := 0.0
		noAsk := 1.0 - snap.YesBid
		if noAsk > 0.99 {
			if noAsk > 0.993 {
				goto skipNoBuyer
			}
			noLimitDollars = noAsk
		}
		// Per-cycle dedupe: only fire once per ticker per leg.
		if s.checkAndMarkFired(snap.Ticker, "no_buyer", snap.CloseUTC.Unix()) {
			goto skipNoBuyer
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
			Reason:       fmt.Sprintf("LC no sl=%ds cap=%ds ya=%.3f yb=%.3f no_ask=%.4f spot=%.2f strike=%.2f buf_bp=%.1f live=%v contracts=%d limit=%.3f", sl, cap, snap.YesAsk, snap.YesBid, noAsk, spot, strike, noBuffer*10000, nbLive, nbContracts, noLimitDollars),
			Live:         nbLive,
			CreatedAt:    now,
		})
	skipNoBuyer:
	}
	return out
}
