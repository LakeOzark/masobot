package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// Bootstrap watchlist (port from v2 pages_profiles.go).
// At first run, v3 inserts these into whales_watchlist. Auto-enrollment will
// add more later as we observe other 95%+ WR nicks.
var bootstrapWhales = []struct {
	Nick   string
	Source string
	Notes  string
}{
	{"reverendrenegade", "curated", "extreme-price specialist 99% WR"},
	{"missing.ox", "curated", "sub-cent specialist 98.5% WR"},
	{"smedtoshi", "curated", "non-BTC multi-coin volume king 83% WR"},
	{"szg.szg", "curated", "BTC volume king 91% WR"},
	{"wthrr", "curated", "sub-second sweeper 100% WR"},
	{"rkg1", "curated", "extreme specialist 97% WR"},
	{"Corn.Tractor", "curated", "extreme specialist 100% WR"},
	{"IamJGW", "curated", "extreme specialist 99.8% WR"},
	{"maik", "curated", "extreme specialist 97.9% WR"},
	{"por.la.homoj", "curated", "extreme specialist 99% WR"},
	{"bobdole69", "curated", "extreme specialist 99.5% WR"},
	{"hawkamaniac", "curated", "extreme specialist 99.8% WR"},
	{"16rainman", "curated", "extreme specialist 97.7% WR"},
	{"Dussaro", "curated", "100% WR symmetric harvest"},
	{"bear.limb1", "curated", "100% WR symmetric harvest"},
	{"fasgar", "curated", "100% WR HYPE specialist"},
	{"golden.ch1ld", "curated", "100% WR SOL specialist"},
	{"mad.barz", "curated", "100% WR BTC mid-priced early-window"},
	{"orthodox.gazelle", "curated", "100% WR XRP last-30s"},
	{"root.brake", "curated", "100% WR BTC dual-extreme last-min"},
	{"urnigggakaleb", "curated", "100% WR ETH/XRP last-30s"},
	{"wrldwde", "curated", "100% WR BTC symmetric"},
	{"lakeozark", "self", "OUR BOT — surfaces own fires in whale stream"},
}

// SeedWatchlist runs once at startup.
func (k *Kalshi) SeedWatchlist() {
	now := time.Now().Unix()
	for _, w := range bootstrapWhales {
		k.db.Exec(`INSERT OR IGNORE INTO whales_watchlist
			(nick, source, added_at, notes) VALUES (?, ?, ?, ?)`,
			w.Nick, w.Source, now, w.Notes)
	}
	shared.Info("watchlist", "seeded", map[string]any{"n": len(bootstrapWhales)})
}

type socialTrade struct {
	TradeID     string  `json:"trade_id"`
	Ticker      string  `json:"ticker"`
	TakerSide   string  `json:"taker_side"`
	TakerAction string  `json:"taker_action"`
	Count       float64 `json:"count"`
	Price       int     `json:"price"` // actual Kalshi field — was incorrectly yes_price/no_price
	CreatedDate string  `json:"create_date"` // actual field is create_date, not created_date
}


// Elite whales — polled every few seconds. These are the names PatternOx
// mirrors, so latency directly maps to fill quality.
var eliteNicks = map[string]bool{
	"missing.ox": true,
	// lakeozark removed from elite 2026-06-03 (429 backoffs) — still polled via regular tape every 60s
}

type socialResp struct {
	Trades []socialTrade `json:"trades"`
}

func (k *Kalshi) runWatchlistTape(ctx context.Context) {
	shared.Info("watchlist_tape", "starting", map[string]any{"elite_secs": 3, "regular_secs": 60})
	go k.runEliteTape(ctx)
	go k.runRegularTape(ctx)
}

// runEliteTape — burst-poll ox during her active fire zone only.
//
// Pattern observed: 91% of her fires in last 60s, 9% in 60-180s.
// Fire zone: sl in [25, 70] — catches early outliers + the 30-60s peak.
// Outside zone: 30s keepalive. Once she fires on the current ticker,
// stop polling until the ticker rolls (no point watching after the mirror).
func (k *Kalshi) runEliteTape(ctx context.Context) {
	lastKeepalive := time.Now()
	var last429 time.Time
	var firedTicker string // ticker we've already seen an ox fire on
	for {
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		sl, activeTicker := minActiveSLTicker(now)

		// Reset firedTicker when ticker rolls
		if activeTicker != firedTicker {
			firedTicker = ""
		}

		// 2026-05-25: Phase 1 cracked ox's trigger — she fires on book STATE
		// (yb≥0.99 or ya≤0.05 + tight spread + spot past strike + late window),
		// not on her own trade events. Our WS orderbook stream reads the same
		// state in real time, so pattern_l.no_maker fires the same signal
		// independently. Elite polling is now audit/confirmation only — slow.
		interval := 5 * time.Second
		shouldPoll := now.Sub(lastKeepalive) >= 5*time.Second
		_ = sl
		_ = activeTicker
		_ = firedTicker

		if shouldPoll {
			// 30s cooldown after a 429 (rate limit)
			if now.Sub(last429) < 30*time.Second {
				goto sleepNext
			}
			for nick := range eliteNicks {
				n, err := k.pullOneWatchlistNick(nick)
				if err != nil {
					if strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "rate") {
						last429 = now
						shared.Warn("watchlist_elite", "429 — backing off 30s", map[string]any{"nick": nick, "sl": sl})
					} else {
						shared.Warn("watchlist_elite", "fetch err", map[string]any{"nick": nick, "err": err.Error(), "sl": sl})
					}
				} else if n > 0 {
					shared.Info("watchlist_elite", "new", map[string]any{"nick": nick, "n": n, "sl": sl})
				}
			}
			lastKeepalive = now
			// Check if ox just fired on the active ticker — if so, lock this ticker
			if activeTicker != "" && k.oxFiredOn(activeTicker, now.Add(-15*time.Second).Unix()) {
				firedTicker = activeTicker
				shared.Info("watchlist_elite", "ox fired; pausing polls", map[string]any{"ticker": activeTicker, "sl": sl})
			}
		}
sleepNext:
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// oxFiredOn returns true if we have any missing.ox cheap-side buy on the
// given ticker since `sinceTs`. Used to stop polling once we've got the signal.
func (k *Kalshi) oxFiredOn(ticker string, sinceTs int64) bool {
	var n int
	_ = k.db.QueryRow(`SELECT COUNT(*) FROM kalshi_tape
		WHERE ticker=? AND taker_nick='missing.ox'
		  AND taker_action='buy' AND price_cents <= 5
		  AND ts >= ?`, ticker, sinceTs).Scan(&n)
	return n > 0
}

// minActiveSL returns the smallest sl_left (seconds) across active markets.
// Returns -1 if no active markets known.
func minActiveSL(now time.Time) int {
	sl, _ := minActiveSLTicker(now)
	return sl
}

// minActiveSLTicker returns the smallest sl_left + its ticker.
func minActiveSLTicker(now time.Time) (int, string) {
	if globalMarketState == nil {
		return -1, ""
	}
	best := 1 << 30
	bestTicker := ""
	for _, snap := range globalMarketState.ActiveTickers() {
		sl := int(snap.CloseUTC.Sub(now).Seconds())
		if sl > 0 && sl < best {
			best = sl
			bestTicker = snap.Ticker
		}
	}
	if best == 1<<30 {
		return -1, ""
	}
	return best, bestTicker
}

// runRegularTape polls all OTHER watched whales on a 60s interval.
// Informational only — no real-time strategy depends on them.
func (k *Kalshi) runRegularTape(ctx context.Context) {
	tk := time.NewTicker(60 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			total, errs := k.pullWatchlistAll()
			if total > 0 || errs > 0 {
				shared.Info("watchlist_tape", "cycle", map[string]any{"new": total, "errs": errs})
			}
		}
	}
}

func (k *Kalshi) pullWatchlistAll() (int, int) {
	rows, err := k.db.Query("SELECT nick FROM whales_watchlist")
	if err != nil {
		return 0, 1
	}
	defer rows.Close()
	var nicks []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		if eliteNicks[n] {
			continue // elite nicks are polled on the fast tape
		}
		nicks = append(nicks, n)
	}
	total, errs := 0, 0
	for _, nick := range nicks {
		n, err := k.pullOneWatchlistNick(nick)
		if err != nil {
			errs++
			continue
		}
		total += n
	}
	return total, errs
}

func (k *Kalshi) pullOneWatchlistNick(nick string) (int, error) {
	// Note: v1/social/trades is the legacy endpoint that exposes nick attribution
	url := "https://api.elections.kalshi.com/v1/social/trades?page_size=50&nickname=" + nick
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := k.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("status %d", resp.StatusCode)
	}
	var sr socialResp
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	tx, _ := k.db.Begin()
	stmt, err := tx.Prepare(`INSERT INTO kalshi_tape
		(trade_id, ticker, coin, taker_side, taker_action, count, price_cents,
		 taker_nick, create_date, ts) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(trade_id) DO UPDATE SET taker_nick=excluded.taker_nick WHERE kalshi_tape.taker_nick='' OR kalshi_tape.taker_nick IS NULL`)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	count := 0
	for _, t := range sr.Trades {
		coin := coinFromTicker(t.Ticker)
		if coin == "" {
			continue
		}
		pc := t.Price
		res, err := stmt.Exec(t.TradeID, t.Ticker, coin, t.TakerSide, t.TakerAction,
			t.Count, pc, nick, t.CreatedDate, now)
		if err != nil {
			continue
		}
		ra, _ := res.RowsAffected()
		if ra > 0 {
			count++
			// Real-time whale trade log line. One per NEW trade ingested (dedupe
			// is handled by INSERT OR IGNORE on trade_id). Filter /logs by
			// component=whale to watch the live feed.
			shared.Info("whale", t.TakerAction+" "+t.TakerSide, map[string]any{
				"nick":    nick,
				"coin":    coin,
				"ticker":  t.Ticker,
				"side":    t.TakerSide,
				"action":  t.TakerAction,
				"count":   t.Count,
				"price":   pc,
				"trade_id": t.TradeID,
			})
		}
	}
	stmt.Close()
	tx.Commit()
	return count, nil
}
