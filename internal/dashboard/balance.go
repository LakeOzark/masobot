package dashboard

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/crustaison/masobot/internal/adapter"
)

// Balance is cached 30s to avoid hammering Kalshi.
type balanceCache struct {
	mu      sync.Mutex
	at      time.Time
	payload []byte
	status  int
}

var bCache = &balanceCache{}

func (s *Server) handleBalance(w http.ResponseWriter, r *http.Request) {
	if s.kalshi == nil {
		http.Error(w, `{"error":"kalshi adapter not wired"}`, 500)
		return
	}
	bCache.mu.Lock()
	defer bCache.mu.Unlock()
	if time.Since(bCache.at) < 30*time.Second && len(bCache.payload) > 0 {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "hit")
		w.WriteHeader(bCache.status)
		w.Write(bCache.payload)
		return
	}
	status, body, err := s.kalshi.Get("/portfolio/balance")
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	// Kalshi returns { "balance": 12345 } in cents. Normalize.
	var parsed map[string]any
	if e := json.Unmarshal(body, &parsed); e == nil {
		if cents, ok := parsed["balance"].(float64); ok {
			parsed["balance_cents"] = cents
			parsed["balance_usd"] = cents / 100.0
			body, _ = json.Marshal(parsed)
		}
	}
	bCache.at = time.Now()
	bCache.payload = body
	bCache.status = status
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(body)
}

// Compile-time assertion of import use to silence unused checker
var _ = adapter.Kalshi{}
