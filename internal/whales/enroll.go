package whales

import (
	"context"
	"database/sql"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// EnrollerService periodically scans kalshi_tape for high-WR nicks not in watchlist.
// Adds any whale with >=100 settled fires and >=95% WR (Kalshi truth via market_results).
type EnrollerService struct {
	db *sql.DB
}

func NewEnroller(db *sql.DB) *EnrollerService {
	return &EnrollerService{db: db}
}

func (e *EnrollerService) Run(ctx context.Context) {
	shared.Info("enroller", "starting", nil)
	// Run every 30 min
	tk := time.NewTicker(30 * time.Minute)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			n := e.scanAndEnroll()
			if n > 0 {
				shared.Info("enroller", "auto-enrolled", map[string]any{"n": n})
			}
		}
	}
}

func (e *EnrollerService) scanAndEnroll() int {
	// Find candidate nicks: >=100 fires in last 14d, not already in watchlist
	rows, err := e.db.Query(`
		SELECT t.taker_nick,
			COUNT(*) as n,
			SUM(CASE WHEN
				(t.taker_side = LOWER(mr.result) AND (t.taker_action IS NULL OR t.taker_action != 'sell')) OR
				(t.taker_side != LOWER(mr.result) AND t.taker_action = 'sell')
				THEN 1 ELSE 0 END) as wins
		FROM kalshi_tape t
		JOIN market_results mr ON mr.ticker = t.ticker
		WHERE t.taker_nick != '' AND t.taker_nick IS NOT NULL
		  AND t.ts >= strftime('%s','now','-14 days')
		  AND mr.result IN ('YES','NO')
		  AND t.taker_nick NOT IN (SELECT nick FROM whales_watchlist)
		GROUP BY t.taker_nick
		HAVING n >= 100`)
	if err != nil {
		return 0
	}
	defer rows.Close()
	now := time.Now().Unix()
	count := 0
	for rows.Next() {
		var nick string
		var n, wins int
		rows.Scan(&nick, &n, &wins)
		wr := float64(wins) / float64(n)
		if wr < 0.95 {
			continue
		}
		_, err := e.db.Exec(`INSERT OR IGNORE INTO whales_watchlist
			(nick, source, added_at, last_wr, last_n, last_eval_at, notes)
			VALUES (?, 'auto-enrolled', ?, ?, ?, ?, ?)`,
			nick, now, wr, n, now, "auto-enrolled via 14d kalshi tape WR threshold")
		if err == nil {
			count++
			shared.Info("enroller", "added whale", map[string]any{
				"nick": nick, "wr": wr, "n": n,
			})
		}
	}
	return count
}
