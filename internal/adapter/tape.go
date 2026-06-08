package adapter

import (
	"strconv"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

type tradeItem struct {
	TradeID         string  `json:"trade_id"`
	Ticker          string  `json:"ticker"`
	TakerSide       string  `json:"taker_side"`
	TakerAction     string  `json:"taker_action"`
	// v2 API uses string fields (decimal dollars / fractional count).
	CountFP         string  `json:"count_fp"`
	YesPriceDollars string  `json:"yes_price_dollars"`
	NoPriceDollars  string  `json:"no_price_dollars"`
	TakerNick       string  `json:"taker_nickname"`
	CreatedTime     string  `json:"created_time"`
}

type tradesResp struct {
	Trades []tradeItem `json:"trades"`
	Cursor string      `json:"cursor"`
}

func (k *Kalshi) runTapeCollector(ctx context.Context) {
	shared.Info("tape", "starting", nil)
	tk := time.NewTicker(15 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			n, err := k.pullTape()
			if err != nil {
				shared.Warn("tape", "pull err", map[string]any{"err": err.Error()})
				continue
			}
			if n > 0 {
				shared.Info("tape", "wrote", map[string]any{"n": n})
			}
		}
	}
}

func (k *Kalshi) pullTape() (int, error) {
	st, body, err := k.Get("/markets/trades?limit=500")
	if err != nil {
		return 0, err
	}
	if st != 200 {
		return 0, fmt.Errorf("tape status %d", st)
	}
	var resp tradesResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return 0, err
	}
	if len(resp.Trades) == 0 {
		return 0, nil
	}
	now := time.Now().Unix()
	tx, err := k.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO kalshi_tape
		(trade_id, ticker, coin, taker_side, taker_action, count, price_cents,
		 taker_nick, create_date, ts) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	defer stmt.Close()
	count := 0
	for _, t := range resp.Trades {
		coin := coinFromTicker(t.Ticker)
		if coin == "" {
			continue
		}
		// 2026-06-03: v2 sends prices as dollar strings ("0.1400"); convert to int cents.
		parseCents := func(s string) int {
			if s == "" {
				return 0
			}
			f, perr := strconv.ParseFloat(s, 64)
			if perr != nil {
				return 0
			}
			return int(f*100 + 0.5)
		}
		pc := parseCents(t.YesPriceDollars)
		if t.TakerSide == "no" {
			pc = parseCents(t.NoPriceDollars)
		}
		countVal, _ := strconv.ParseFloat(t.CountFP, 64)
		res, err := stmt.Exec(t.TradeID, t.Ticker, coin, t.TakerSide, t.TakerAction,
			countVal, pc, t.TakerNick, t.CreatedTime, now)
		if err != nil {
			continue
		}
		ra, _ := res.RowsAffected()
		if ra > 0 {
			count++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}
