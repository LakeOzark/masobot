package db

import (
	"database/sql"
	_ "modernc.org/sqlite"
)

// Open returns a SQLite connection with sane defaults for single-writer use.
// Uses modernc.org/sqlite (pure Go, no CGO).
func Open(path string) (*sql.DB, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(30000)&_pragma=cache_size(-200000)&_pragma=wal_autocheckpoint(200)&_pragma=journal_size_limit(33554432)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single writer pattern: max 1 write connection ever
	conn.SetMaxOpenConns(8)
	if err := conn.Ping(); err != nil {
		return nil, err
	}
	return conn, nil
}

// Migrate creates all tables idempotently. Called once at startup.
func Migrate(db *sql.DB) error {
	stmts := []string{
		// kalshi_ticks: orderbook snapshots per active market, polled by adapter
		`CREATE TABLE IF NOT EXISTS kalshi_ticks (
			id INTEGER PRIMARY KEY,
			coin TEXT, ticker TEXT,
			close_utc INTEGER, -- window close epoch
			yes_bid REAL, yes_ask REAL, last_price REAL,
			coin_price REAL,
			ts INTEGER -- when we polled
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ticks_ticker_ts ON kalshi_ticks(ticker, ts)`,
		`CREATE INDEX IF NOT EXISTS idx_ticks_coin_ts ON kalshi_ticks(coin, ts)`,

		// kalshi_tape: executed trades from public tape
		`CREATE TABLE IF NOT EXISTS kalshi_tape (
			trade_id TEXT PRIMARY KEY,
			ticker TEXT, coin TEXT,
			taker_side TEXT, taker_action TEXT,
			count REAL, price_cents INTEGER,
			taker_nick TEXT,
			create_date TEXT,
			ts INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tape_nick_ts ON kalshi_tape(taker_nick, ts DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_tape_ticker ON kalshi_tape(ticker)`,
		`CREATE INDEX IF NOT EXISTS idx_tape_coin_ts ON kalshi_tape(coin, ts DESC)`,

		// market_results: Kalshi-side YES/NO outcome (truth)
		`CREATE TABLE IF NOT EXISTS market_results (
			ticker TEXT PRIMARY KEY,
			result TEXT, -- 'YES' or 'NO'
			settlement_value_dollars REAL,
			fetched_at INTEGER
		)`,

		// orders: every order we placed via Execution Service
		`CREATE TABLE IF NOT EXISTS orders (
			id INTEGER PRIMARY KEY,
			ts_placed INTEGER, ts_filled INTEGER, ts_canceled INTEGER,
			strategy TEXT, mode TEXT,
			coin TEXT, ticker TEXT,
			side TEXT, action TEXT,
			limit_price_cents INTEGER,
			count_requested INTEGER, count_filled INTEGER,
			avg_fill_price REAL,
			fees_dollars REAL,
			client_order_id TEXT, live_order_id TEXT,
			status TEXT, -- placed | filled | canceled | rejected
			result TEXT, -- WIN | LOSS | UNFILLED (set on settle)
			pnl_usd REAL,
			-- raw_intent and raw_response for audit
			intent_json TEXT, response_json TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_orders_strategy_ts ON orders(strategy, ts_placed DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_orders_status ON orders(status)`,
		`CREATE INDEX IF NOT EXISTS idx_orders_ticker ON orders(ticker)`,

		// strategy_state: per-strategy bookkeeping for Wilson LB, lifetime stats
		`CREATE TABLE IF NOT EXISTS strategy_state (
			strategy TEXT PRIMARY KEY,
			lifetime_wins INTEGER DEFAULT 0,
			lifetime_losses INTEGER DEFAULT 0,
			lifetime_pnl REAL DEFAULT 0,
			daily_pnl REAL DEFAULT 0,
			daily_day TEXT,
			status TEXT DEFAULT 'paper', -- paper | live | halted | disabled
			updated_at INTEGER
		)`,

		// panel_reviews: every LLM panel review with consensus + applied tweaks
		`CREATE TABLE IF NOT EXISTS panel_reviews (
			id INTEGER PRIMARY KEY,
			ts INTEGER,
			window_start INTEGER, window_end INTEGER,
			context_json TEXT,
			llm_responses_json TEXT,
			consensus_json TEXT,
			applied_json TEXT
		)`,

		// whales_watchlist: auto-enrolled + curated whales
		`CREATE TABLE IF NOT EXISTS whales_watchlist (
			nick TEXT PRIMARY KEY,
			source TEXT, -- curated | auto-enrolled
			added_at INTEGER,
			last_wr REAL, last_n INTEGER, last_eval_at INTEGER,
			notes TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS ws_trades (
			trade_id TEXT PRIMARY KEY,
			ticker TEXT, taker_side TEXT,
			count REAL, yes_price_dollars REAL,
			ts_us INTEGER, created_time TEXT,
			ingest_ts_us INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ws_trades_ticker_ts ON ws_trades(ticker, ts_us DESC)`,
		`CREATE TABLE IF NOT EXISTS ws_ticker (
			id INTEGER PRIMARY KEY,
			ticker TEXT,
			yes_bid REAL, yes_ask REAL, last_price REAL,
			ts_us INTEGER, ingest_ts_us INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ws_ticker_tkr_ts ON ws_ticker(ticker, ts_us DESC)`,
		`CREATE TABLE IF NOT EXISTS ws_book_delta (id INTEGER PRIMARY KEY, ticker TEXT, side TEXT, price REAL, delta REAL, ts_ms INTEGER, ingest_ts_us INTEGER)`,
		`CREATE INDEX IF NOT EXISTS idx_ws_book_tkr_ts ON ws_book_delta(ticker, ts_ms DESC)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	return nil
}
