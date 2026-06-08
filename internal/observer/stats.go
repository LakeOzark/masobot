package observer

import "database/sql"

// CollectStats gathers a snapshot for observer heartbeats.
func CollectStats(db *sql.DB) map[string]any {
	out := map[string]any{}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM kalshi_ticks").Scan(&n)
	out["kalshi_ticks_total"] = n
	db.QueryRow("SELECT COUNT(*) FROM kalshi_tape").Scan(&n)
	out["kalshi_tape_total"] = n
	db.QueryRow("SELECT COUNT(*) FROM orders").Scan(&n)
	out["orders_total"] = n
	db.QueryRow("SELECT COUNT(*) FROM orders WHERE result='WIN'").Scan(&n)
	out["wins"] = n
	db.QueryRow("SELECT COUNT(*) FROM orders WHERE result='LOSS'").Scan(&n)
	out["losses"] = n
	var pnl sql.NullFloat64
	db.QueryRow("SELECT COALESCE(SUM(pnl_usd),0) FROM orders").Scan(&pnl)
	out["pnl_total"] = pnl.Float64
	return out
}
