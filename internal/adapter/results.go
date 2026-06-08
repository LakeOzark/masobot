package adapter

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

type marketDetailResp struct {
	Market struct {
		Ticker                   string `json:"ticker"`
		Status                   string `json:"status"`
		Result                   string `json:"result"`
		SettlementValueDollars   string `json:"settlement_value_dollars"`
		SettlementTS             string `json:"settlement_ts"`
	} `json:"market"`
}

// runResultsFetcher periodically fetches market_results for closed windows.
// v2 LESSON: candle-fallback settle is wrong 15% of the time. MUST use Kalshi truth.
func (k *Kalshi) runResultsFetcher(ctx context.Context) {
	shared.Info("results", "starting", nil)
	tk := time.NewTicker(60 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			n, err := k.fetchMissingResults()
			if err != nil {
				shared.Warn("results", "err", map[string]any{"err": err.Error()})
			}
			if n > 0 {
				shared.Info("results", "fetched", map[string]any{"n": n})
			}
		}
	}
}

func (k *Kalshi) fetchMissingResults() (int, error) {
	// Find tickers we've placed orders on or seen in tape, that are past close,
	// and don't have a market_results row yet
	rows, err := k.db.Query(`SELECT DISTINCT o.ticker
		FROM orders o LEFT JOIN market_results mr ON mr.ticker = o.ticker
		WHERE mr.ticker IS NULL
		LIMIT 50`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var tickers []string
	for rows.Next() {
		var t string
		rows.Scan(&t)
		tickers = append(tickers, t)
	}
	if len(tickers) == 0 {
		return 0, nil
	}
	count := 0
	now := time.Now().Unix()
	for _, t := range tickers {
		st, body, err := k.Get("/markets/" + t)
		if err != nil || st != 200 {
			continue
		}
		var resp marketDetailResp
		if err := json.Unmarshal(body, &resp); err != nil {
			continue
		}
		if resp.Market.Status != "finalized" || resp.Market.Result == "" {
			continue
		}
		settle := 0.0
		if v := resp.Market.SettlementValueDollars; v != "" {
			settle, _ = parseFloatStr(v)
		}
		result := strings.ToUpper(resp.Market.Result)
		_, err = k.db.Exec(`INSERT OR IGNORE INTO market_results
			(ticker, result, settlement_value_dollars, fetched_at) VALUES (?, ?, ?, ?)`,
			t, result, settle, now)
		if err == nil {
			count++
		}
	}
	return count, nil
}

func parseFloatStr(s string) (float64, error) {
	return parseFloat2(s)
}
func parseFloat2(s string) (float64, error) {
	if s == "" { return 0, nil }
	var f float64
	_, err := jsonNumberToFloat(s, &f)
	return f, err
}
func jsonNumberToFloat(s string, out *float64) (int, error) {
	return 0, json.Unmarshal([]byte(s), out)
}

var _ = sql.ErrNoRows
