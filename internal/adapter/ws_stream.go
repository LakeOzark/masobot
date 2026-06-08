package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/crustaison/masobot/internal/shared"
)

// WSStream subscribes to Kalshi WebSocket orderbook + trade channels.
// Pushes updates into the same kalshi_ticks / kalshi_tape paths so existing
// strategies see real-time data instead of waiting 5s for the REST poll.
//
// Channels we subscribe to:
//   orderbook_delta   — live yes/no quote updates per ticker
//   trade             — every trade as it happens (lets us see ox the instant
//                       her order matches, not 1-3s later via REST polling)
//
// This is the latency layer that lets us race the same orderbook dislocations
// ox sweeps, instead of being downstream of her tape.

// CoinEngineCfg parameterizes the per-coin inline trigger engine.
// Add a coin here to enable BTC-style bidirectional + cheap_walk legs.
type CoinEngineCfg struct {
	Enabled              bool    // master on/off for this coin
	Bidirectional        bool    // fire YES-side branch when yb >= 0.55
	MakerLong            bool    // fire third leg (maker_rest at LIMIT 99c/1c)
	CheapWalkEnabled     bool    // fire cheap_walk schedule
	CheapWalkWindows     []int   // sl thresholds, largest->smallest
	CheapWalkLimit       int     // LIMIT cents on cheap_walk (default 98)
	CheapWalkBudget      float64 // USD budget for cheap_walk sizing (default 1.00)
	CheapWalkExtremeHigh float64 // yb >= this -> YES winning (default 0.95)
	CheapWalkExtremeLow  float64 // yb <= this -> NO  winning (default 0.05)
	// Per-tier yb thresholds for the inline_subcent_ask + pattern_coin_X.tier shared gate.
	// These let us tighten one coin without affecting others. SOL got hit at the loose
	// defaults 2026-06-01, so SOL uses tightened values.
	TierA_YesMin float64 // sl<=60  YES fires when yb >= this (default 0.55)
	TierB_YesMin float64 // sl<=90  YES fires when yb >= this (default 0.80)
	TierC_YesMin float64 // sl<=120 YES fires when yb >= this (default 0.90)
	TierA_NoMax  float64 // sl<=60  NO  fires when yb <= this (default 0.45)
	TierB_NoMax  float64 // sl<=90  NO  fires when yb <= this (default 0.20)
	TierC_NoMax  float64 // sl<=120 NO  fires when yb <= this (default 0.10)
}

// coinEngines: per-coin parameterized engine config.
// 2026-06-01: BTC + ETH live. SOL/HYPE/DOGE/XRP/BNB defined-but-disabled
// for fast flip-to-live once each proves out. Same params as BTC default.
var coinEngines = map[string]CoinEngineCfg{
	"BTC": {Enabled: true,  Bidirectional: true, MakerLong: true, CheapWalkEnabled: false, CheapWalkWindows: []int{60, 40, 20, 5}, CheapWalkLimit: 99, CheapWalkBudget: 1.00, CheapWalkExtremeHigh: 0.95, CheapWalkExtremeLow: 0.05, TierA_YesMin: 0.90, TierB_YesMin: 0.95, TierC_YesMin: 0.97, TierA_NoMax: 0.10, TierB_NoMax: 0.05, TierC_NoMax: 0.03},
	"ETH": {Enabled: true,  Bidirectional: true, MakerLong: true, CheapWalkEnabled: true, CheapWalkWindows: []int{60, 40, 20, 5}, CheapWalkLimit: 99, CheapWalkBudget: 1.00, CheapWalkExtremeHigh: 0.95, CheapWalkExtremeLow: 0.05, TierA_YesMin: 0.90, TierB_YesMin: 0.95, TierC_YesMin: 0.97, TierA_NoMax: 0.10, TierB_NoMax: 0.05, TierC_NoMax: 0.03},
	"SOL": {Enabled: true,  Bidirectional: true, MakerLong: true, CheapWalkEnabled: true, CheapWalkWindows: []int{60, 40, 20, 5}, CheapWalkLimit: 99, CheapWalkBudget: 1.00, CheapWalkExtremeHigh: 0.95, CheapWalkExtremeLow: 0.05, TierA_YesMin: 0.90, TierB_YesMin: 0.95, TierC_YesMin: 0.97, TierA_NoMax: 0.10, TierB_NoMax: 0.05, TierC_NoMax: 0.03},
	"HYPE": {Enabled: true , Bidirectional: true, MakerLong: true, CheapWalkEnabled: false, CheapWalkWindows: []int{60, 40, 20, 5}, CheapWalkLimit: 99, CheapWalkBudget: 1.00, CheapWalkExtremeHigh: 0.95, CheapWalkExtremeLow: 0.05, TierA_YesMin: 0.90, TierB_YesMin: 0.95, TierC_YesMin: 0.97, TierA_NoMax: 0.10, TierB_NoMax: 0.05, TierC_NoMax: 0.03},
	"DOGE": {Enabled: true , Bidirectional: true, MakerLong: true, CheapWalkEnabled: true, CheapWalkWindows: []int{60, 40, 20, 5}, CheapWalkLimit: 99, CheapWalkBudget: 1.00, CheapWalkExtremeHigh: 0.95, CheapWalkExtremeLow: 0.05, TierA_YesMin: 0.90, TierB_YesMin: 0.95, TierC_YesMin: 0.97, TierA_NoMax: 0.10, TierB_NoMax: 0.05, TierC_NoMax: 0.03},
	"XRP": {Enabled: true , Bidirectional: true, MakerLong: true, CheapWalkEnabled: true, CheapWalkWindows: []int{60, 40, 20, 5}, CheapWalkLimit: 99, CheapWalkBudget: 1.00, CheapWalkExtremeHigh: 0.95, CheapWalkExtremeLow: 0.05, TierA_YesMin: 0.90, TierB_YesMin: 0.95, TierC_YesMin: 0.97, TierA_NoMax: 0.10, TierB_NoMax: 0.05, TierC_NoMax: 0.03},
	"BNB": {Enabled: true , Bidirectional: true, MakerLong: true, CheapWalkEnabled: false, CheapWalkWindows: []int{60, 40, 20, 5}, CheapWalkLimit: 99, CheapWalkBudget: 1.00, CheapWalkExtremeHigh: 0.95, CheapWalkExtremeLow: 0.05, TierA_YesMin: 0.90, TierB_YesMin: 0.95, TierC_YesMin: 0.97, TierA_NoMax: 0.10, TierB_NoMax: 0.05, TierC_NoMax: 0.03},
}

type WSStream struct {
	k         *Kalshi
	wsURL     string
	msgID     atomic.Uint64
	subscribed atomic.Bool

	// Subscribed tickers (filled by adapter as new active markets appear)
	mu      sync.Mutex
	tickers map[string]bool

	// Inline intent emission — engine's Out channel injected from main.
	// When the WS handler detects a book-extreme add, it pushes an intent here
	// for the execution service to place IMMEDIATELY (no engine tick wait).
	intents chan<- shared.OrderIntent

	// Per-(ticker, side) cooldown to prevent firing 5 times on a single
	// burst of deltas. Key: "<ticker>|<side>" → last-fire unix-ms.
	cdMu      sync.Mutex
	lastFire  map[string]int64

	// Pre-position tracking — fire ONE maker_rest per ticker the first time
	// we see it, to gain time priority equal to whales who post at cycle open.
	prepostedMu sync.Mutex
	preposted   map[string]bool

	// Per-(ticker, leg) one-shot dedupe. Cap each leg at 1 contract per cycle.
	legMu    sync.Mutex
	legFired map[string]bool

	// pattern_sweep_3c: per-coin daily spend tracker ($2/coin cap)
	sweepBudgetMu    sync.Mutex
	sweepBudgetSpent map[string]float64
	sweepBudgetDay   string

	rawFrameLogged atomic.Bool
	firstFillLogged atomic.Bool
}

func NewWSStream(k *Kalshi, intents chan<- shared.OrderIntent) *WSStream {
	return &WSStream{
		k:        k,
		wsURL:    "wss://api.elections.kalshi.com/trade-api/ws/v2",
		tickers:  map[string]bool{},
		intents:  intents,
		lastFire:  map[string]int64{},
		preposted: map[string]bool{},
		legFired:  map[string]bool{},
		sweepBudgetSpent: map[string]float64{},
		sweepBudgetDay:   "",
	}
}

func (w *WSStream) Run(ctx context.Context) {
	// Wait for collector to populate at least one active ticker before
	// opening the WS connection — otherwise initial subscribe is empty.
	for {
		if ctx.Err() != nil {
			return
		}
		if globalMarketState != nil && len(globalMarketState.ActiveTickers()) > 0 {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	backoff := time.Second
	for {
		if err := w.connectAndStream(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			shared.Warn("ws", "stream err; reconnecting", map[string]any{"err": err.Error(), "backoff_ms": backoff.Milliseconds()})
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
	}
}

func (w *WSStream) connectAndStream(ctx context.Context) error {
	// Auth header — same RSA-PSS signing as REST
	ts, sig, err := w.k.sign("GET", "/trade-api/ws/v2")
	if err != nil {
		return fmt.Errorf("sign: %w", err)
	}
	headers := http.Header{}
	headers.Set("KALSHI-ACCESS-KEY", w.k.keyID)
	headers.Set("KALSHI-ACCESS-TIMESTAMP", ts)
	headers.Set("KALSHI-ACCESS-SIGNATURE", sig)

	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, w.wsURL, &websocket.DialOptions{
		HTTPHeader: headers,
	})
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(2 * 1024 * 1024)
	shared.Info("ws", "connected", map[string]any{"url": w.wsURL})

	// Subscribe to ticker_v2 for all currently-active markets we know about.
	// Subscribes happen on every connect; if new tickers appear later, the
	// adapter's ticker discovery will need to also send subs (TODO).
	w.subscribe(ctx, conn)

	// Periodic re-subscribe: when new tickers appear in market state, add them.
	go func() {
		tk := time.NewTicker(30 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
				w.subscribeNew(ctx, conn)
			}
		}
	}()

	// Read loop
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, data, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		w.handleMessage(data)
	}
}

// subscribeNew sends a subscribe message for any active tickers we haven't yet
// subscribed to in this session. No-op if none.
func (w *WSStream) subscribeNew(ctx context.Context, conn *websocket.Conn) {
	if globalMarketState == nil {
		return
	}
	w.mu.Lock()
	var fresh []string
	for _, snap := range globalMarketState.ActiveTickers() {
		if !w.tickers[snap.Ticker] {
			w.tickers[snap.Ticker] = true
			fresh = append(fresh, snap.Ticker)
		}
	}
	w.mu.Unlock()
	if len(fresh) == 0 {
		return
	}
	msg := map[string]any{
		"id":  w.msgID.Add(1),
		"cmd": "subscribe",
		"params": map[string]any{
			"channels":       []string{"orderbook_delta", "trade"},
			"market_tickers": fresh,
		},
	}
	b, _ := json.Marshal(msg)
	if err := conn.Write(ctx, websocket.MessageText, b); err == nil {
		shared.Info("ws", "subscribed fresh", map[string]any{"n": len(fresh)})
	}
}

func (w *WSStream) subscribe(ctx context.Context, conn *websocket.Conn) {
	// Pull active tickers from market state — same set the collector tracks
	if globalMarketState == nil {
		return
	}
	for _, snap := range globalMarketState.ActiveTickers() {
		w.tickers[snap.Ticker] = true
	}
	if len(w.tickers) == 0 {
		shared.Warn("ws", "no active tickers to subscribe", nil)
		return
	}
	var tickerList []string
	for t := range w.tickers {
		tickerList = append(tickerList, t)
	}

	msg := map[string]any{
		"id":   w.msgID.Add(1),
		"cmd":  "subscribe",
		"params": map[string]any{
			"channels":       []string{"orderbook_delta", "trade"},
			"market_tickers": tickerList,
		},
	}
	b, _ := json.Marshal(msg)
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		shared.Warn("ws", "subscribe send err", map[string]any{"err": err.Error()})
		return
	}
	w.subscribed.Store(true)
	shared.Info("ws", "subscribed", map[string]any{"n_tickers": len(tickerList), "channels": []string{"ticker_v2", "trade"}})

	// PROBE: try to subscribe to market_lifecycle (global channel, no tickers)
	probe := map[string]any{
		"id":  w.msgID.Add(1),
		"cmd": "subscribe",
		"params": map[string]any{
			"channels": []string{"market_lifecycle"},
		},
	}
	pb, _ := json.Marshal(probe)
	if err := conn.Write(ctx, websocket.MessageText, pb); err != nil {
		shared.Warn("ws", "lifecycle probe send err", map[string]any{"err": err.Error()})
	} else {
		shared.Info("ws", "lifecycle probe sent", nil)
	}

	// Subscribe to private fill channel (no market_tickers — gets ALL our fills
	// across all markets). Requires authenticated WS connection (we already
	// signed the upgrade).
	fillSub := map[string]any{
		"id":  w.msgID.Add(1),
		"cmd": "subscribe",
		"params": map[string]any{
			"channels": []string{"fill"},
		},
	}
	fb, _ := json.Marshal(fillSub)
	if err := conn.Write(ctx, websocket.MessageText, fb); err != nil {
		shared.Warn("ws", "fill subscribe send err", map[string]any{"err": err.Error()})
	} else {
		shared.Info("ws", "fill channel subscribed", nil)
	}
}

func (w *WSStream) handleMessage(data []byte) {
	// ws_raw spam removed 2026-05-25
	_ = data 
	// Minimal envelope decode
	var env struct {
		Type string          `json:"type"`
		Msg  json.RawMessage `json:"msg"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return
	}
	// Log unknown types once per type — discover what market_lifecycle yields
	switch env.Type {
	case "subscribed", "error":
		shared.Info("ws", "subscribe response", map[string]any{"type": env.Type, "raw": string(data)[:min(len(string(data)),300)]})
	case "market_lifecycle", "market_open", "market_close":
		shared.Info("ws", "LIFECYCLE event", map[string]any{"type": env.Type, "raw": string(data)[:min(len(string(data)),300)]})
	}
	// fallthrough to known handlers
	switch env.Type {
	case "orderbook_delta":
		var t struct {
			Ticker     string `json:"market_ticker"`
			Price      string `json:"price_dollars"`
			DeltaFp    string `json:"delta_fp"`
			Side       string `json:"side"` // "yes" or "no"
			TsMs       int64  `json:"ts_ms"`
		}
		if err := json.Unmarshal(env.Msg, &t); err != nil {
			return
		}
		// === PRE-POSITION (2026-05-31): for BTC/ETH/SOL, fire ONE maker_rest
		// at LIMIT 1c NO once sl drops into target window. Gives time priority
		// in queue to compete with ox/szg whose orders rest from cycle open.
		// Fires once per ticker; window pushed DEEPER for regime certainty.
		prepCoin := ""
		switch {
		case strings.HasPrefix(t.Ticker, "KXBTC15M"): prepCoin = "BTC"
		case strings.HasPrefix(t.Ticker, "KXETH15M"): prepCoin = "ETH"
		case strings.HasPrefix(t.Ticker, "KXSOL15M"): prepCoin = "SOL"
		}
		if false && prepCoin != "" && w.intents != nil && globalMarketState != nil {
			// DISABLED 2026-05-31: always-NO at sl 200-400 lost every cycle
			// that settled YES. Replace with winning-side-aware leg when ready.
			w.prepostedMu.Lock()
			done := w.preposted[t.Ticker]
			w.prepostedMu.Unlock()
			if !done {
				if snap, ok := globalMarketState.Get(t.Ticker); ok {
					sl := int(snap.CloseUTC.Sub(time.Now()).Seconds())
					if sl >= 200 && sl <= 400 {
						prepIntent := shared.OrderIntent{
							Strategy:     "pattern_coin_" + strings.ToLower(prepCoin) + ".preposition.maker_no",
							Coin:         prepCoin,
							Ticker:       t.Ticker,
							Side:         "no",
							LimitCents:   1,
							LimitDollars: 0,
							Contracts:    1,
							Mode:         "maker_rest",
							Reason:       fmt.Sprintf("preposition sl=%ds", sl),
							Live:         true,
							CreatedAt:    time.Now(),
						}
						select {
						case w.intents <- prepIntent:
							// Mark as preposted ONLY after successful emit
							w.prepostedMu.Lock()
							w.preposted[t.Ticker] = true
							w.prepostedMu.Unlock()
							shared.Info("pattern_coin_" + strings.ToLower(prepCoin), "preposition", map[string]any{
								"ticker": t.Ticker, "sl": sl,
							})
						default:
						}
					}
				}
				// Garbage-collect old preposted entries occasionally
				if len(w.preposted) > 200 {
					w.prepostedMu.Lock()
					for k := range w.preposted {
						if !strings.Contains(k, time.Now().Format("260102")) {
							delete(w.preposted, k)
						}
					}
					w.prepostedMu.Unlock()
				}
			} else {
				w.prepostedMu.Unlock()
			}
		}
		// TEMP 2026-05-31: capture raw frame for bid/ask discovery
		if !w.rawFrameLogged.Load() {
			w.rawFrameLogged.Store(true)
			shared.Info("ws_raw_orderbook_delta", "DIAGNOSTIC", map[string]any{
				"raw_json": string(env.Msg),
			})
		}
		price, _ := strconv.ParseFloat(t.Price, 64)
		delta, _ := strconv.ParseFloat(t.DeltaFp, 64)
		nowUs := time.Now().UnixMicro()
		if w.k.db != nil && t.Ticker != "" {
			_, _ = w.k.db.Exec(`INSERT INTO ws_book_delta
				(ticker, side, price, delta, ts_ms, ingest_ts_us)
				VALUES (?, ?, ?, ?, ?, ?)`,
				t.Ticker, t.Side, price, delta, t.TsMs, nowUs)
			// 2026-06-03: push fresh top-of-book into globalMarketState. WS gives us
			// sub-millisecond freshness vs collector's 3s poll. Computes yb (best YES
			// bid) and ya (= 1 - best NO bid) from the accumulator.
			if globalMarketState != nil {
				var bestYesBid, bestNoBid float64
				_ = w.k.db.QueryRow(`SELECT COALESCE(MAX(price),0) FROM (SELECT price, SUM(delta) AS d FROM ws_book_delta WHERE ticker=? AND side='yes' GROUP BY price HAVING d > 0)`, t.Ticker).Scan(&bestYesBid)
				_ = w.k.db.QueryRow(`SELECT COALESCE(MAX(price),0) FROM (SELECT price, SUM(delta) AS d FROM ws_book_delta WHERE ticker=? AND side='no' GROUP BY price HAVING d > 0)`, t.Ticker).Scan(&bestNoBid)
				if bestYesBid > 0 || bestNoBid > 0 {
					// Preserve close_utc/strike/coin from existing snap
					if existing, ok := globalMarketState.Get(t.Ticker); ok {
						newYa := existing.YesAsk
						if bestNoBid > 0 {
							newYa = 1.0 - bestNoBid
						}
						newYb := existing.YesBid
						if bestYesBid > 0 {
							newYb = bestYesBid
						}
						globalMarketState.Update(shared.MarketSnapshot{
							Coin: existing.Coin, Ticker: existing.Ticker, CloseUTC: existing.CloseUTC,
							YesBid: newYb, YesAsk: newYa, LastPrice: existing.LastPrice,
							CoinPrice: existing.CoinPrice, FloorStrike: existing.FloorStrike,
							TickTS: time.Now(),
						})
					}
				}
			}
		}

		// === STANDALONE COIN-ENGINE CHEAP_WALK (2026-06-01) ===
		// Fires independently of inline_subcent — any orderbook_delta event
		// where coin engine is enabled + sl in window + yb extreme. legFired
		// dedupe ensures each window fires AT MOST once per ticker.
		// Trigger: ANY delta event (vs old: only sub-cent ADDs). ~100x fire-rate.
		if w.intents != nil && globalMarketState != nil {
			cwCoin := ""
			switch {
			case strings.HasPrefix(t.Ticker, "KXBTC15M"): cwCoin = "BTC"
			case strings.HasPrefix(t.Ticker, "KXETH15M"): cwCoin = "ETH"
			case strings.HasPrefix(t.Ticker, "KXSOL15M"): cwCoin = "SOL"
			case strings.HasPrefix(t.Ticker, "KXHYPE15M"): cwCoin = "HYPE"
			case strings.HasPrefix(t.Ticker, "KXDOGE15M"): cwCoin = "DOGE"
			case strings.HasPrefix(t.Ticker, "KXXRP15M"): cwCoin = "XRP"
			case strings.HasPrefix(t.Ticker, "KXBNB15M"): cwCoin = "BNB"
			}
			if cfg, ok := coinEngines[cwCoin]; ok && cfg.Enabled && cfg.CheapWalkEnabled && len(cfg.CheapWalkWindows) > 0 {
				if snap, ok := globalMarketState.Get(t.Ticker); ok {
					cwSl := int(snap.CloseUTC.Sub(time.Now()).Seconds())
					if cwSl >= 1 && cwSl <= cfg.CheapWalkWindows[0] && (snap.YesBid >= cfg.CheapWalkExtremeHigh || snap.YesBid <= cfg.CheapWalkExtremeLow) {
						cwSide := ""
						if snap.YesBid >= cfg.CheapWalkExtremeHigh { cwSide = "yes" }
						if snap.YesBid <= cfg.CheapWalkExtremeLow  { cwSide = "no" }
						cwFireWindow := 0
						for _, win := range cfg.CheapWalkWindows {
							if cwSl > win { continue }
							k := fmt.Sprintf("%s|cheap_walk_%d_%s", t.Ticker, win, cwSide)
							w.legMu.Lock()
							d := w.legFired[k]
							w.legMu.Unlock()
							if !d { cwFireWindow = win; break }
						}
						if cwFireWindow > 0 {
							var cwAsk float64
							if cwSide == "yes" {
								cwAsk = snap.YesAsk
							} else {
								cwAsk = 1.0 - snap.YesBid
							}
							// 2026-06-01: removed skip-on-no-cheap (Q1 panel fix).
							// observedAsk derived as (1-YesBid) is an upper bound on NO ASK,
							// not actual book depth. Stale cheap supply may exist deeper than
							// our complementarity proxy can see. Always fire a probe with
							// minimum sizing when gate signal is strong — accept most won't
							// fill, but the rare stale-supply hit is huge.
							if cwAsk > 0 && cwAsk < 1.0 {
								cwContracts := int(cfg.CheapWalkBudget / cwAsk)
								if cwContracts < 1 { cwContracts = 1 }
								if cwContracts > 50 { cwContracts = 50 }
								cwKey := fmt.Sprintf("%s|cheap_walk_%d_%s", t.Ticker, cwFireWindow, cwSide)
								cwIntent := shared.OrderIntent{
									Strategy:     fmt.Sprintf("pattern_coin_%s.cheap_walk_%d_%s", strings.ToLower(cwCoin), cwFireWindow, cwSide),
									Coin:         cwCoin,
									Ticker:       t.Ticker,
									Side:         cwSide,
									LimitCents:   cfg.CheapWalkLimit,
									LimitDollars: 0,
									Contracts:    cwContracts,
									Mode:         "ioc",
									Reason:       fmt.Sprintf("cheap_walk window=%d sl=%ds yb=%.4f ask=%.4f size=%d", cwFireWindow, cwSl, snap.YesBid, cwAsk, cwContracts),
									Live:         true,
									CreatedAt:    time.Now(),
								}
								select {
								case w.intents <- cwIntent:
									w.legMu.Lock(); w.legFired[cwKey] = true; w.legMu.Unlock()
									shared.Info(fmt.Sprintf("pattern_coin_%s", strings.ToLower(cwCoin)), "cheap_walk_fire", map[string]any{
										"ticker": t.Ticker, "window": cwFireWindow, "side": cwSide,
										"sl": cwSl, "yb": snap.YesBid, "ask": cwAsk, "contracts": cwContracts,
									})
								default:
								}
							}
							// 2026-06-02: BTC-only cheap maker ladder.
							// In addition to the IOC taker at 98c, sit 1c + 5c MAKER bids on
							// the NO side. Bounded cost (0.06 per window worst case), lottery
							// upside if a panic-dumper crosses our bid. BTC only for v1.
							if cwCoin == "BTC" && cwSide == "no" {
								for _, tier := range []int{1, 5} {
									tierKey := fmt.Sprintf("%s|cheap_walk_%d_no_maker%dc", t.Ticker, cwFireWindow, tier)
									w.legMu.Lock()
									tierDone := w.legFired[tierKey]
									w.legMu.Unlock()
									if tierDone {
										continue
									}
									tierIntent := shared.OrderIntent{
										Strategy:     fmt.Sprintf("pattern_coin_btc.cheap_walk_%d_no_maker%dc", cwFireWindow, tier),
										Coin:         "BTC",
										Ticker:       t.Ticker,
										Side:         "no",
										LimitCents:   tier,
										LimitDollars: 0,
										Contracts:    1,
										Mode:         "maker_rest",
										Reason:       fmt.Sprintf("cheap_maker tier=%dc window=%d sl=%ds yb=%.4f", tier, cwFireWindow, cwSl, snap.YesBid),
										Live:         true,
										CreatedAt:    time.Now(),
									}
									select {
									case w.intents <- tierIntent:
										w.legMu.Lock(); w.legFired[tierKey] = true; w.legMu.Unlock()
										shared.Info("pattern_coin_btc", "cheap_maker_fire", map[string]any{
											"ticker": t.Ticker, "window": cwFireWindow, "tier_cents": tier,
											"sl": cwSl, "yb": snap.YesBid,
										})
									default:
									}
								}
							}
						}
					}
				}
			}
		}
		// ============================================================================
		// PATTERN_SWEEP_3C (2026-06-01)
		// Reactive all-coin sweep for sub-cent ASK supply (YES_PRICE <= 0.03).
		// Uses ox-style spot/strike distance to determine winning side (>=30bp).
		// Fires at LIMIT 99c, dynamic-sized to $1 budget, capped $2/coin/day.
		// ============================================================================
		if w.intents != nil && delta >= 1 && price >= 0.001 && price <= 0.03 {
			swCoin := ""
			switch {
			case strings.HasPrefix(t.Ticker, "KXBTC15M"): swCoin = "BTC"
			case strings.HasPrefix(t.Ticker, "KXETH15M"): swCoin = "ETH"
			case strings.HasPrefix(t.Ticker, "KXSOL15M"): swCoin = "SOL"
			case strings.HasPrefix(t.Ticker, "KXHYPE15M"): swCoin = "HYPE"
			case strings.HasPrefix(t.Ticker, "KXDOGE15M"): swCoin = "DOGE"
			case strings.HasPrefix(t.Ticker, "KXXRP15M"): swCoin = "XRP"
			case strings.HasPrefix(t.Ticker, "KXBNB15M"): swCoin = "BNB"
			}
			if swCoin != "" && globalMarketState != nil {
				if snap, ok := globalMarketState.Get(t.Ticker); ok {
					nowSw := time.Now()
					swSl := int(snap.CloseUTC.Sub(nowSw).Seconds())
					if swSl >= 5 && swSl <= 300 {
						var spot float64
						_ = w.k.db.QueryRow(`SELECT usd FROM coin_spot WHERE coin=? ORDER BY ts DESC LIMIT 1`, swCoin).Scan(&spot)
						strike := snap.CoinPrice
						if spot > 0 && strike > 0 {
							distBp := (spot - strike) / strike * 10000.0
							swSide := ""
							var swAsk float64
							if distBp >= 30 {
								swSide = "yes"
								swAsk = snap.YesAsk
							} else if distBp <= -30 {
								swSide = "no"
								swAsk = 1.0 - snap.YesBid
							}
							if swSide != "" {
								swKey := fmt.Sprintf("%s|sweep_3c_%s", t.Ticker, swSide)
								w.legMu.Lock()
								swDone := w.legFired[swKey]
								w.legMu.Unlock()
								if !swDone {
									today := nowSw.UTC().Add(-5 * time.Hour).Format("2006-01-02")
									w.sweepBudgetMu.Lock()
									if w.sweepBudgetDay != today {
										w.sweepBudgetSpent = map[string]float64{}
										w.sweepBudgetDay = today
									}
									swSpent := w.sweepBudgetSpent[swCoin]
									w.sweepBudgetMu.Unlock()
									if swSpent < 2.00 {
										// LIMIT 25c sweep — fits 4 contracts in $1 budget at worst case
										swContracts := 1
										if swAsk > 0 && swAsk < 0.25 {
											swContracts = int(1.00 / swAsk)
											if swContracts > 4 { swContracts = 4 }  // cap at LIMIT budget
											if swContracts < 1 { swContracts = 1 }
										} else {
											swContracts = 4  // observedAsk above 25c, max sizing at LIMIT
										}
										swCost := float64(swContracts) * 0.25
										if swSpent + swCost > 2.00 {
											remaining := 2.00 - swSpent
											swContracts = int(remaining / 0.25)
											if swContracts < 1 { swContracts = 1 }
											swCost = float64(swContracts) * 0.25
										}
										swIntent := shared.OrderIntent{
											Strategy:     fmt.Sprintf("pattern_sweep_3c.%s.%s", strings.ToLower(swCoin), swSide),
											Coin:         swCoin,
											Ticker:       t.Ticker,
											Side:         swSide,
											LimitCents:   25,
											LimitDollars: 0,
											Contracts:    swContracts,
											Mode:         "ioc",
											Reason:       fmt.Sprintf("sweep_3c price=%.4f dist_bp=%.1f sl=%ds yb=%.4f ask=%.4f size=%d", price, distBp, swSl, snap.YesBid, swAsk, swContracts),
											Live:         true,
											CreatedAt:    nowSw,
										}
										select {
										case w.intents <- swIntent:
											w.legMu.Lock(); w.legFired[swKey] = true; w.legMu.Unlock()
											w.sweepBudgetMu.Lock()
											w.sweepBudgetSpent[swCoin] += swCost
											w.sweepBudgetMu.Unlock()
											shared.Info("pattern_sweep_3c", "fire", map[string]any{
												"coin": swCoin, "side": swSide, "sl": swSl, "price": price,
												"dist_bp": distBp, "yb": snap.YesBid, "ask": swAsk,
												"contracts": swContracts, "day_spent": swSpent + swCost,
											})
										default:
										}
									}
								}
							}
						}
					}
				}
			}
		}

		// === INLINE TRIGGER: pattern_inline_subcent_ask ===
		// 2026-05-31: Reacts within microseconds of the WS orderbook_delta frame.
		// Sub-cent ASK ADD on the WINNING side of a BTC/ETH/SOL market in the
		// final 60s, with spot/strike confirming ≥10bp edge → IOC BUY @ LIMIT 5¢ x1.
		//
		// Why inline: lifespan analysis of ox's 617 sub-cent fills shows median
		// 6.8s ADD→consume; the 1Hz state-poller misses many fires because it
		// reacts too slowly. Inline reaction beats polling latency and gives us a
		// shot at the same supply ox is sweeping.
		if w.intents != nil && delta >= 1 && price >= 0.001 && price <= 0.05 {
			coin := ""
			switch {
			case strings.HasPrefix(t.Ticker, "KXBTC15M"):
				coin = "BTC"
			case strings.HasPrefix(t.Ticker, "KXETH15M"):
				coin = "ETH"
			case strings.HasPrefix(t.Ticker, "KXSOL15M"):
				coin = "SOL"
			case strings.HasPrefix(t.Ticker, "KXHYPE15M"):
				coin = "HYPE"
			case strings.HasPrefix(t.Ticker, "KXDOGE15M"):
				coin = "DOGE"
			case strings.HasPrefix(t.Ticker, "KXXRP15M"):
				coin = "XRP"
			case strings.HasPrefix(t.Ticker, "KXBNB15M"):
				coin = "BNB"
			}
			if coin != "" && globalMarketState != nil {
				now := time.Now()
				snap, ok := globalMarketState.Get(t.Ticker)
				if ok {
					sl := int(snap.CloseUTC.Sub(now).Seconds())
					strike := snap.CoinPrice // collector stores floor_strike here
					if sl >= 1 && sl <= 120 && strike > 0 {
						var spot float64
						_ = w.k.db.QueryRow(`SELECT usd FROM coin_spot WHERE coin=? ORDER BY ts DESC LIMIT 1`, coin).Scan(&spot)
						if spot > 0 {
							var buyside string
							var edgeBp float64
							var tier string
							// Tiered gate (2026-05-31): cheaper price = looser yb confirmation.
							// Empirically: 81% of ox sub-cent NO ADDs are at yb<=0.10, but 19%
							// happen in mid-regime yb 0.10-0.50 (anomaly harvesting before yb
							// confirms). Tier by price so deep anomalies still fire.
							//   Tier A: price<=0.01 + yb<=0.45 (or yes>=0.55) + sl<=60
							//   Tier B: price<=0.03 + yb<=0.20 (or yes>=0.80) + sl<=90
							//   Tier C: price<=0.05 + yb<=0.10 (or yes>=0.90) + sl<=120
							// 2026-05-31 BOTH-SIDES (regime decides direction): cheap supply
							// can appear on either side; matching engine handles cross-side.
							// NO winning → BUY NO on any sub-cent ADD.
							// YES winning → BUY YES on any sub-cent ADD.
							// Look up per-coin tier thresholds (fall back to old loose defaults if coin not configured)
							coinCfg, coinCfgOK := coinEngines[coin]
							noMaxA, noMaxB, noMaxC := 0.45, 0.20, 0.10
							yesMinA, yesMinB, yesMinC := 0.55, 0.80, 0.90
							if coinCfgOK {
								if coinCfg.TierA_NoMax > 0 { noMaxA = coinCfg.TierA_NoMax }
								if coinCfg.TierB_NoMax > 0 { noMaxB = coinCfg.TierB_NoMax }
								if coinCfg.TierC_NoMax > 0 { noMaxC = coinCfg.TierC_NoMax }
								if coinCfg.TierA_YesMin > 0 { yesMinA = coinCfg.TierA_YesMin }
								if coinCfg.TierB_YesMin > 0 { yesMinB = coinCfg.TierB_YesMin }
								if coinCfg.TierC_YesMin > 0 { yesMinC = coinCfg.TierC_YesMin }
							}
							if (strike-spot) >= 0 && snap.YesBid <= noMaxA {
								edgeBp = (strike - spot) / strike * 10000
								switch {
								case price <= 0.01 && snap.YesBid <= noMaxA && sl <= 60:
									buyside = "no"; tier = "A"
								case price <= 0.03 && snap.YesBid <= noMaxB && sl <= 90:
									buyside = "no"; tier = "B"
								case price <= 0.05 && snap.YesBid <= noMaxC && sl <= 120:
									buyside = "no"; tier = "C"
								}
							}
							if coinCfgOK && coinCfg.Enabled && coinCfg.Bidirectional && buyside == "" && (spot-strike) >= 0 && snap.YesBid >= yesMinA {
								edgeBp = (spot - strike) / strike * 10000
								switch {
								case price <= 0.01 && snap.YesBid >= yesMinA && sl <= 60:
									buyside = "yes"; tier = "A"
								case price <= 0.03 && snap.YesBid >= yesMinB && sl <= 90:
									buyside = "yes"; tier = "B"
								case price <= 0.05 && snap.YesBid >= yesMinC && sl <= 120:
									buyside = "yes"; tier = "C"
								}
							}
							if buyside != "" {
								key := coin + "|" + buyside
								w.cdMu.Lock()
								last := w.lastFire[key]
								nowMs := now.UnixMilli()
								if nowMs-last >= 5000 {
									w.lastFire[key] = nowMs
									w.cdMu.Unlock()
									reason := fmt.Sprintf("inline_subcent tier=%s price=%.4f delta=%.0f sl=%ds yb=%.4f edge_bp=%.1f", tier, price, delta, sl, snap.YesBid, edgeBp)
									// BTC PER-COIN ENGINE (2026-05-31): 3-leg config — taker + maker_short + maker_long
									// ETH/SOL: 2-leg dual (taker + maker_short)
									// Each leg fires 1 contract (conservative start)
									sz := 1

									// YES side uses LIMIT 99c (pattern_l zone), NO side uses LIMIT 5c (sub-cent)
									takerLC := 5
									makerShortLC := 1
									if buyside == "yes" {
										takerLC = 99
										makerShortLC = 99
									}
									takerIntent := shared.OrderIntent{
										Strategy:     "pattern_inline_subcent_ask." + tier + ".taker_" + buyside,
										Coin:         coin,
										Ticker:       t.Ticker,
										Side:         buyside,
										LimitCents:   takerLC,
										LimitDollars: 0,
										Contracts:    sz,
										Mode:         "taker_ioc",  // 5s TTL
										Reason:       reason + " leg=taker",
										Live:         true,
										CreatedAt:    now,
									}
									makerShortIntent := shared.OrderIntent{
										Strategy:     "pattern_inline_subcent_ask." + tier + ".maker_short_" + buyside,
										Coin:         coin,
										Ticker:       t.Ticker,
										Side:         buyside,
										LimitCents:   makerShortLC,
										LimitDollars: 0,
										Contracts:    sz,
										Mode:         "ioc",         // 60s TTL
										Reason:       reason + " leg=maker_short",
										Live:         true,
										CreatedAt:    now,
									}
									takerKey := t.Ticker + "|taker_" + buyside
									shortKey := t.Ticker + "|maker_short_" + buyside
									w.legMu.Lock()
									takerDone := w.legFired[takerKey]
									shortDone := w.legFired[shortKey]
									w.legMu.Unlock()
									if !takerDone {
										select {
										case w.intents <- takerIntent:
											w.legMu.Lock(); w.legFired[takerKey] = true; w.legMu.Unlock()
										default:
										}
									}
									if !shortDone {
										select {
										case w.intents <- makerShortIntent:
											w.legMu.Lock(); w.legFired[shortKey] = true; w.legMu.Unlock()
										default:
										}
									}

									// 2026-06-01: third leg — per-coin via coinEngines[coin].MakerLong.
									// 2026-06-02 (BTC NO maker_long fix per panel):
									//   was firing 1c NO bids when yb=0.10-0.33 (contrarian).
									//   0% WR over 5 fires. Restructure: only fire NO maker_long
									//   when NO actually favored (yb<=0.05), LIMIT 1c->5c.
									skipMakerLong := false
									if coin == "BTC" && buyside == "no" && snap.YesBid > 0.05 {
										skipMakerLong = true
									}
									if coinCfgOK && coinCfg.Enabled && coinCfg.MakerLong && !skipMakerLong {
										makerLongLC := 1
										if buyside == "yes" {
											makerLongLC = 99
										}
										if coin == "BTC" && buyside == "no" {
											makerLongLC = 5
										}
										makerLongIntent := shared.OrderIntent{
											Strategy:     fmt.Sprintf("pattern_coin_%s.%s.maker_long_%s", strings.ToLower(coin), tier, buyside),
											Coin:         coin,
											Ticker:       t.Ticker,
											Side:         buyside,
											LimitCents:   makerLongLC,
											LimitDollars: 0,
											Contracts:    sz,
											Mode:         "maker_rest",  // NO expiration_ts — sits until close
											Reason:       reason + " leg=maker_long",
											Live:         true,
											CreatedAt:    now,
										}
										longKey := t.Ticker + "|maker_long_" + buyside
										w.legMu.Lock()
										longDone := w.legFired[longKey]
										w.legMu.Unlock()
										if !longDone {
											select {
											case w.intents <- makerLongIntent:
												w.legMu.Lock(); w.legFired[longKey] = true; w.legMu.Unlock()
											default:
											}
										}
									}

									shared.Info("pattern_inline_subcent_ask", "fire_multi", map[string]any{
										"ticker": t.Ticker, "side": buyside, "tier": tier, "price": price,
										"delta": delta, "sl": sl, "yb": snap.YesBid, "edge_bp": edgeBp,
										"size": sz, "legs": map[bool]int{true: 3, false: 2}[coinCfgOK && coinCfg.MakerLong],
									})
								} else {
									w.cdMu.Unlock()
								}
							}
						}
					}
				}
			}
		}
	case "trade":
		var t struct {
			Ticker      string `json:"market_ticker"`
			TradeID     string `json:"trade_id"`
			TakerSide   string `json:"taker_side"`
			CountFp     string `json:"count_fp"`
			YesPriceDol string `json:"yes_price_dollars"`
			CreatedTime string `json:"created_time"`
			Timestamp   int64  `json:"ts"`
		}
		if err := json.Unmarshal(env.Msg, &t); err != nil {
			return
		}
		count, _ := strconv.ParseFloat(t.CountFp, 64)
		yesPx, _ := strconv.ParseFloat(t.YesPriceDol, 64)
		nowUs := time.Now().UnixMicro()
		if w.k.db != nil && t.TradeID != "" {
			_, _ = w.k.db.Exec(`INSERT OR IGNORE INTO ws_trades
				(trade_id, ticker, taker_side, count, yes_price_dollars, ts_us, created_time, ingest_ts_us)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				t.TradeID, t.Ticker, t.TakerSide, count, yesPx, t.Timestamp, t.CreatedTime, nowUs)
		}
		// ws_trade log removed 2026-05-25 — too chatty. Full firehose still in ws_trades table.
		_ = count
		_ = yesPx
	case "fill":
		// Private channel fill event — fires when one of OUR orders gets a fill.
		// Real-time replacement for /portfolio/orders/{id} polling.
		// Try both Kalshi naming conventions: int cents (count, yes_price)
		// AND string-float (count_fp, yes_price_dollars) like the trade channel.
		var f struct {
			TradeID    string  `json:"trade_id"`
			OrderID    string  `json:"order_id"`
			Ticker     string  `json:"market_ticker"`
			Side       string  `json:"side"`
			Action     string  `json:"action"`
			Count      int     `json:"count"`
			CountFp    string  `json:"count_fp"`
			YesPrice   int     `json:"yes_price"`
			NoPrice    int     `json:"no_price"`
			YesPriceDol string `json:"yes_price_dollars"`
			NoPriceDol string  `json:"no_price_dollars"`
			IsTaker    bool    `json:"is_taker"`
			Ts         int64   `json:"ts"`
		}
		if err := json.Unmarshal(env.Msg, &f); err != nil {
			shared.Warn("ws", "fill parse err", map[string]any{"raw": string(env.Msg)[:min(len(string(env.Msg)),400)]})
			return
		}
		// Log first raw fill once for field-name confirmation
		if !w.firstFillLogged.Load() {
			w.firstFillLogged.Store(true)
			shared.Info("ws_raw_fill", "DIAGNOSTIC", map[string]any{"raw": string(env.Msg)})
		}
		// Reconcile fields — use whichever set has non-zero values
		if f.Count == 0 && f.CountFp != "" {
			if cf, err := strconv.ParseFloat(f.CountFp, 64); err == nil {
				f.Count = int(cf)
			}
		}
		if f.YesPrice == 0 && f.YesPriceDol != "" {
			if yp, err := strconv.ParseFloat(f.YesPriceDol, 64); err == nil {
				f.YesPrice = int(yp * 100)
			}
		}
		if f.NoPrice == 0 && f.NoPriceDol != "" {
			if np, err := strconv.ParseFloat(f.NoPriceDol, 64); err == nil {
				f.NoPrice = int(np * 100)
			}
		}
		nowUs := time.Now().UnixMicro()
		if w.k.db != nil && f.TradeID != "" {
			// Persist fill audit (separate table)
			_, _ = w.k.db.Exec(`INSERT OR IGNORE INTO ws_fills
				(trade_id, order_id, ticker, side, action, count, yes_price, no_price, is_taker, ts, ingest_ts_us)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				f.TradeID, f.OrderID, f.Ticker, f.Side, f.Action, f.Count, f.YesPrice, f.NoPrice, f.IsTaker, f.Ts, nowUs)

			// Update the matching order row in real-time (additive for partials)
			// fp stored in side-native price (NO_PRICE for no buys, YES_PRICE for yes buys)
			var fillPrice float64
			if f.Side == "yes" {
				fillPrice = float64(f.YesPrice) / 100.0
			} else {
				fillPrice = float64(f.NoPrice) / 100.0
			}
			_, _ = w.k.db.Exec(`UPDATE orders SET
				ts_filled = COALESCE(ts_filled, ?),
				count_filled = COALESCE(count_filled, 0) + ?,
				avg_fill_price = CASE
					WHEN COALESCE(count_filled, 0) = 0 THEN ?
					ELSE (COALESCE(avg_fill_price, 0) * COALESCE(count_filled, 0) + ? * ?) / (COALESCE(count_filled, 0) + ?)
				END,
				status = CASE
					WHEN COALESCE(count_filled, 0) + ? >= count_requested THEN 'filled'
					ELSE COALESCE(status, 'placed')
				END
				WHERE live_order_id = ?`,
				f.Ts, f.Count, fillPrice, fillPrice, float64(f.Count), float64(f.Count), f.Count, f.OrderID)
		}
		shared.Info("ws", "FILL", map[string]any{
			"oid": f.OrderID, "trade": f.TradeID, "ticker": f.Ticker,
			"side": f.Side, "action": f.Action, "count": f.Count,
			"yes_px": f.YesPrice, "no_px": f.NoPrice, "taker": f.IsTaker,
		})
	}
}
