package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"
)

// /regimes — port of v2 pages_regimes.go (638 lines) adapted to v3 schema.
// Reuses Chart.js + chartjs-chart-financial; data path:
//   - regime line:  kalshi_ticks closing-yes_bid mid per (coin, close_utc), last N windows
//   - candles:      OHLC of underlying coin_spot.usd bucketed into [close-15m, close)
//   - strategies:   per-coin weights from ~/ar_candle/best_<COIN>.json (v2 file)
//
// JS body is kept verbatim from v2 so click-tooltip / features / per-strategy
// prediction track-record / next-candle forecast all behave the same.

var regimeCoins = []string{"BTC", "ETH", "SOL", "XRP", "DOGE", "BNB", "HYPE"}

var regimeCoinColors = map[string]string{
	"BTC":  "#f7931a",
	"ETH":  "#8a9fff",
	"SOL":  "#14f195",
	"XRP":  "#00aae4",
	"DOGE": "#c2a633",
	"BNB":  "#f3ba2f",
	"HYPE": "#9eecc8",
}

type regimePoint struct {
	X int64   `json:"x"` // ms epoch
	Y float64 `json:"y"`
}
type regimeSeries struct {
	Label       string        `json:"label"`
	BorderColor string        `json:"borderColor"`
	Data        []regimePoint `json:"data"`
	Tension     float64       `json:"tension"`
}
type regimeCandle struct {
	X int64   `json:"x"`
	O float64 `json:"o"`
	H float64 `json:"h"`
	L float64 `json:"l"`
	C float64 `json:"c"`
}

func (s *Server) handleRegimes(w http.ResponseWriter, r *http.Request) {
	const N = 60 // windows per coin

	// ---- 1. Regime line: closing yes_bid mid per window per coin ----
	var seriesList []regimeSeries
	for _, coin := range regimeCoins {
		rows, err := s.db.Query(`
			WITH last_per_window AS (
				SELECT close_utc, yes_bid, yes_ask,
				       ROW_NUMBER() OVER (PARTITION BY close_utc ORDER BY ts DESC) AS rn
				FROM kalshi_ticks
				WHERE coin = ?
			)
			SELECT close_utc, yes_bid, yes_ask
			FROM last_per_window
			WHERE rn = 1
			ORDER BY close_utc DESC
			LIMIT ?`, coin, N)
		if err != nil {
			continue
		}
		var pts []regimePoint
		for rows.Next() {
			var wts int64
			var yb, ya float64
			_ = rows.Scan(&wts, &yb, &ya)
			mid := (yb + ya) / 2
			y := mid
			if mid >= 0.95 {
				y = 1
			} else if mid <= 0.05 {
				y = 0
			}
			pts = append(pts, regimePoint{X: wts * 1000, Y: y})
		}
		rows.Close()
		// Chronological ascending
		for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
			pts[i], pts[j] = pts[j], pts[i]
		}
		col := regimeCoinColors[coin]
		if col == "" {
			col = "#e6edf3"
		}
		seriesList = append(seriesList, regimeSeries{
			Label: coin, BorderColor: col, Data: pts, Tension: 0.1,
		})
	}

	// ---- 2. Candles: OHLC of coin_spot bucketed by close_utc window ----
	// For each of the last N kalshi windows we know about, take all spot ticks
	// in [close_utc - 900, close_utc) and aggregate.
	candleData := map[string][]regimeCandle{}
	for _, coin := range regimeCoins {
		// Window list (close_utc values) — last N per coin
		wrows, err := s.db.Query(`
			SELECT DISTINCT (((ts/900)*900)+900) AS close_utc FROM coin_spot
			WHERE coin=? AND usd > 0 ORDER BY close_utc DESC LIMIT ?`, coin, N)
		if err != nil {
			continue
		}
		var windows []int64
		for wrows.Next() {
			var x int64
			_ = wrows.Scan(&x)
			windows = append(windows, x)
		}
		wrows.Close()
		// Reverse to chronological
		for i, j := 0, len(windows)-1; i < j; i, j = i+1, j-1 {
			windows[i], windows[j] = windows[j], windows[i]
		}
		var cs []regimeCandle
		for _, closeUTC := range windows {
			openUTC := closeUTC - 900 // 15 minutes
			row := s.db.QueryRow(`
				SELECT
				  (SELECT usd FROM coin_spot WHERE coin=? AND ts>=? AND ts<? ORDER BY ts ASC  LIMIT 1) AS o,
				  (SELECT MAX(usd) FROM coin_spot WHERE coin=? AND ts>=? AND ts<?) AS h,
				  (SELECT MIN(usd) FROM coin_spot WHERE coin=? AND ts>=? AND ts<?) AS l,
				  (SELECT usd FROM coin_spot WHERE coin=? AND ts>=? AND ts<? ORDER BY ts DESC LIMIT 1) AS c`,
				coin, openUTC, closeUTC,
				coin, openUTC, closeUTC,
				coin, openUTC, closeUTC,
				coin, openUTC, closeUTC)
			var o, h, l, c *float64
			if err := row.Scan(&o, &h, &l, &c); err != nil {
				continue
			}
			if o == nil || h == nil || l == nil || c == nil || *h <= 0 || *l <= 0 {
				continue
			}
			cs = append(cs, regimeCandle{X: closeUTC * 1000, O: *o, H: *h, L: *l, C: *c})
		}
		candleData[coin] = cs
	}

	// ---- 3. Per-coin strategy weights from ar_candle/best_<COIN>.json ----
	strategies := map[string]map[string]any{}
	for _, coin := range regimeCoins {
		path := fmt.Sprintf("/home/sean/ar_candle/best_%s.json", coin)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var x map[string]any
		if err := json.Unmarshal(data, &x); err == nil {
			strategies[coin] = x
		}
	}

	dataJSON, _ := json.Marshal(seriesList)
	candleJSON, _ := json.Marshal(candleData)
	strategiesJSON, _ := json.Marshal(strategies)

	now := time.Now().Format("2006-01-02 15:04:05 MST")

	html := pageStart("Regimes", "/regimes") + fmt.Sprintf(`
<div class="page-header">Regime Travel <span style="color:#8b949e;font-size:13px;font-weight:normal">— closing yes_bid mid per window, last %d windows</span></div>
<div style="color:#8b949e;font-size:12px;margin-bottom:12px">%s. Each coin's line is the settled yes_bid at window close — 1.0 = YES won, 0.0 = NO won.</div>

<div style="background:#0d1117;border:1px solid #30363d;border-radius:8px;padding:12px;margin-bottom:18px">
  <canvas id="regimeChart" style="height:420px"></canvas>
</div>

<div style="background:#161b22;border:1px solid #30363d;border-radius:8px;padding:12px;font-size:13px">
  <strong>Read:</strong> Cluster of all-coin lines at 1.0 = YES regime (bull cluster). All at 0.0 = NO regime (bear cluster). Mixed lines = uncorrelated.
  Watch for stretches where lines stay together — that's the cluster pattern that wipes out direction-locked strategies.
</div>

<h2 style="margin-top:24px">Coin Price Candles <span style="color:#8b949e;font-size:13px;font-weight:normal">— underlying USD price OHLC per 15-min window, last %d</span></h2>
<div style="background:#0d1117;border:1px solid #30363d;border-radius:8px;padding:12px;margin-bottom:18px">
  <div style="margin-bottom:10px">
    <label style="color:#8b949e;font-size:13px;margin-right:8px">Coin:</label>
    <select id="candleCoin" style="background:#21262d;color:#e6edf3;border:1px solid #30363d;border-radius:4px;padding:4px 8px">
      <option value="BTC" selected>BTC</option>
      <option value="ETH">ETH</option>
      <option value="SOL">SOL</option>
      <option value="XRP">XRP</option>
      <option value="DOGE">DOGE</option>
      <option value="BNB">BNB</option>
      <option value="HYPE">HYPE</option>
    </select>
    <span style="color:#8b949e;font-size:12px;margin-left:14px">Click a candle to pin its forecast / track-record tooltip.</span>
  </div>
  <div id="predPanel" style="margin:8px 0 12px 0;padding:10px 14px;background:#0d1117;border:1px solid #30363d;border-radius:6px;font-family:ui-monospace,monospace;font-size:12px;line-height:1.6"></div>
  <canvas id="candleChart"></canvas>
</div>

<div style="background:#161b22;border:1px solid #30363d;border-radius:8px;padding:12px;font-size:13px">
  <strong>Read candles:</strong> Standard OHLC of the underlying coin price (BTC/ETH/etc in USD) within each 15-min window. Green = close &gt; open (price up = YES wins on Kalshi). Red = close &lt; open (price down = NO wins). Wicks = within-window high/low. Long wicks = volatile minute. Click a candle for forecast features, prediction track record, and next-candle prediction (uses per-coin <code>~/ar_candle/best_&lt;COIN&gt;.json</code> weights when present, otherwise 5-bar majority baseline).
</div>

<script src="https://cdn.jsdelivr.net/npm/chart.js@4.4.0/dist/chart.umd.min.js"></script>
<script src="https://cdn.jsdelivr.net/npm/chartjs-adapter-date-fns@3.0.0/dist/chartjs-adapter-date-fns.bundle.min.js"></script>
<script src="https://cdn.jsdelivr.net/npm/chartjs-chart-financial@0.2.1/dist/chartjs-chart-financial.min.js"></script>
<script>
window.addEventListener('load', function(){
(function(){
  var data = %s;
  var datasets = data.map(function(s){
    return {
      label: s.label,
      data: s.data,
      borderColor: s.borderColor,
      backgroundColor: s.borderColor + "22",
      tension: s.tension,
      pointRadius: 1.5,
      pointHoverRadius: 5,
      borderWidth: 1.5,
      stepped: false,
    };
  });
  var ctx = document.getElementById('regimeChart').getContext('2d');
  new Chart(ctx, {
    type: 'line',
    data: { datasets: datasets },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      interaction: { mode: 'nearest', axis: 'x', intersect: false },
      plugins: {
        legend: { labels: { color: '#e6edf3', font: { size: 11 } } },
        tooltip: {
          callbacks: {
            title: function(items){
              var d = new Date(items[0].parsed.x);
              return d.toLocaleString();
            },
            label: function(item){
              var v = item.parsed.y;
              var lbl = item.dataset.label + ': ';
              if (v >= 0.95) lbl += 'YES (' + v.toFixed(2) + ')';
              else if (v <= 0.05) lbl += 'NO (' + v.toFixed(2) + ')';
              else lbl += v.toFixed(3);
              return lbl;
            }
          }
        }
      },
      scales: {
        x: {
          type: 'time',
          time: { unit: 'hour', displayFormats: { hour: 'HH:mm' } },
          ticks: { color: '#8b949e', font: { size: 10 } },
          grid: { color: '#21262d' }
        },
        y: {
          min: -0.05, max: 1.05,
          ticks: {
            color: '#8b949e',
            font: { size: 10 },
            callback: function(v){
              if (v === 0) return 'NO';
              if (v === 1) return 'YES';
              if (v === 0.5) return '0.5';
              return '';
            }
          },
          grid: { color: '#21262d' }
        }
      }
    }
  });
})();
});
</script>

<script>
window.addEventListener('load', function(){
(function(){
  var candleData = %s;
  var candleStrategies = %s;
  var candleChart = null;

  function escapeHtmlText(s) {
    return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;');
  }

  // Chart.js plugin: draws prediction markers above each prediction-eligible candle.
// Reuses the same predictAt() logic defined inside renderCandle's callbacks via a
// closure-free duplicate that takes coin + ds + strategies explicitly.
function _predictAtStandalone(coin, ds, strategies, idx) {
  if (idx < 5) return null;
  var prev5 = ds.slice(idx-5, idx);
  var n = prev5.length, last = prev5[n-1];
  var lastBody = last.c - last.o;
  var ups = 0, bodySum = 0, rangeSum = 0;
  for (var k = 0; k < n; k++) {
    if (prev5[k].c > prev5[k].o) ups++;
    bodySum += prev5[k].c - prev5[k].o;
    rangeSum += Math.max(prev5[k].h - prev5[k].l, 1e-9);
  }
  var meanRange = rangeSum / n;
  var last3 = prev5.slice(Math.max(0, n-3));
  var last3Body = last3.reduce(function(a,b){ return a + (b.c - b.o); }, 0);
  var feats = {
    majority_up: ups*2 > n ? 1.0 : 0.0,
    last_up: lastBody > 0 ? 1.0 : 0.0,
    last_body_signed: lastBody > 0 ? 1.0 : (lastBody < 0 ? -1.0 : 0.0),
    trend_3bar_up: last3Body > 0 ? 1.0 : 0.0,
    trend_5bar_signed: bodySum > 0 ? 1.0 : (bodySum < 0 ? -1.0 : 0.0),
    range_expanding: 0.0,
    mean_range_pct: meanRange / Math.max(last.c, 1e-9),
    last_range_pct: Math.max(last.h - last.l, 1e-9) / Math.max(last.c, 1e-9),
    ups_fraction: ups / n,
    near_swing_high: 0.0, near_swing_low: 0.0,
    near_window_high: 0.0, near_window_low: 0.0,
    pct_above_strike_proxy: prev5[0] ? (last.c > prev5[0].o ? 1.0 : 0.0) : 0.0
  };
  // basket
  var coins = ['BTC','ETH','SOL','XRP','DOGE','BNB','HYPE'];
  var bup=0, bdn=0, btot=0;
  for (var ci=0; ci<coins.length; ci++) {
    var oc = coins[ci]; if (oc===coin) continue;
    var od = candleData[oc]; if (!od || idx>=od.length) continue;
    var ob = od[idx]; if (!ob) continue;
    var body = ob.c - ob.o; if (Math.abs(body)<1e-9) continue;
    btot++; if (body>0) bup++; else bdn++;
  }
  if (btot>0) {
    feats.basket_aligned_up = bup/btot;
    feats.basket_aligned_down = bdn/btot;
    feats.basket_alignment_signed = (bup-bdn)/btot;
  } else {
    feats.basket_aligned_up = 0.5; feats.basket_aligned_down = 0.5; feats.basket_alignment_signed = 0.0;
  }
  var strat = strategies && strategies[coin];
  var callDir;
  if (strat && strat.weights) {
    var score = 0;
    for (var f in strat.weights) score += (strat.weights[f] || 0) * (feats[f] || 0);
    var thUp = strat.threshold_up || 0.55;
    var thDn = strat.threshold_down || 0.45;
    callDir = score >= thUp ? 'UP' : (score <= thDn ? 'DOWN' : 'NEUTRAL');
  } else {
    var u5 = prev5.filter(function(b){ return b.c > b.o; }).length;
    callDir = u5 >= 3 ? 'UP' : 'DOWN';
  }
  return { callDir: callDir };
}

var predArrowsPlugin = {
  id: 'predArrows',
  afterDatasetsDraw: function(chart) {
    var coin = chart.$activeCoin;
    if (!coin) return;
    var ds = candleData[coin] || [];
    if (!ds.length) return;
    var meta = chart.getDatasetMeta(0);
    if (!meta || !meta.data) return;
    var ctx = chart.ctx;
    ctx.save();
    ctx.font = 'bold 11px ui-monospace, monospace';
    ctx.textAlign = 'center';
    ctx.textBaseline = 'bottom';
    for (var i = 0; i < ds.length; i++) {
      var pred = _predictAtStandalone(coin, ds, candleStrategies, i);
      if (!pred) continue;
      var bar = meta.data[i]; if (!bar) continue;
      // Actual outcome to color the marker
      var actual = ds[i].c > ds[i].o ? 'UP' : (ds[i].c < ds[i].o ? 'DOWN' : 'FLAT');
      var hit = actual !== 'FLAT' && pred.callDir === actual;
      var miss = actual !== 'FLAT' && pred.callDir !== actual && pred.callDir !== 'NEUTRAL';
      var color = pred.callDir === 'UP' ? '#3fb950' : (pred.callDir === 'DOWN' ? '#f85149' : '#d29922');
      var alpha = miss ? 0.45 : (hit ? 1.0 : 0.85);
      ctx.globalAlpha = alpha;
      ctx.fillStyle = color;
      var arrow = pred.callDir === 'UP' ? '▲' : (pred.callDir === 'DOWN' ? '▼' : '─');
      // Position 3px above the high wick
      var yHi = chart.scales.y.getPixelForValue(ds[i].h);
      ctx.fillText(arrow, bar.x, yHi - 3);
      // Tiny outcome dot under the arrow
      if (actual !== 'FLAT') {
        ctx.globalAlpha = 1.0;
        ctx.fillStyle = hit ? '#3fb950' : '#f85149';
        ctx.beginPath();
        ctx.arc(bar.x, yHi - 16, 2, 0, Math.PI*2);
        ctx.fill();
      }
    }
    ctx.restore();
  }
};

function renderPredPanel(coin) {
    var ds = candleData[coin] || [];
    var el = document.getElementById('predPanel');
    if (!ds.length) { el.innerHTML = '<span style="color:#8b949e">no candle data for '+coin+'</span>'; return; }
    var fmt = function(v) {
      if (v >= 10000) return '$' + Math.round(v).toLocaleString();
      if (v >= 100)   return '$' + v.toFixed(0);
      if (v >= 1)     return '$' + v.toFixed(2);
      return '$' + v.toFixed(4);
    };

    function computeCandleFeatures(history) {
      if (!history || history.length === 0) return {};
      var n = history.length, last = history[n-1];
      var lastBody = last.c - last.o;
      var ups = 0, bodySum = 0, rangeSum = 0;
      for (var k = 0; k < n; k++) {
        if (history[k].c > history[k].o) ups++;
        bodySum += history[k].c - history[k].o;
        rangeSum += Math.max(history[k].h - history[k].l, 1e-9);
      }
      var meanRange = rangeSum / n;
      var last3 = history.slice(Math.max(0, n-3));
      var last3Body = last3.reduce(function(a,b){ return a + (b.c - b.o); }, 0);
      return {
        majority_up: ups*2 > n ? 1.0 : 0.0,
        last_up: lastBody > 0 ? 1.0 : 0.0,
        last_body_signed: lastBody > 0 ? 1.0 : (lastBody < 0 ? -1.0 : 0.0),
        trend_3bar_up: last3Body > 0 ? 1.0 : 0.0,
        trend_5bar_signed: bodySum > 0 ? 1.0 : (bodySum < 0 ? -1.0 : 0.0),
        range_expanding: 0.0,
        mean_range_pct: meanRange / Math.max(last.c, 1e-9),
        last_range_pct: Math.max(last.h - last.l, 1e-9) / Math.max(last.c, 1e-9),
        ups_fraction: ups / n,
        near_swing_high: 0.0, near_swing_low: 0.0,
        near_window_high: 0.0, near_window_low: 0.0,
        pct_above_strike_proxy: history[0] ? (last.c > history[0].o ? 1.0 : 0.0) : 0.0
      };
    }

    function basketAlignmentAt(coinName, idx) {
      var coins = ['BTC','ETH','SOL','XRP','DOGE','BNB','HYPE'];
      var ups = 0, downs = 0, total = 0;
      for (var ci = 0; ci < coins.length; ci++) {
        var oc = coins[ci]; if (oc === coinName) continue;
        var od = candleData[oc]; if (!od || idx >= od.length) continue;
        var ob = od[idx]; if (!ob) continue;
        var body = ob.c - ob.o;
        if (Math.abs(body) < 1e-9) continue;
        total++; if (body > 0) ups++; else downs++;
      }
      if (total === 0) return { basket_aligned_up: 0.5, basket_aligned_down: 0.5, basket_alignment_signed: 0.0 };
      return {
        basket_aligned_up: ups/total,
        basket_aligned_down: downs/total,
        basket_alignment_signed: (ups-downs)/total
      };
    }

    function predictAt(idx) {
      if (idx < 5) return null;
      var prev5 = ds.slice(idx-5, idx);
      var feats = computeCandleFeatures(prev5);
      var baf = basketAlignmentAt(coin, idx);
      for (var k in baf) feats[k] = baf[k];
      var strat = candleStrategies && candleStrategies[coin];
      var callDir, score;
      var predOpen = ds[idx-1].c;
      var ranges = prev5.map(function(b){ return (b.h - b.l) / Math.max(b.o, 1e-9); });
      var meanRange = ranges.reduce(function(a,b){return a+b;}, 0) / ranges.length;
      if (strat && strat.weights) {
        score = 0;
        for (var f in strat.weights) score += (strat.weights[f] || 0) * (feats[f] || 0);
        var thUp = strat.threshold_up || 0.55;
        var thDn = strat.threshold_down || 0.45;
        callDir = score >= thUp ? 'UP' : (score <= thDn ? 'DOWN' : 'NEUTRAL');
      } else {
        var ups = prev5.filter(function(b){ return b.c > b.o; }).length;
        callDir = ups >= 3 ? 'UP' : 'DOWN'; score = ups/5;
      }
      return {
        predOpen: predOpen, meanRange: meanRange, callDir: callDir, score: score,
        predHi: predOpen * (1 + meanRange/2),
        predLo: predOpen * (1 - meanRange/2),
        strategyName: (strat && strat.name) || 'baseline_5bar_majority'
      };
    }
    function actualDir(b) { return b.c > b.o ? 'UP' : (b.c < b.o ? 'DOWN' : 'FLAT'); }
    function arrow(d) { return d === 'UP' ? '▲' : (d === 'DOWN' ? '▼' : '─'); }
    function dcolor(d) { return d === 'UP' ? '#3fb950' : (d === 'DOWN' ? '#f85149' : '#8b949e'); }

    // Track record across all chart candles
    var hits = 0, total = 0, last5Hits = 0, last5Total = 0;
    for (var j = 5; j < ds.length; j++) {
      var pj = predictAt(j); if (!pj) continue;
      var aj = actualDir(ds[j]); if (aj === 'FLAT') continue;
      total++; if (pj.callDir === aj) hits++;
      if (j >= ds.length - 5) { last5Total++; if (pj.callDir === aj) last5Hits++; }
    }

    // Last candle's pre-prediction vs actual
    var lastIdx = ds.length - 1;
    var lastBar = ds[lastIdx];
    var lastPred = predictAt(lastIdx);
    var lastActual = actualDir(lastBar);

    // NEXT candle prediction (off the most recent bar)
    var nextPred = predictAt(ds.length);
    var nextOpen = lastBar ? lastBar.c : null;

    var stratName = (candleStrategies && candleStrategies[coin] && candleStrategies[coin].name) || 'baseline_5bar_majority';

    var html = '';
    html += '<div style="display:flex;gap:24px;flex-wrap:wrap;align-items:flex-start">';

    // Block 1: NEXT prediction (most prominent)
    if (nextPred && nextOpen != null) {
      var col = dcolor(nextPred.callDir);
      html += '<div style="flex:1;min-width:260px">'
        + '<div style="color:#8b949e;font-size:10px;text-transform:uppercase;letter-spacing:.5px;margin-bottom:4px">Next candle</div>'
        + '<div style="font-size:18px;font-weight:700;color:'+col+'">'+arrow(nextPred.callDir)+' '+nextPred.callDir+'</div>'
        + '<div style="color:#c9d1d9">open '+fmt(nextOpen)+' · band '+fmt(nextPred.predLo)+'..'+fmt(nextPred.predHi)+' (±'+(nextPred.meanRange*50).toFixed(2)+'%)</div>'
        + '<div style="color:#6e7681;font-size:10px;margin-top:2px">score '+(nextPred.score!=null?nextPred.score.toFixed(3):'-')+' · '+stratName+'</div>'
        + '</div>';
    } else {
      html += '<div style="flex:1;min-width:260px"><div style="color:#8b949e">need ≥5 prior candles for a prediction ('+ds.length+' so far)</div></div>';
    }

    // Block 2: last candle pred vs actual
    if (lastPred) {
      var matchSym = '';
      if (lastActual === 'FLAT') matchSym = '<span style="color:#8b949e">FLAT</span>';
      else if (lastPred.callDir === lastActual) matchSym = '<span style="color:#3fb950">✓ HIT</span>';
      else matchSym = '<span style="color:#f85149">✗ MISS</span>';
      html += '<div style="flex:1;min-width:260px">'
        + '<div style="color:#8b949e;font-size:10px;text-transform:uppercase;letter-spacing:.5px;margin-bottom:4px">Last candle</div>'
        + '<div>called <span style="color:'+dcolor(lastPred.callDir)+'">'+arrow(lastPred.callDir)+' '+lastPred.callDir+'</span> · actual <span style="color:'+dcolor(lastActual)+'">'+arrow(lastActual)+' '+lastActual+'</span> · '+matchSym+'</div>'
        + '<div style="color:#c9d1d9">O '+fmt(lastBar.o)+' → C '+fmt(lastBar.c)+'</div>'
        + '</div>';
    }

    // Block 3: track record
    if (total > 0) {
      var allWr = (100*hits/total).toFixed(0);
      var allCol = hits/total >= 0.6 ? '#3fb950' : (hits/total >= 0.4 ? '#d29922' : '#f85149');
      html += '<div style="flex:1;min-width:200px">'
        + '<div style="color:#8b949e;font-size:10px;text-transform:uppercase;letter-spacing:.5px;margin-bottom:4px">Track record</div>'
        + '<div>all: <span style="color:'+allCol+';font-weight:700">'+hits+'/'+total+'</span> = '+allWr+'%</div>';
      if (last5Total > 0) html += '<div>last 5: '+last5Hits+'/'+last5Total+'</div>';
      html += '</div>';
    }

    html += '</div>';
    el.innerHTML = html;
  }

  function renderCandle(coin) {
    if (candleChart) { candleChart.destroy(); }
    renderPredPanel(coin);
    var ctx = document.getElementById('candleChart').getContext('2d');
    var data = candleData[coin] || [];
    var fmt = function(v) {
      if (v >= 10000) return '$' + Math.round(v).toLocaleString();
      if (v >= 100)   return '$' + v.toFixed(0);
      if (v >= 1)     return '$' + v.toFixed(2);
      return '$' + v.toFixed(4);
    };
    candleChart = new Chart(ctx, {
      plugins: [predArrowsPlugin],
      type: 'candlestick',
      data: {
        datasets: [{
          label: coin + ' price (USD) per 15m window',
          data: data,
          color: { up: '#3fb950', down: '#f85149', unchanged: '#8b949e' },
          borderColor: { up: '#3fb950', down: '#f85149', unchanged: '#8b949e' },
        }]
      },
      options: {
        responsive: true,
        maintainAspectRatio: true,
        aspectRatio: 3.5,
        events: ['click', 'touchstart'],
        interaction: { mode: 'point', intersect: true },
        onClick: function(event, elements, chart) {
          var nearest = chart.getElementsAtEventForMode(
            event.native || event, 'nearest', { intersect: false }, false
          );
          if (nearest && nearest.length > 0) {
            var el = nearest[0];
            chart.tooltip.setActiveElements(
              [{datasetIndex: el.datasetIndex, index: el.index}],
              {x: el.element.x, y: el.element.y}
            );
            chart.setActiveElements([{datasetIndex: el.datasetIndex, index: el.index}]);
            chart.update();
          } else {
            chart.tooltip.setActiveElements([], {x: 0, y: 0});
            chart.update();
          }
        },
        plugins: {
          legend: { labels: { color: '#e6edf3', font: { size: 11 } } },
          tooltip: {
            mode: 'point',
            intersect: true,
            enabled: false,
            external: function(context) {
              var tooltip = context.tooltip;
              var el = document.getElementById('candleTooltip');
              if (!el) {
                el = document.createElement('div');
                el.id = 'candleTooltip';
                el.style.cssText = 'position:absolute;pointer-events:none;background:rgba(13,17,23,0.97);border:1px solid #30363d;border-radius:6px;padding:8px 10px;color:#e6edf3;font-family:ui-monospace,monospace;font-size:11px;white-space:pre;z-index:9999;box-shadow:0 4px 12px rgba(0,0,0,.5);transition:opacity .08s';
                document.body.appendChild(el);
              }
              if (tooltip.opacity === 0) { el.style.opacity = '0'; return; }
              var titleLines = (tooltip.title || []).join('\n');
              var bodyLines = (tooltip.body || []).map(function(b){ return (b.lines||[]).join('\n'); }).join('\n');
              var active = tooltip.dataPoints && tooltip.dataPoints[0];
              if (active) {
                var p = active.parsed;
                var ds = active.chart.data.datasets[active.datasetIndex].data;
                var idx = active.dataIndex;
                var dir = p.c > p.o ? 'UP' : (p.c < p.o ? 'DOWN' : 'FLAT');
                var color = dir === 'UP' ? '#3fb950' : (dir === 'DOWN' ? '#f85149' : '#8b949e');
                var arrow = dir === 'UP' ? '▲' : (dir === 'DOWN' ? '▼' : '─');
                el.style.borderLeft = '4px solid ' + color;
                el.innerHTML =
                  '<div style="display:flex;align-items:center;gap:8px;margin-bottom:6px;padding-bottom:6px;border-bottom:1px solid #30363d">' +
                    '<span style="color:' + color + ';font-size:14px;font-weight:700">' + arrow + ' ' + dir + '</span>' +
                    '<span style="color:#8b949e;font-size:10px">candle ' + (idx+1) + ' of ' + ds.length + '</span>' +
                    '<span style="color:#c9d1d9;font-size:10px">' + (titleLines || '') + '</span>' +
                  '</div>' +
                  '<div style="white-space:pre">' + escapeHtmlText(bodyLines) + '</div>';
              } else {
                el.textContent = (titleLines ? titleLines + '\n' : '') + bodyLines;
              }
              var canvasRect = context.chart.canvas.getBoundingClientRect();
              var pageX = canvasRect.left + window.scrollX + tooltip.caretX;
              var pageY = canvasRect.top + window.scrollY + tooltip.caretY;
              el.style.opacity = '1';
              el.style.left = (pageX + 12) + 'px';
              el.style.top = (pageY + 12) + 'px';
              var rect = el.getBoundingClientRect();
              var winH = window.innerHeight;
              if (rect.bottom > winH - 8) {
                el.style.top = (pageY - rect.height - 12) + 'px';
              }
              if (rect.right > window.innerWidth - 8) {
                el.style.left = (pageX - rect.width - 12) + 'px';
              }
            },
            callbacks: {
              title: function(items) {
                var d = new Date(items[0].parsed.x);
                return d.toLocaleString();
              },
              label: function(item) {
                var p = item.parsed;
                var ds = item.chart.data.datasets[item.datasetIndex].data;
                var i  = item.dataIndex;
                var lines = ['Open:  ' + fmt(p.o),
                             'High:  ' + fmt(p.h),
                             'Low:   ' + fmt(p.l),
                             'Close: ' + fmt(p.c)];
                var dir = p.c > p.o ? 'UP' : (p.c < p.o ? 'DOWN' : 'FLAT');
                var range = (p.h - p.l) / Math.max(p.o, 1e-9);
                lines.push('—');
                lines.push('Direction: ' + dir + ' (range ' + (range*100).toFixed(2) + '%%)');

                function computeCandleFeatures(history) {
                  if (!history || history.length === 0) return {};
                  var n = history.length;
                  var last = history[n-1];
                  var lastBody = last.c - last.o;
                  var ups = 0, bodySum = 0, rangeSum = 0;
                  for (var k = 0; k < n; k++) {
                    if (history[k].c > history[k].o) ups++;
                    bodySum += history[k].c - history[k].o;
                    rangeSum += Math.max(history[k].h - history[k].l, 1e-9);
                  }
                  var meanRange = rangeSum / n;
                  var last3 = history.slice(Math.max(0, n-3));
                  var last3Body = last3.reduce(function(a,b){ return a + (b.c - b.o); }, 0);
                  return {
                    majority_up: ups * 2 > n ? 1.0 : 0.0,
                    last_up: lastBody > 0 ? 1.0 : 0.0,
                    last_body_signed: lastBody > 0 ? 1.0 : (lastBody < 0 ? -1.0 : 0.0),
                    trend_3bar_up: last3Body > 0 ? 1.0 : 0.0,
                    trend_5bar_signed: bodySum > 0 ? 1.0 : (bodySum < 0 ? -1.0 : 0.0),
                    range_expanding: 0.0,
                    mean_range_pct: meanRange / Math.max(last.c, 1e-9),
                    last_range_pct: Math.max(last.h - last.l, 1e-9) / Math.max(last.c, 1e-9),
                    ups_fraction: ups / n,
                    near_swing_high: 0.0,
                    near_swing_low: 0.0,
                    near_window_high: 0.0,
                    near_window_low: 0.0,
                    pct_above_strike_proxy: history[0] ? (last.c > history[0].o ? 1.0 : 0.0) : 0.0
                  };
                }

                function basketAlignmentAt(coinName, idx) {
                  var coins = ['BTC','ETH','SOL','XRP','DOGE','BNB','HYPE'];
                  var ups = 0, downs = 0, total = 0;
                  for (var ci = 0; ci < coins.length; ci++) {
                    var oc = coins[ci];
                    if (oc === coinName) continue;
                    var od = candleData[oc];
                    if (!od || idx >= od.length) continue;
                    var ob = od[idx];
                    if (!ob) continue;
                    var body = ob.c - ob.o;
                    if (Math.abs(body) < 1e-9) continue;
                    total++;
                    if (body > 0) ups++; else downs++;
                  }
                  if (total === 0) return { basket_aligned_up: 0.5, basket_aligned_down: 0.5, basket_alignment_signed: 0.0 };
                  return {
                    basket_aligned_up: ups / total,
                    basket_aligned_down: downs / total,
                    basket_alignment_signed: (ups - downs) / total
                  };
                }

                function predictAt(idx) {
                  if (idx < 5) return null;
                  var prev5 = ds.slice(idx-5, idx);
                  var feats = computeCandleFeatures(prev5);
                  var baf = basketAlignmentAt(coin, idx);
                  for (var k in baf) feats[k] = baf[k];

                  var strat = candleStrategies && candleStrategies[coin];
                  var callDir, score;
                  var predOpen = ds[idx-1].c;
                  var ranges = prev5.map(function(b){ return (b.h - b.l) / Math.max(b.o, 1e-9); });
                  var meanRange = ranges.reduce(function(a,b){return a+b;}, 0) / ranges.length;

                  if (strat && strat.weights) {
                    score = 0;
                    for (var f in strat.weights) {
                      score += (strat.weights[f] || 0) * (feats[f] || 0);
                    }
                    var thUp = strat.threshold_up || 0.55;
                    var thDn = strat.threshold_down || 0.45;
                    if (score >= thUp) callDir = 'UP';
                    else if (score <= thDn) callDir = 'DOWN';
                    else callDir = 'NEUTRAL';
                  } else {
                    var ups = prev5.filter(function(b){ return b.c > b.o; }).length;
                    callDir = ups >= 3 ? 'UP' : 'DOWN';
                    score = ups / 5;
                  }

                  var ups5 = prev5.filter(function(b){ return b.c > b.o; }).length;
                  return {
                    predOpen: predOpen,
                    meanRange: meanRange,
                    lastDir: prev5[prev5.length-1].c > prev5[prev5.length-1].o ? 'UP' : 'DOWN',
                    majDir: ups5 >= 3 ? 'UP' : 'DOWN',
                    upPct: (100*ups5/prev5.length).toFixed(0),
                    predHi: predOpen * (1 + meanRange/2),
                    predLo: predOpen * (1 - meanRange/2),
                    callDir: callDir,
                    score: score,
                    strategyName: (strat && strat.name) || 'baseline_5bar_majority'
                  };
                }

                function actualDir(b) { return b.c > b.o ? 'UP' : (b.c < b.o ? 'DOWN' : 'FLAT'); }

                var predHere = predictAt(i);
                if (predHere) {
                  var actual = actualDir(p);
                  var matchSym;
                  if (actual === 'FLAT') matchSym = 'FLAT (no direction yet)';
                  else if (predHere.callDir === actual) matchSym = '+ HIT';
                  else matchSym = '- MISS';
                  var inRange = (p.h <= predHere.predHi * 1.001) && (p.l >= predHere.predLo * 0.999);
                  lines.push('—');
                  var liveTag = (i === ds.length - 1) ? ' (live)' : '';
                  lines.push('PREDICTION made before this candle' + liveTag + ':');
                  lines.push('  call: ' + predHere.callDir + '  ->  actual: ' + actual + '  ' + matchSym);
                  lines.push('  range pred: +/-' + (predHere.meanRange*50).toFixed(2) + '%%  band ' + fmt(predHere.predLo) + '..' + fmt(predHere.predHi));
                  lines.push('  range hit:  ' + (inRange ? '+ within band' : '- broke band'));
                  lines.push('  strategy:   ' + predHere.strategyName);
                }

                var endJ = i;
                var hits = 0, total = 0, last20Hits = 0, last20Total = 0;
                for (var j = 5; j <= endJ; j++) {
                  var pj = predictAt(j);
                  if (!pj) continue;
                  var aj = actualDir(ds[j]);
                  if (aj === 'FLAT') continue;
                  total++;
                  if (pj.callDir === aj) hits++;
                  if (j > endJ - 20) {
                    last20Total++;
                    if (pj.callDir === aj) last20Hits++;
                  }
                }

                var streakLen = 0, streakKind = '';
                for (var k = endJ; k >= 5; k--) {
                  var pk = predictAt(k);
                  if (!pk) break;
                  var ak = actualDir(ds[k]);
                  if (ak === 'FLAT') continue;
                  var ok = (pk.callDir === ak);
                  if (streakKind === '') streakKind = ok ? 'HIT' : 'MISS';
                  if ((ok && streakKind === 'HIT') || (!ok && streakKind === 'MISS')) streakLen++;
                  else break;
                }

                if (total > 0 || streakLen > 0) {
                  lines.push('—');
                  lines.push('PREDICTION TRACK RECORD:');
                  if (total > 0) {
                    lines.push('  all chart:   ' + hits + '/' + total + ' = ' + (100*hits/total).toFixed(0) + '%%');
                  }
                  if (last20Total > 0) {
                    lines.push('  last 20:     ' + last20Hits + '/' + last20Total + ' = ' + (100*last20Hits/last20Total).toFixed(0) + '%%');
                  }
                  if (streakLen > 0) {
                    lines.push('  current streak: ' + streakLen + ' ' + streakKind + ' in a row');
                  }
                }

                if (i === ds.length - 1) {
                  var predNext = predictAt(ds.length);
                  if (predNext) {
                    predNext.predOpen = p.c;
                    predNext.predHi = p.c * (1 + predNext.meanRange/2);
                    predNext.predLo = p.c * (1 - predNext.meanRange/2);
                    lines.push('—');
                    lines.push('NEXT CANDLE PREDICTION:');
                    lines.push('  expected open: ' + fmt(predNext.predOpen));
                    lines.push('  expected range: +/-' + (predNext.meanRange*50).toFixed(2) + '%%  (' + fmt(predNext.predLo) + '..' + fmt(predNext.predHi) + ')');
                    lines.push('  call: ' + predNext.callDir + '  (persist=' + predNext.lastDir + ', 5-bar=' + predNext.majDir + ' ' + predNext.upPct + '%%UP)');
                  }
                }
                return lines;
              }
            }
          }
        },
        scales: {
          x: {
            type: 'time',
            time: { unit: 'hour', displayFormats: { hour: 'HH:mm' } },
            ticks: { color: '#8b949e', font: { size: 10 } },
            grid: { color: '#21262d' }
          },
          y: {
            ticks: {
              color: '#8b949e', font: { size: 10 },
              callback: function(v){ return fmt(v); }
            },
            grid: { color: '#21262d' }
          }
        }
      }
    });
  }

  // Tag the chart with the active coin so the prediction-arrows plugin can read it
  var _origRenderCandle = renderCandle;
  renderCandle = function(coin) {
    _origRenderCandle(coin);
    if (candleChart) { candleChart.$activeCoin = coin; candleChart.update('none'); }
  };
  document.getElementById('candleCoin').addEventListener('change', function(e) {
    renderCandle(e.target.value);
  });
  renderCandle('BTC');

  document.addEventListener('click', function(ev) {
    var canvas = document.getElementById('candleChart');
    if (!canvas) return;
    if (canvas.contains(ev.target)) return;
    var tip = document.getElementById('candleTooltip');
    if (tip) tip.style.opacity = '0';
    if (candleChart && candleChart.tooltip) {
      candleChart.tooltip.setActiveElements([], { x: 0, y: 0 });
      candleChart.update();
    }
  });
})();
});
</script>
`, N, now, N, string(dataJSON), string(candleJSON), string(strategiesJSON)) + pageEnd

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, html)
}
