package dashboard

import (
	"time"
	"encoding/json"
	"net/http"
	"strconv"
)

// GET /api/candles?coin=BTC&res=60&n=120
// res = bucket seconds (60=1m, 300=5m, 900=15m). Default 60.
// n = number of recent buckets to return. Default 120.
func (s *Server) handleCandles(w http.ResponseWriter, r *http.Request) {
	coin := r.URL.Query().Get("coin")
	if coin == "" {
		http.Error(w, `{"error":"coin required"}`, 400)
		return
	}
	res := 60
	if v, err := strconv.Atoi(r.URL.Query().Get("res")); err == nil && v > 0 {
		res = v
	}
	n := 120
	if v, err := strconv.Atoi(r.URL.Query().Get("n")); err == nil && v > 0 && v <= 5000 {
		n = v
	}

	// Bucket by floor(ts/res)*res. Aggregate coin_price into OHLC.
	// SQLite has no native FIRST_VALUE/LAST_VALUE in old builds, so use a subquery.
	q := `
		WITH bucketed AS (
			SELECT
				(ts/?)*? AS bucket,
				usd AS px,
				ts
			FROM coin_spot
			WHERE coin = ? AND usd > 0 AND ts >= ?
		),
		agg AS (
			SELECT
				bucket,
				MIN(px) AS lo,
				MAX(px) AS hi,
				COUNT(*) AS n
			FROM bucketed
			GROUP BY bucket
		),
		first_last AS (
			SELECT
				b.bucket,
				(SELECT px FROM bucketed b2 WHERE b2.bucket=b.bucket ORDER BY ts ASC LIMIT 1) AS op,
				(SELECT px FROM bucketed b2 WHERE b2.bucket=b.bucket ORDER BY ts DESC LIMIT 1) AS cl
			FROM agg b
		)
		SELECT a.bucket, f.op, a.hi, a.lo, f.cl, a.n
		FROM agg a JOIN first_last f USING(bucket)
		ORDER BY a.bucket DESC
		LIMIT ?`
	tsFloor := time.Now().Unix() - int64(n)*int64(res)*2  // 2x safety margin for gaps
	rows, err := s.db.Query(q, res, res, coin, tsFloor, n)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()

	type candle struct {
		T int64   `json:"t"`
		O float64 `json:"o"`
		H float64 `json:"h"`
		L float64 `json:"l"`
		C float64 `json:"c"`
		N int     `json:"n"`
	}
	var out []candle
	for rows.Next() {
		var c candle
		if err := rows.Scan(&c.T, &c.O, &c.H, &c.L, &c.C, &c.N); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		out = append(out, c)
	}
	// Reverse to chronological order for charts
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"coin":    coin,
		"res":     res,
		"candles": out,
	})
}
