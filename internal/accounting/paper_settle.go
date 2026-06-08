package accounting

import (
	"context"
	"database/sql"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// Service settles paper orders against market_results.
// For paper-mode orders, we ASSUME the order would have rested + filled IF
// market price reached our limit during the window. Otherwise UNFILLED.
type Service struct {
	db *sql.DB
}

func NewService(db *sql.DB) *Service {
	return &Service{db: db}
}

func (s *Service) Run(ctx context.Context) {
	shared.Info("accounting", "starting", nil)
	tk := time.NewTicker(60 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			pn, err := s.settlePaper()
			if err != nil {
				shared.Warn("accounting", "paper settle err", map[string]any{"err": err.Error()})
			}
			ln, err := s.settleLive()
			if err != nil {
				shared.Warn("accounting", "live settle err", map[string]any{"err": err.Error()})
			}
			if pn > 0 || ln > 0 {
				shared.Info("accounting", "settled", map[string]any{"paper": pn, "live": ln})
			}
		}
	}
}

// settlePaper finds paper orders past close with a market_result and settles them.
// Fill semantics:
//   YES @ X cents: fills if min(yes_ask) over the window <= X/100
//   NO  @ X cents: fills if max(yes_bid) over the window >= 1 - X/100  (no_ask <= X)
// PnL: WIN = contracts × (1.00 - fill_price - fee). LOSS = -contracts × (fill_price + fee).
func (s *Service) settlePaper() (int, error) {
	rows, err := s.db.Query(`SELECT o.id, o.ticker, o.side, o.limit_price_cents,
		o.count_requested, mr.result
		FROM orders o JOIN market_results mr ON mr.ticker = o.ticker
		WHERE o.live_order_id IS NULL
		  AND o.result IS NULL
		  AND o.status = 'placed'
		LIMIT 500`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type pending struct {
		ID         int
		Ticker     string
		Side       string
		LimitCents int
		Count      int
		Outcome    string
	}
	var pendings []pending
	for rows.Next() {
		var p pending
		rows.Scan(&p.ID, &p.Ticker, &p.Side, &p.LimitCents, &p.Count, &p.Outcome)
		pendings = append(pendings, p)
	}
	updated := 0
	now := time.Now().Unix()
	for _, p := range pendings {
		// Check fill
		var filled bool
		var fillPrice float64
		if p.Side == "yes" {
			// Maker BID at X¢ fills only if the BOOK'S best bid actually sweeps
			// up to X (someone has to hit us). Mirror of the NO-side rule below.
			// Previous code used MIN(yes_ask) which fills on every window — bug.
			var maxYB sql.NullFloat64
			s.db.QueryRow(`SELECT MAX(yes_bid) FROM kalshi_ticks WHERE ticker=? AND yes_bid > 0`,
				p.Ticker).Scan(&maxYB)
			if maxYB.Valid && maxYB.Float64 >= float64(p.LimitCents)/100.0 {
				filled = true
				fillPrice = float64(p.LimitCents) / 100.0
			}
		} else {
			var maxYB sql.NullFloat64
			s.db.QueryRow(`SELECT MAX(yes_bid) FROM kalshi_ticks WHERE ticker=? AND yes_bid > 0`,
				p.Ticker).Scan(&maxYB)
			threshold := 1.0 - float64(p.LimitCents)/100.0
			if maxYB.Valid && maxYB.Float64 >= threshold {
				filled = true
				fillPrice = float64(p.LimitCents) / 100.0
			}
		}
		if !filled {
			s.db.Exec(`UPDATE orders SET status='unfilled', result='UNFILLED', pnl_usd=0, ts_filled=? WHERE id=?`,
				now, p.ID)
			updated++
			continue
		}
		// Settle
		fee := 0.07 * fillPrice * (1.0 - fillPrice)
		var pnl float64
		var result string
		win := (p.Side == "yes" && p.Outcome == "YES") || (p.Side == "no" && p.Outcome == "NO")
		if win {
			pnl = float64(p.Count) * (1.0 - fillPrice - fee)
			result = "WIN"
		} else {
			pnl = -float64(p.Count) * (fillPrice + fee)
			result = "LOSS"
		}
		_, err := s.db.Exec(`UPDATE orders
			SET status='settled', result=?, pnl_usd=?, count_filled=?,
			    avg_fill_price=?, fees_dollars=?, ts_filled=?
			WHERE id=?`,
			result, pnl, p.Count, fillPrice, fee, now, p.ID)
		if err == nil {
			updated++
		}
	}
	return updated, nil
}

// settleLive finalizes live orders that have a market_result. Reconcile has
// already updated status + count_filled + avg_fill_price from Kalshi; this
// function applies WIN/LOSS/UNFILLED + pnl_usd based on actual fills.
//
//   status=filled    + count_filled > 0  → settle WIN or LOSS on actual fill
//   status=canceled  + count_filled == 0 → UNFILLED, pnl=0
//   status=canceled  + count_filled > 0  → partial fill, settle on filled qty
func (s *Service) settleLive() (int, error) {
	rows, err := s.db.Query(`SELECT o.id, o.ticker, o.side, o.status,
		COALESCE(o.count_filled,0), COALESCE(o.avg_fill_price,0),
		COALESCE(o.fees_dollars,0), mr.result
		FROM orders o JOIN market_results mr ON mr.ticker = o.ticker
		WHERE o.live_order_id IS NOT NULL AND o.live_order_id != ''
		  AND o.result IS NULL
		  AND o.status IN ('filled','canceled')
		LIMIT 500`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type pending struct {
		ID         int
		Ticker     string
		Side       string
		Status     string
		Filled     int
		AvgFill    float64
		Fees       float64
		Outcome    string
	}
	var pendings []pending
	for rows.Next() {
		var p pending
		rows.Scan(&p.ID, &p.Ticker, &p.Side, &p.Status, &p.Filled, &p.AvgFill, &p.Fees, &p.Outcome)
		pendings = append(pendings, p)
	}
	updated := 0
	now := time.Now().Unix()
	for _, p := range pendings {
		if p.Filled <= 0 {
			s.db.Exec(`UPDATE orders SET result='UNFILLED', pnl_usd=0, ts_filled=? WHERE id=?`,
				now, p.ID)
			updated++
			continue
		}
		// Compute pnl. Win = filled × (1 − avg_fill) − fees. Loss = −(filled × avg_fill + fees).
		// Wait — fees were already charged at fill (Kalshi semantics); they're
		// part of the cost basis. Use the Kalshi-reported fees if non-zero,
		// else fall back to our 0.07×p×(1−p) approximation on the fill price.
		fee := p.Fees
		if fee <= 0 {
			fee = 0.07 * p.AvgFill * (1.0 - p.AvgFill) * float64(p.Filled)
		}
		win := (p.Side == "yes" && p.Outcome == "YES") || (p.Side == "no" && p.Outcome == "NO")
		var pnl float64
		var result string
		if win {
			pnl = float64(p.Filled)*(1.0-p.AvgFill) - fee
			result = "WIN"
		} else {
			pnl = -(float64(p.Filled)*p.AvgFill + fee)
			result = "LOSS"
		}
		_, err := s.db.Exec(`UPDATE orders
			SET result=?, pnl_usd=?, fees_dollars=?, ts_filled=COALESCE(ts_filled,?)
			WHERE id=?`,
			result, pnl, fee, now, p.ID)
		if err == nil {
			updated++
		}
	}
	return updated, nil
}
