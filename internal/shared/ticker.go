package shared

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// Ticker is the canonical Kalshi 15M crypto market identifier.
// Owns all window time semantics. NEVER parse tickers anywhere else.
type Ticker struct {
	Raw       string    // e.g. "KXBTC15M-26MAY231630-30"
	Coin      string    // BTC, ETH, SOL, XRP, DOGE, BNB, HYPE
	CloseUTC  time.Time // window close time UTC (ticker time + 4h EDT offset)
	OpenUTC   time.Time // window open = close - 15min
	StrikeID  string    // "-30" suffix (Kalshi internal)
}

var (
	tickerRE = regexp.MustCompile(`^KX(BTC|ETH|SOL|XRP|DOGE|BNB|HYPE)15M-(\d{2})([A-Z]{3})(\d{2})(\d{2})(\d{2})-(\w+)$`)
	monMap   = map[string]time.Month{
		"JAN": time.January, "FEB": time.February, "MAR": time.March,
		"APR": time.April, "MAY": time.May, "JUN": time.June,
		"JUL": time.July, "AUG": time.August, "SEP": time.September,
		"OCT": time.October, "NOV": time.November, "DEC": time.December,
	}
)

// ParseTicker decodes a Kalshi 15M crypto ticker into a Ticker.
// Ticker time encodes the WINDOW CLOSE in ET. We convert to UTC (+4h EDT).
// This was a v2 lesson (Apr 2026 +15min bug); v3 owns it in one place.
func ParseTicker(raw string) (Ticker, error) {
	m := tickerRE.FindStringSubmatch(raw)
	if m == nil {
		return Ticker{}, fmt.Errorf("not a 15M crypto ticker: %s", raw)
	}
	coin := m[1]
	yy, _ := strconv.Atoi(m[2])
	mon, ok := monMap[m[3]]
	if !ok {
		return Ticker{}, fmt.Errorf("bad month: %s", m[3])
	}
	dd, _ := strconv.Atoi(m[4])
	hh, _ := strconv.Atoi(m[5])
	mi, _ := strconv.Atoi(m[6])
	strikeID := m[7]

	closeET := time.Date(2000+yy, mon, dd, hh, mi, 0, 0, time.UTC)
	closeUTC := closeET.Add(4 * time.Hour) // EDT->UTC
	openUTC := closeUTC.Add(-15 * time.Minute)

	return Ticker{
		Raw: raw, Coin: coin,
		CloseUTC: closeUTC, OpenUTC: openUTC,
		StrikeID: strikeID,
	}, nil
}

// SecsLeft returns seconds until window close from now.
// Negative means past close. Caller decides whether to act.
func (t Ticker) SecsLeft(now time.Time) int {
	return int(t.CloseUTC.Sub(now).Seconds())
}

// SecsInto returns seconds since window open.
func (t Ticker) SecsInto(now time.Time) int {
	return int(now.Sub(t.OpenUTC).Seconds())
}

// IsActive returns true if now is within [open, close].
func (t Ticker) IsActive(now time.Time) bool {
	return !now.Before(t.OpenUTC) && now.Before(t.CloseUTC)
}
