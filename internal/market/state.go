package market

import (
	"sync"

	"github.com/crustaison/masobot/internal/shared"
)

// State is the in-memory cache of current orderbook + coin prices.
// Updated by adapter (single writer); read by strategies, dashboard, panel.
type State struct {
	mu          sync.RWMutex
	byTicker    map[string]shared.MarketSnapshot
	byCoin      map[string][]shared.MarketSnapshot // most recent per coin
	OnNewTicker func(snap shared.MarketSnapshot)   // fired async on first sight of a ticker
}

func NewState() *State {
	return &State{
		byTicker: make(map[string]shared.MarketSnapshot),
		byCoin:   make(map[string][]shared.MarketSnapshot),
	}
}

func (s *State) Update(snap shared.MarketSnapshot) {
	s.mu.Lock()
	_, seen := s.byTicker[snap.Ticker]
	s.byTicker[snap.Ticker] = snap
	// Keep last 20 per coin for velocity calcs
	prev := s.byCoin[snap.Coin]
	prev = append(prev, snap)
	if len(prev) > 20 {
		prev = prev[len(prev)-20:]
	}
	s.byCoin[snap.Coin] = prev
	cb := s.OnNewTicker
	s.mu.Unlock()
	// Fire callback for NEW tickers AFTER releasing lock — keeps callback fast-paths
	// from holding the state lock during downstream emits.
	if !seen && cb != nil {
		go cb(snap)
	}
}

func (s *State) ActiveTickers() []shared.MarketSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]shared.MarketSnapshot, 0, len(s.byTicker))
	for _, v := range s.byTicker {
		out = append(out, v)
	}
	return out
}

func (s *State) Get(ticker string) (shared.MarketSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.byTicker[ticker]
	return v, ok
}

func (s *State) RecentByCoin(coin string) []shared.MarketSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]shared.MarketSnapshot, len(s.byCoin[coin]))
	copy(out, s.byCoin[coin])
	return out
}
