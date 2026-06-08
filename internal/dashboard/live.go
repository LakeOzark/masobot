package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// /live — real-time view of LIVE (real-money) trades only.
// Filters orders to rows where live_order_id is set. Auto-refresh 5s.
// Shows: balance, total live exposure, session PnL, per-strategy break-out,
// and a tail of the most recent live fires with their Kalshi status.

type liveOrder struct {
	ID        int64    `json:"id"`
	TsPlaced  int64    `json:"ts_placed"`
	Strategy  string   `json:"strategy"`
	Coin      string   `json:"coin"`
	Ticker    string   `json:"ticker"`
	Side      string   `json:"side"`
	Limit     int      `json:"limit_cents"`
	Count     int      `json:"count"`
	Status    string   `json:"status"`
	Result    *string  `json:"result"`
	PnL       *float64 `json:"pnl_usd"`
	OID       string   `json:"live_order_id"`
	AvgFill   *float64 `json:"avg_fill_price"`
	Fees      *float64 `json:"fees_dollars"`
}

func (s *Server) handleLiveAPI(w http.ResponseWriter, r *http.Request) {
	// Last 200 live orders
	rows, err := s.db.Query(`
		SELECT id, ts_placed, strategy, coin, ticker, side,
		       limit_price_cents, count_requested, status, result, pnl_usd,
		       COALESCE(live_order_id,''), avg_fill_price, fees_dollars
		FROM orders
		WHERE live_order_id IS NOT NULL AND live_order_id != ''
		ORDER BY id DESC LIMIT 200`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	var orders []liveOrder
	for rows.Next() {
		var o liveOrder
		_ = rows.Scan(&o.ID, &o.TsPlaced, &o.Strategy, &o.Coin, &o.Ticker, &o.Side,
			&o.Limit, &o.Count, &o.Status, &o.Result, &o.PnL, &o.OID, &o.AvgFill, &o.Fees)
		orders = append(orders, o)
	}

	// Aggregates: per-strategy WR/PnL on LIVE rows only
	aggRows, _ := s.db.Query(`
		SELECT strategy, coin,
		       COUNT(*) AS n,
		       SUM(CASE WHEN result='WIN'      THEN 1 ELSE 0 END) AS w,
		       SUM(CASE WHEN result='LOSS'     THEN 1 ELSE 0 END) AS l,
		       SUM(CASE WHEN result='UNFILLED' THEN 1 ELSE 0 END) AS unf,
		       SUM(CASE WHEN result IS NULL    THEN 1 ELSE 0 END) AS open,
		       ROUND(COALESCE(SUM(pnl_usd),0),4) AS pnl,
		       ROUND(COALESCE(SUM(CASE WHEN result IS NULL THEN count_requested * limit_price_cents / 100.0 ELSE 0 END),0),4) AS open_cost,
		       MAX(ts_placed) AS last_ts,
		       COALESCE(MAX(CASE WHEN result='WIN' THEN ts_placed END), 0) AS last_win_ts
		FROM orders
		WHERE live_order_id IS NOT NULL AND live_order_id != ''
		GROUP BY strategy, coin ORDER BY last_ts DESC`)
	type agg struct {
		Strategy string  `json:"strategy"`
		Coin     string  `json:"coin"`
		N        int     `json:"n"`
		W        int     `json:"wins"`
		L        int     `json:"losses"`
		Unf      int     `json:"unfilled"`
		Open     int     `json:"open"`
		PnL      float64 `json:"pnl"`
		OpenCost float64 `json:"open_cost"`
		LastTs   int64   `json:"last_ts"`
		LastWinTs int64  `json:"last_win_ts"`
	}
	var aggs []agg
	if aggRows != nil {
		for aggRows.Next() {
			var a agg
			aggRows.Scan(&a.Strategy, &a.Coin, &a.N, &a.W, &a.L, &a.Unf, &a.Open, &a.PnL, &a.OpenCost, &a.LastTs, &a.LastWinTs)
			aggs = append(aggs, a)
		}
		aggRows.Close()
	}

	// Total live PnL + open exposure
	var totalPnL, totalOpenCost float64
	var totalN, totalOpen int
	s.db.QueryRow(`SELECT COALESCE(SUM(pnl_usd),0), COUNT(*),
		COALESCE(SUM(CASE WHEN result IS NULL THEN count_requested * limit_price_cents / 100.0 ELSE 0 END),0),
		SUM(CASE WHEN result IS NULL THEN 1 ELSE 0 END)
		FROM orders WHERE live_order_id IS NOT NULL AND live_order_id != ''`).Scan(&totalPnL, &totalN, &totalOpenCost, &totalOpen)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"orders":         orders,
		"strategies":     aggs,
		"total_pnl":      totalPnL,
		"total_n":        totalN,
		"total_open":     totalOpen,
		"total_open_cost": totalOpenCost,
		"now":            time.Now().Unix(),
	})
}

func (s *Server) handleLivePage(w http.ResponseWriter, r *http.Request) {
	html := pageStart("Live", "/live") + `
<div class="page-header">Live trades <span style="font-size:10px;color:#3fb950;font-family:monospace">v2 round</span> <span style="font-size:11px;color:#8b949e;font-weight:400">— real Kalshi orders only · auto-refresh 5s</span></div>

<div class="stat-grid" id="liveStats" style="margin-bottom:14px"></div>

<h2>Strategies — LIVE only</h2>
<div class="card" style="padding:0"><table>
  <thead><tr>
    <th>last win</th><th>state</th><th>strategy</th><th>coin</th><th class="num">orders</th><th class="num">W</th><th class="num">L</th>
    <th class="num">unfilled</th><th class="num">open</th><th class="num">WR%</th>
    <th class="num">open $</th><th class="num">PnL</th>
  </tr></thead>
  <tbody id="liveStrategies"></tbody>
</table></div>

<h2>Recent live fires <span style="font-size:11px;color:#8b949e;font-weight:400">— last 50</span></h2>
<div class="card" style="padding:0"><table>
  <thead><tr>
    <th>time CDT</th><th>strategy</th><th>coin</th><th>side</th><th class="num">@¢</th><th class="num">n</th>
    <th>status</th><th>result</th><th class="num">avg fill</th><th class="num">fees</th><th class="num">PnL</th><th>OID</th>
  </tr></thead>
  <tbody id="liveOrders"></tbody>
</table></div>

<script>
function fmtCDT(unix) {
  if (!unix) return '';
  var d = new Date(unix*1000);
  return d.toLocaleString('en-US', { timeZone:'America/Chicago', hour:'2-digit', minute:'2-digit', second:'2-digit', hourCycle:'h23' });
}
function pnlClr(v) { return v > 0.005 ? 'green' : (v < -0.005 ? 'red' : ''); }

async function refreshLive() {
  try {
    var d = await (await fetch('/api/live',{cache:'no-store'})).json();
    var bal = await (await fetch('/api/balance')).json();

    var pnlCls = pnlClr(d.total_pnl);
    var stats = ''
      + '<div class="stat"><div class="lbl">Kalshi balance</div><div class="val" style="color:#3fb950">$'+(bal.balance_usd!=null?bal.balance_usd.toFixed(2):'—')+'</div></div>'
      + '<div class="stat"><div class="lbl">live orders total</div><div class="val">'+d.total_n+'</div></div>'
      + '<div class="stat"><div class="lbl">currently open</div><div class="val" style="color:#d29922">'+d.total_open+'</div></div>'
      + '<div class="stat"><div class="lbl">open exposure</div><div class="val" style="color:#d29922">$'+d.total_open_cost.toFixed(2)+'</div></div>'
      + '<div class="stat"><div class="lbl">realized PnL (live)</div><div class="val '+pnlCls+'">'+(d.total_pnl>=0?'+':'')+'$'+d.total_pnl.toFixed(2)+'</div></div>';
    document.getElementById('liveStats').innerHTML = stats;

    var strats = (d.strategies||[]).map(function(s){
      var wrPct = (s.wins+s.losses) > 0 ? (100*s.wins/(s.wins+s.losses)).toFixed(1)+'%' : '—';
      var wrCls = (s.wins+s.losses) > 0 ? (s.wins/(s.wins+s.losses) >= 0.9 ? 'green' : (s.wins/(s.wins+s.losses) >= 0.5 ? 'yellow' : 'red')) : '';
      var pCls = pnlClr(s.pnl);
      // Last-win cell (the only timestamp shown — anchored to actual win event)
      var winCell;
      if (!s.last_win_ts || s.last_win_ts === 0) {
        winCell = '<td style="color:#555">—</td>';
      } else {
        var winAge = (Date.now()/1000) - s.last_win_ts;
        var winAgeStr = winAge<60?Math.floor(winAge)+'s':winAge<7200?Math.round(winAge/60)+'m':Math.round(winAge/3600)+'h';
        var winColor = winAge<300?'#3fb950':winAge<3600?'#d29922':'#8b949e';
        winCell = '<td>'+fmtCDT(s.last_win_ts)+' <span style="color:'+winColor+';font-size:10px">('+winAgeStr+' ago)</span></td>';
      }
      // State badge — green ACTIVE if a fire in last 20 min, gray IDLE if not
      var fireAge = (Date.now()/1000) - s.last_ts;
      var stateBadge;
      if (fireAge < 1200) {
        stateBadge = '<td><span style="background:#0d2c1c;color:#3fb950;padding:1px 6px;border-radius:8px;font-size:10px;font-weight:700">ACTIVE</span></td>';
      } else {
        stateBadge = '<td><span style="background:#1c2128;color:#8b949e;padding:1px 6px;border-radius:8px;font-size:10px">IDLE</span></td>';
      }
      return '<tr>' + winCell + stateBadge + '<td><code>'+s.strategy+'</code></td>'
        + '<td><strong>'+s.coin+'</strong></td>'
        + '<td class="num">'+s.n+'</td>'
        + '<td class="num green">'+s.wins+'</td>'
        + '<td class="num red">'+s.losses+'</td>'
        + '<td class="num">'+s.unfilled+'</td>'
        + '<td class="num" style="color:#d29922">'+s.open+'</td>'
        + '<td class="num '+wrCls+'">'+wrPct+'</td>'
        + '<td class="num">$'+s.open_cost.toFixed(2)+'</td>'
        + '<td class="num '+pCls+'">'+(s.pnl>=0?'+':'')+'$'+s.pnl.toFixed(2)+'</td></tr>';
    }).join('');
    document.getElementById('liveStrategies').innerHTML = strats || '<tr><td colspan="12" style="color:#8b949e;padding:14px">no live orders yet</td></tr>';

    var orders = (d.orders||[]).slice(0, 50).map(function(o){
      var avg = o.avg_fill_price!=null ? o.avg_fill_price.toFixed(3) : '—';
      var fees = o.fees_dollars!=null ? '$'+o.fees_dollars.toFixed(4) : '—';
      var pnl = o.pnl_usd;
      var pnlCls = pnlClr(pnl||0);
      var resCls = o.result==='WIN' ? 'green' : (o.result==='LOSS' ? 'red' : '');
      var statusCls = o.status === 'filled' ? 'green' : (o.status === 'canceled' ? 'yellow' : '');
      var sideCls = o.side === 'yes' ? 'green' : 'red';
      return '<tr>'
        + '<td>'+fmtCDT(o.ts_placed)+'</td>'
        + '<td><code>'+(o.strategy||'').replace('pattern_','')+'</code></td>'
        + '<td><strong>'+o.coin+'</strong></td>'
        + '<td class="'+sideCls+'" style="font-weight:700">'+o.side.toUpperCase()+'</td>'
        + '<td class="num">'+o.limit_cents+'</td>'
        + '<td class="num">'+o.count+'</td>'
        + '<td class="'+statusCls+'">'+o.status+'</td>'
        + '<td class="'+resCls+'" style="font-weight:700">'+(o.result||'')+'</td>'
        + '<td class="num">'+avg+'</td>'
        + '<td class="num">'+fees+'</td>'
        + '<td class="num '+pnlCls+'">'+(pnl!=null?(pnl>=0?'+':'')+'$'+pnl.toFixed(2):'—')+'</td>'
        + '<td><code style="font-size:10px">'+o.live_order_id.substring(0,8)+'</code></td>'
        + '</tr>';
    }).join('');
    document.getElementById('liveOrders').innerHTML = orders || '<tr><td colspan="12" style="color:#8b949e;padding:14px">no live fires yet</td></tr>';
  } catch(e) { console.error(e); }
}
refreshLive();
setInterval(refreshLive, 5000);
</script>
` + pageEnd
	w.Header().Set("Cache-Control", "no-store, must-revalidate"); w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, html)
}
