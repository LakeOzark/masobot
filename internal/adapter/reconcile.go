package adapter

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

type liveOrderResp struct {
	Order struct {
		OrderID                 string `json:"order_id"`
		Status                  string `json:"status"`
		FillCountFP             string `json:"fill_count_fp"`
		MakerFillCostDollars    string `json:"maker_fill_cost_dollars"`
		TakerFillCostDollars    string `json:"taker_fill_cost_dollars"`
		MakerFeesDollars        string `json:"maker_fees_dollars"`
		TakerFeesDollars        string `json:"taker_fees_dollars"`
		LastUpdateTime          string `json:"last_update_time"`
	} `json:"order"`
}

// runReconciliation polls /portfolio/orders/<oid> for live orders not yet settled.
// v2 LESSON: this MUST run continuously; v2 had it implemented but never wired into main loop.
func (k *Kalshi) runReconciliation(ctx context.Context) {
	shared.Info("reconcile", "starting", nil)
	tk := time.NewTicker(15 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			updated, err := k.reconcileLiveOrders()
			if err != nil {
				shared.Warn("reconcile", "err", map[string]any{"err": err.Error()})
			}
			if updated > 0 {
				shared.Info("reconcile", "updated", map[string]any{"n": updated})
			}
		}
	}
}

func (k *Kalshi) reconcileLiveOrders() (int, error) {
	rows, err := k.db.Query(`SELECT id, live_order_id FROM orders
		WHERE live_order_id IS NOT NULL AND live_order_id != ''
		AND result IS NULL`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type pending struct {
		ID  int
		OID string
	}
	var pendings []pending
	for rows.Next() {
		var p pending
		rows.Scan(&p.ID, &p.OID)
		pendings = append(pendings, p)
	}
	updated := 0
	for _, p := range pendings {
		st, body, err := k.Get("/portfolio/orders/" + p.OID)
		if err != nil || st != 200 {
			continue
		}
		var lo liveOrderResp
		if err := json.Unmarshal(body, &lo); err != nil {
			continue
		}
		filledF, _ := strconv.ParseFloat(lo.Order.FillCountFP, 64)
		filled := int(filledF)
		makerCost, _ := strconv.ParseFloat(lo.Order.MakerFillCostDollars, 64)
		takerCost, _ := strconv.ParseFloat(lo.Order.TakerFillCostDollars, 64)
		makerFee, _ := strconv.ParseFloat(lo.Order.MakerFeesDollars, 64)
		takerFee, _ := strconv.ParseFloat(lo.Order.TakerFeesDollars, 64)
		totalCost := makerCost + takerCost
		totalFee := makerFee + takerFee
		avgFill := 0.0
		if filled > 0 {
			// 2026-05-28 phantom-loss bug fix: Kalshi's MakerFillCostDollars
			// includes fees baked in. Subtract fees before computing unit price,
			// otherwise sub-cent partial fills store avg_fill > $1.00 which
			// corrupts pnl_usd computation in settleLive.
			netCost := totalCost - totalFee
			if netCost < 0 {
				netCost = 0
			}
			avgFill = netCost / float64(filled)
			// Safety cap: contracts can never fill above $1
			if avgFill > 1.0 {
				avgFill = 1.0
			}
		}
		now := time.Now().Unix()
		if filled > 0 {
			_, err := k.db.Exec(`UPDATE orders
				SET status='filled', count_filled=?, avg_fill_price=?, fees_dollars=?, ts_filled=?
				WHERE id=?`,
				filled, avgFill, totalFee, now, p.ID)
			if err == nil {
				updated++
			}
		} else if lo.Order.Status == "canceled" {
			_, err := k.db.Exec(`UPDATE orders SET status='canceled', ts_canceled=? WHERE id=?`,
				now, p.ID)
			if err == nil {
				updated++
			}
		}
	}
	return updated, nil
}

// Stub
var _ = sql.ErrNoRows
