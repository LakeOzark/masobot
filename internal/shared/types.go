package shared

import "time"

// MarketSnapshot is the canonical orderbook + coin price view per ticker.
type MarketSnapshot struct {
	Coin       string
	Ticker     string
	CloseUTC   time.Time
	YesBid     float64 // dollars
	YesAsk     float64
	LastPrice  float64
	CoinPrice  float64
	FloorStrike float64
	TickTS     time.Time // when we polled
}

// SecsLeft from snapshot
func (m MarketSnapshot) SecsLeft(now time.Time) int {
	return int(m.CloseUTC.Sub(now).Seconds())
}

// OrderIntent is what a strategy emits. Execution Service consumes it.
type OrderIntent struct {
	Strategy     string  // e.g. "cheap_side_symmetric.maker_rest"
	Coin         string
	Ticker       string
	Side         string  // "yes" or "no"
	LimitCents   int     // limit price in cents (1-99). Used for normal cent ticks.
	LimitDollars float64 // OPTIONAL. Sub-cent precision (e.g., 0.001 = 0.1¢). When > 0,
	                     // overrides LimitCents for the actual order placement.
	Contracts    int
	Mode         string  // "maker_rest" or "taker_pounce"
	Reason       string  // human-readable why
	Live         bool    // false = paper, true = real money
	CreatedAt    time.Time
}
