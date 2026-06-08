package db

import (
	"context"
	"database/sql"
	"os"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// Checkpointer runs PRAGMA wal_checkpoint(TRUNCATE) opportunistically when
// the strategy engine has nothing to do — i.e. every active 15m window is
// in its mid-zone where Pattern F (sl >= 780) and Pattern L (sl <= 90) cannot
// fire. That's an 11-minute idle band per window, plenty of room to flush
// WAL without contending with write-bursts.
//
// Logic per tick (every 30s):
//  1. Read DISTINCT close_utc > now from kalshi_ticks (== active windows)
//  2. If ANY window has sl in [0, 100] OR [770, 900], skip — bursty zone
//  3. Else: run wal_checkpoint(TRUNCATE) and log the size delta

type Checkpointer struct {
	db      *sql.DB
	walPath string
	last    time.Time
}

func NewCheckpointer(db *sql.DB, dbPath string) *Checkpointer {
	return &Checkpointer{db: db, walPath: dbPath + "-wal"}
}

func (c *Checkpointer) Run(ctx context.Context) {
	shared.Info("checkpointer", "starting", map[string]any{"interval_sec": 30})
	tk := time.NewTicker(30 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			c.maybeCheckpoint()
		}
	}
}

func (c *Checkpointer) maybeCheckpoint() {
	now := time.Now().Unix()
	rows, err := c.db.Query(`SELECT DISTINCT close_utc FROM kalshi_ticks WHERE close_utc > ?`, now)
	if err != nil {
		return
	}
	defer rows.Close()
	bursty := false
	active := false
	for rows.Next() {
		var closeUTC int64
		_ = rows.Scan(&closeUTC)
		active = true
		sl := closeUTC - now
		// Avoid the open-fire zone (last 2 min of placement) and the late-fire zone (last 90s)
		if sl <= 100 || sl >= 770 {
			bursty = true
			break
		}
	}
	if !active {
		// No active windows (Kalshi maintenance / pre-open). Safe to checkpoint.
	} else if bursty {
		return
	}

	// Throttle: at most one checkpoint per minute even if quiet, to leave
	// some breathing room for any background work.
	if time.Since(c.last) < time.Minute {
		return
	}

	preSize := walSize(c.walPath)
	var busy, total, ckpt int
	if err := c.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &total, &ckpt); err != nil {
		shared.Warn("checkpointer", "ckpt err", map[string]any{"err": err.Error()})
		return
	}
	postSize := walSize(c.walPath)
	c.last = time.Now()
	freed := preSize - postSize
	shared.Info("checkpointer", "ran", map[string]any{
		"busy":       busy,
		"total_pages": total,
		"checkpointed": ckpt,
		"freed_bytes":  freed,
		"wal_post_bytes": postSize,
	})
}

func walSize(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return 0
}
