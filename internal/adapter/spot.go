package adapter

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// SpotPoller fetches real underlying coin prices from Coinbase public spot.
// Kalshi's "floor_strike" field is the market strike, NOT the live spot.
// We store actual spot in a separate table so candles & forecast are honest.
type SpotPoller struct {
	db     *sql.DB
	client *http.Client
}

var coinbaseCoins = map[string]string{
	"BTC":  "BTC-USD",
	"ETH":  "ETH-USD",
	"SOL":  "SOL-USD",
	"XRP":  "XRP-USD",
	"DOGE": "DOGE-USD",
	"BNB":  "BNB-USD",
	"HYPE": "HYPE-USD",
}

func spotHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        20,
			MaxIdleConnsPerHost: 8,
			MaxConnsPerHost:     16,
			IdleConnTimeout:     90 * time.Second,
			DisableKeepAlives:   false,
			ForceAttemptHTTP2:   true,
		},
	}
}

func NewSpotPoller(db *sql.DB) *SpotPoller {
	return &SpotPoller{db: db, client: spotHTTPClient()}
}

func (s *SpotPoller) Ensure(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS coin_spot (
			coin TEXT,
			ts   INTEGER,
			usd  REAL,
			PRIMARY KEY(coin, ts)
		)`)
	if err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_spot_coin_ts ON coin_spot(coin, ts DESC)`)
	return nil
}

type coinbaseResp struct {
	Data struct {
		Amount string `json:"amount"`
		Base   string `json:"base"`
	} `json:"data"`
}

func (s *SpotPoller) fetchOne(ctx context.Context, pair string) (float64, error) {
	url := fmt.Sprintf("https://api.coinbase.com/v2/prices/%s/spot", pair)
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("coinbase %d", resp.StatusCode)
	}
	var cb coinbaseResp
	if err := json.NewDecoder(resp.Body).Decode(&cb); err != nil {
		return 0, err
	}
	return strconv.ParseFloat(cb.Data.Amount, 64)
}

func (s *SpotPoller) Run(ctx context.Context) {
	if err := s.Ensure(ctx); err != nil {
		shared.Err("spot", "ensure schema", map[string]any{"err": err.Error()})
		return
	}
	shared.Info("spot", "starting", map[string]any{"coins": len(coinbaseCoins), "poll_secs": 2})
	tk := time.NewTicker(2 * time.Second)
	defer tk.Stop()
	// Tick once immediately
	s.pollAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			s.pollAll(ctx)
		}
	}
}

func (s *SpotPoller) pollAll(ctx context.Context) {
	now := time.Now().Unix()
	ok, fail := 0, 0
	for coin, pair := range coinbaseCoins {
		px, err := s.fetchOne(ctx, pair)
		if err != nil || px <= 0 {
			fail++
			continue
		}
		if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO coin_spot(coin, ts, usd) VALUES(?,?,?)`, coin, now, px); err != nil {
			fail++
			continue
		}
		ok++
	}
	if fail > 0 {
		shared.Warn("spot", "poll cycle", map[string]any{"ok": ok, "fail": fail})
	} else {
		shared.Info("spot", "poll cycle", map[string]any{"ok": ok})
	}
}
