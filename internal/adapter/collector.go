package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

const CollectorPollSecs = 3 // 2026-06-03: slowed from 1s to 3s — Coinbase WS-driven yb/ya updates keep globalMarketState fresh between polls; collector now refreshes ticker discovery + strike only

var coinSeries = map[string]string{
	"BTC":  "KXBTC15M",
	"ETH":  "KXETH15M",
	"SOL":  "KXSOL15M",
	"XRP":  "KXXRP15M",
	"DOGE": "KXDOGE15M",
	"BNB":  "KXBNB15M",
	"HYPE": "KXHYPE15M",
}

type kalshiMarket struct {
	Ticker              string `json:"ticker"`
	EventTicker         string `json:"event_ticker"`
	YesBidDollars       string `json:"yes_bid_dollars"`
	YesAskDollars       string `json:"yes_ask_dollars"`
	LastPriceDollars    string `json:"last_price_dollars"`
	OpenTime            string `json:"open_time"`
	CloseTime           string `json:"close_time"`
	Status              string `json:"status"`
	FloorStrike         float64 `json:"floor_strike"`
}

type marketsResp struct {
	Markets []kalshiMarket `json:"markets"`
	Cursor  string         `json:"cursor"`
}

func (k *Kalshi) runCollector(ctx context.Context) {
	shared.Info("collector", "starting", map[string]any{"poll_secs": CollectorPollSecs})
	tk := time.NewTicker(time.Duration(CollectorPollSecs) * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			shared.Info("collector", "shutting down", nil)
			return
		case <-tk.C:
			n, errs := k.pollAllSeries()
			if errs > 0 || n == 0 {
				shared.Warn("collector", "poll cycle", map[string]any{"ticks": n, "errs": errs})
			} else {
				shared.Info("collector", "poll cycle", map[string]any{"ticks": n})
			}
		}
	}
}

func (k *Kalshi) pollAllSeries() (int, int) {
	// 2026-05-25: serialize with 400ms stagger to avoid Kalshi rate-limit bursts.
	// 7 coins × 400ms = 2.8s spread, well within the 5s tick interval.
	totalTicks := 0
	totalErrs := 0
	first := true
	for coin, series := range coinSeries {
		if !first {
			time.Sleep(50 * time.Millisecond)
		}
		first = false
		func(coin, series string) {
			n, err := k.pollSeries(coin, series)
			totalTicks += n
			if err != nil {
				totalErrs++
				shared.Warn("collector", "series err", map[string]any{"coin": coin, "err": err.Error()})
			}
		}(coin, series)
	}
	return totalTicks, totalErrs
}

func (k *Kalshi) pollSeries(coin, series string) (int, error) {
	path := fmt.Sprintf("/markets?series_ticker=%s&status=open&limit=50", series)
	st, body, err := k.Get(path)
	if err != nil {
		return 0, err
	}
	if st != 200 {
		return 0, fmt.Errorf("status %d", st)
	}
	var resp marketsResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return 0, err
	}
	if len(resp.Markets) == 0 {
		return 0, nil
	}
	now := time.Now().Unix()
	tx, err := k.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`INSERT INTO kalshi_ticks
		(coin, ticker, close_utc, yes_bid, yes_ask, last_price, coin_price, ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	defer stmt.Close()
	count := 0
	for _, m := range resp.Markets {
		if !strings.HasPrefix(m.Ticker, series+"-") {
			continue
		}
		closeT, err := time.Parse(time.RFC3339, m.CloseTime)
		if err != nil {
			continue
		}
		yb := parseFloat(m.YesBidDollars)
		ya := parseFloat(m.YesAskDollars)
		lp := parseFloat(m.LastPriceDollars)
		_, err = stmt.Exec(coin, m.Ticker, closeT.Unix(), yb, ya, lp, m.FloorStrike, now)
		if globalMarketState != nil {
			globalMarketState.Update(shared.MarketSnapshot{
				Coin: coin, Ticker: m.Ticker, CloseUTC: closeT,
				YesBid: yb, YesAsk: ya, LastPrice: lp, CoinPrice: m.FloorStrike,
				TickTS: time.Unix(now, 0),
			})
		}
		if err != nil {
			continue
		}
		count++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

func parseFloat(s string) float64 {
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

func coinFromTicker(t string) string {
	for c := range coinSeries {
		if len(t) > len("KX"+c+"15M-") && t[:len("KX"+c+"15M-")] == "KX"+c+"15M-" {
			return c
		}
	}
	return ""
}
