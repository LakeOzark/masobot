package dashboard

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/crustaison/masobot/internal/adapter"
	"github.com/crustaison/masobot/internal/market"
	"github.com/crustaison/masobot/internal/shared"
)

type Server struct {
	db     *sql.DB
	state  *market.State
	kalshi *adapter.Kalshi
}

func NewServer(db *sql.DB, state *market.State, kalshi *adapter.Kalshi) *Server {
	return &Server{db: db, state: state, kalshi: kalshi}
}

var COINS = []string{"BTC", "ETH", "SOL", "XRP", "DOGE", "BNB", "HYPE"}

func (s *Server) Run(ctx context.Context, addr string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/strategies", s.handleStrategiesPage)
	mux.HandleFunc("/orders", s.handleOrdersPage)
	mux.HandleFunc("/whales", s.handleWhalesPage)
	mux.HandleFunc("/panel", s.handlePanelPage)
	mux.HandleFunc("/health", s.handleHealthPage)
	mux.HandleFunc("/coin/", s.handleCoinPage)

	mux.HandleFunc("/api/markets", s.handleMarkets)
	mux.HandleFunc("/api/orders", s.handleOrders)
	mux.HandleFunc("/api/strategies", s.handleStrategies)
	mux.HandleFunc("/api/whales", s.handleWhales)
	mux.HandleFunc("/api/panel", s.handlePanel)
	mux.HandleFunc("/api/stats", s.handleStats)
	mux.HandleFunc("/api/coins", s.handleCoinCards)
	mux.HandleFunc("/logs", s.handleLogsPage)
	mux.HandleFunc("/api/logs/tail", s.handleLogsTail)
	mux.HandleFunc("/api/logs/stream", s.handleLogsStream)
	mux.HandleFunc("/api/balance", s.handleBalance)
	mux.HandleFunc("/api/candles", s.handleCandles)
	mux.HandleFunc("/api/ab", s.handleAB)
	mux.HandleFunc("/ab", s.handleABPage)
	mux.HandleFunc("/forecast", s.handleForecast)
	mux.HandleFunc("/regimes", s.handleRegimes)
	mux.HandleFunc("/live", s.handleLivePage)
	mux.HandleFunc("/api/live", s.handleLiveAPI)
	mux.HandleFunc("/admin/cancel-strategy", s.handleCancelStrategy)
	mux.HandleFunc("/admin/kalshi", s.handleAdminKalshi)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })

	server := &http.Server{Addr: addr, Handler: mux}
	go func() {
		shared.Info("dashboard", "listening", map[string]any{"addr": addr})
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			shared.Err("dashboard", "serve err", map[string]any{"err": err.Error()})
		}
	}()
	<-ctx.Done()
	server.Shutdown(context.Background())
}

const baseCSS = `
body{margin:0;padding:0;background:#0d1117;color:#e6edf3;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;font-size:14px;line-height:1.5}
a{color:#58a6ff;text-decoration:none}a:hover{text-decoration:underline}
.nav{background:#161b22;border-bottom:1px solid #30363d;padding:0 20px;display:flex;align-items:center;gap:0;height:48px}
.nav-brand{font-weight:700;font-size:16px;color:#e6edf3;margin-right:20px}
.nav a{color:#8b949e;padding:0 14px;height:48px;display:flex;align-items:center;font-size:13px;border-bottom:2px solid transparent}
.nav a:hover,.nav a.active{color:#e6edf3;border-bottom-color:#58a6ff;text-decoration:none}
.nav-right{margin-left:auto;color:#8b949e;font-size:12px;display:flex;gap:14px;align-items:center}
.page{max-width:1400px;margin:0 auto;padding:20px}
.page-header{font-size:20px;font-weight:700;margin-bottom:6px}
.page-sub{font-size:13px;color:#8b949e;margin-bottom:18px}
h2{font-size:14px;color:#8b949e;text-transform:uppercase;letter-spacing:.5px;margin:24px 0 10px;font-weight:600}
.card{background:#161b22;border:1px solid #30363d;border-radius:8px;padding:14px 16px;margin-bottom:12px}
.coin-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(180px,1fr));gap:12px;margin-bottom:18px}
.coin-card{background:#161b22;border:1px solid #30363d;border-radius:8px;padding:14px;border-left:3px solid #58a6ff;cursor:pointer;transition:transform .1s}
.coin-card{cursor:grab;user-select:none}.coin-card:hover{transform:translateY(-2px);border-left-color:#d29922}.coin-card .drag-handle:hover{color:#8b949e !important}
.coin-card .coin{font-size:18px;font-weight:700;margin-bottom:8px;display:flex;justify-content:space-between;align-items:center}
.coin-card .price{font-family:monospace;font-size:12px;color:#8b949e}
.coin-card .row{display:flex;justify-content:space-between;font-size:12px;margin:3px 0}
.coin-card .row .l{color:#8b949e}
.coin-card .row .v{font-family:monospace;font-weight:600}
.green{color:#3fb950}.red{color:#f85149}.yellow{color:#d29922}.blue{color:#58a6ff}
.stat-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(170px,1fr));gap:10px;margin-bottom:18px}
.stat{background:#161b22;border:1px solid #30363d;border-radius:6px;padding:10px 14px;border-left:3px solid #79c0ff}
.stat .lbl{font-size:11px;color:#8b949e;text-transform:uppercase;letter-spacing:.4px}
.stat .val{font-size:20px;font-weight:700;font-family:monospace;color:#79c0ff;margin-top:2px}
table{border-collapse:collapse;width:100%;font-size:12px}
th,td{text-align:left;padding:7px 10px;border-bottom:1px solid #21262d}
th{color:#8b949e;font-weight:500;font-size:11px;text-transform:uppercase;background:#161b22}
tr:hover td{background:#1c2128}
.num{text-align:right;font-family:monospace}
code{background:#1c2128;padding:1px 5px;border-radius:3px;font-family:monospace;font-size:11.5px}
.live-dot{display:inline-block;width:8px;height:8px;border-radius:50%;background:#3fb950;margin-right:6px;vertical-align:middle;animation:pulse 2s infinite}
@keyframes pulse{0%,100%{opacity:1}50%{opacity:.4}}
`

func navHTML(active string) string {
	items := []struct{ Path, Label string }{
		{"/", "Dashboard"},
		{"/live", "🔴 Live"},
		{"/strategies", "Strategies"},
		{"/ab", "A/B"},
		{"/forecast", "Forecast"},
		{"/regimes", "Regimes"},
		{"/orders", "Orders"},
		{"/whales", "Whales"},
		{"/panel", "Panel"},
		{"/health", "Health"},
		{"/logs", "Logs"},
	}
	var b []byte
	b = append(b, []byte(`<div class="nav"><div class="nav-brand">⚡ autobet-v3</div>`)...)
	for _, it := range items {
		cls := ""
		if it.Path == active {
			cls = " class=\"active\""
		}
		b = append(b, []byte(fmt.Sprintf(`<a href="%s"%s>%s</a>`, it.Path, cls, it.Label))...)
	}
	b = append(b, []byte(`<div class="nav-right"><span id="nav-balance" style="color:#3fb950;font-weight:600">— —</span><span><span class="live-dot"></span>v3 paper</span><span>`+time.Now().Format("15:04:05 MST")+`</span></div></div><script>fetch('/api/balance').then(r=>r.json()).then(d=>{if(d.balance_usd!=null)document.getElementById('nav-balance').textContent='$'+d.balance_usd.toFixed(2)});setInterval(function(){fetch('/api/balance').then(r=>r.json()).then(d=>{if(d.balance_usd!=null)document.getElementById('nav-balance').textContent='$'+d.balance_usd.toFixed(2)})},60000);</script>`)...)
	return string(b)
}

func pageStart(title, active string) string {
	return fmt.Sprintf(`<!DOCTYPE html><html><head><meta charset="UTF-8"><title>%s — autobet-v3</title><style>%s</style></head><body>%s<div class="page">`,
		title, baseCSS, navHTML(active))
}
const pageEnd = `</div></body></html>`

// ---- Dashboard (coin cards) ----
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	html := pageStart("Dashboard", "/") + `
<div class="page-header">Dashboard</div>
<div class="page-sub">Per-coin orderbook state, live stats, recent activity — auto-refresh 10s</div>

<h2>Coins</h2>
<div class="coin-grid" id="coins"></div>

<h2>System stats</h2>
<div class="stat-grid" id="stats"></div>

<h2>Recent fills (last 20)</h2>
<div class="card"><div id="recent-fills"></div></div>

<script>
async function refresh() {
  try {
    const coins = await (await fetch('/api/coins')).json();
    var COIN_COLORS = {BTC:'#f7931a',ETH:'#8a9fff',SOL:'#14f195',XRP:'#00aae4',DOGE:'#c2a633',BNB:'#f3ba2f',HYPE:'#9eecc8'};
    function fmtMoney(v){ if (v>=10000) return '$'+Math.round(v).toLocaleString(); if (v>=100) return '$'+v.toFixed(0); if (v>=1) return '$'+v.toFixed(2); return '$'+v.toFixed(4); }
    function fmtSecs(s){ if(s==null||s<=0) return '—'; if(s<60) return s+'s'; var m=Math.floor(s/60), r=s%60; return m+'m'+(r<10?'0':'')+r+'s'; }

var COIN_COLORS = {BTC:'#f7931a',ETH:'#8a9fff',SOL:'#14f195',XRP:'#00aae4',DOGE:'#c2a633',BNB:'#f3ba2f',HYPE:'#9eecc8'};
    function fmtMoney(v){ if (v>=10000) return '$'+Math.round(v).toLocaleString(); if (v>=100) return '$'+v.toFixed(0); if (v>=1) return '$'+v.toFixed(2); return '$'+v.toFixed(4); }
    function fmtSecs(s){ if(s==null||s<=0) return '—'; if(s<60) return s+'s'; var m=Math.floor(s/60), r=s%60; return m+'m'+(r<10?'0':'')+r+'s'; }
    function cardHTML(c){
      var col    = COIN_COLORS[c.coin] || '#e6edf3';
      return ''
        + '<div class="coin-card" draggable="true" data-coin="'+c.coin+'" style="border-left-color:'+col+'" onclick="if(!this._dragging)location.href=\'/coin/'+c.coin+'\'">'
        +   '<div class="cc-header" style="display:flex;align-items:center;gap:10px;margin-bottom:6px">'
        +     '<div style="width:32px;height:32px;border-radius:50%;background:'+col+';display:flex;align-items:center;justify-content:center;font-weight:700;font-size:13px;color:#0d1117;flex-shrink:0">'+c.coin.charAt(0)+'</div>'
        +     '<div style="flex:1;min-width:0">'
        +       '<div style="display:flex;align-items:center;gap:6px">'
        +         '<span style="font-weight:700;font-size:15px;color:'+col+'">'+c.coin+'</span>'
        +         '<span style="margin-left:auto;display:flex;gap:4px;align-items:center">'
        +           '<span class="drag-handle" style="font-size:13px;color:#30363d;cursor:grab;padding:0 2px" onmousedown="event.stopPropagation()" title="Drag to reorder">⠿</span>'
        +         '</span>'
        +       '</div>'
        +       '<div class="cc-mkt" style="font-size:10px;color:#8b949e;margin-top:1px;font-family:monospace"></div>'
        +     '</div>'
        +     '<div style="text-align:right;flex-shrink:0">'
        +       '<div class="cc-spot" style="font-size:14px;font-weight:700;color:#e6edf3;font-family:monospace"></div>'
        +       '<div class="cc-pnl" style="font-size:10px;font-family:monospace"></div>'
        +     '</div>'
        +   '</div>'
        +   '<canvas class="spark" data-coin="'+c.coin+'" width="240" height="38" style="width:100%;height:38px;display:block;margin:0 0 4px 0;background:#010409;border-radius:3px"></canvas>'
        +   '<div class="cc-prob"></div>'
        +   '<div class="cc-stats" style="display:flex;justify-content:space-between;align-items:center;margin:6px 0 0 0;font-size:11px"></div>'
        +   '<div class="cc-strat" style="font-size:10px;color:#8b949e;margin-top:3px"></div>'
        +   '<div class="cc-pills"></div>'
        + '</div>';
    }
    function probHTML(c){
      if (!(c.snap && c.snap.YesBid > 0 && c.snap.YesAsk > 0))
        return '<div style="margin:6px 0;font-size:10px;color:#555">no live market quote</div>';
      var yb = c.snap.YesBid, ya = c.snap.YesAsk, mid = (yb+ya)/2;
      var bidPct = yb*100, askPct = ya*100, midPct = mid*100;
      var spreadW = Math.max((ya-yb)*100, 0.5);
      var barColor = mid > 0.55 ? '#3fb950' : (mid < 0.45 ? '#da3633' : '#d29922');
      return '<div style="margin:6px 0 2px 0">'
        + '<div style="position:relative;height:8px;background:#21262d;border-radius:4px;overflow:hidden;margin-bottom:2px">'
        +   '<div style="position:absolute;left:'+bidPct.toFixed(1)+'%;width:'+spreadW.toFixed(1)+'%;height:100%;background:'+barColor+';opacity:.55"></div>'
        +   '<div style="position:absolute;left:'+midPct.toFixed(1)+'%;transform:translateX(-50%);width:2px;height:100%;background:#e6edf3"></div>'
        + '</div>'
        + '<div style="display:flex;justify-content:space-between;font-size:10px;color:#8b949e">'
        +   '<span>'+bidPct.toFixed(0)+'¢ bid</span>'
        +   '<span style="font-weight:600;color:'+barColor+'">'+midPct.toFixed(0)+'¢ mid</span>'
        +   '<span>'+askPct.toFixed(0)+'¢ ask</span>'
        + '</div></div>';
    }
    function pillsHTML(c){
      var rec = c.recent || [];
      if (!rec.length) return '';
      var h = '<div style="display:flex;flex-wrap:wrap;gap:3px;margin:6px 0 0 0;align-items:center">'
            + '<span style="font-size:10px;color:#555;margin-right:2px">last '+rec.length+':</span>';
      rec.slice().reverse().forEach(function(pv){
        var bg = pv > 0 ? '#0d2c1c' : (pv < 0 ? '#3b1414' : '#21262d');
        var fg = pv > 0 ? '#3fb950' : (pv < 0 ? '#f85149' : '#8b949e');
        var sign = pv >= 0 ? '+' : '';
        h += '<span style="background:'+bg+';color:'+fg+';padding:1px 6px;border-radius:8px;font-size:10px;font-weight:600;font-family:monospace">'+sign+pv.toFixed(2)+'</span>';
      });
      return h + '</div>';
    }
    function updateCard(card, c){
      var pnl    = c.pnl || 0;
      var wrCls  = c.wr >= 0.6 ? 'green' : (c.wr >= 0.4 ? 'yellow' : 'red');
      var wrStr  = (c.settled > 0) ? (c.wr*100).toFixed(0)+'%' : '—';
      var spot   = c.spot ? fmtMoney(c.spot) : '—';
      var stratShort = (c.last_strategy||'').split('.')[0] || '—';
      var tickerTail = c.ticker ? c.ticker.slice(-12) : '';
      card.querySelector('.cc-mkt').textContent = (tickerTail||'no active mkt') + ' · ' + fmtSecs(c.secs_left);
      card.querySelector('.cc-spot').textContent = spot;
      var pnlEl = card.querySelector('.cc-pnl');
      pnlEl.style.color = pnl >= 0 ? '#3fb950' : '#f85149';
      pnlEl.textContent = (pnl>=0?'+':'') + pnl.toFixed(2) + ' P&L';
      card.querySelector('.cc-prob').innerHTML = probHTML(c);
      card.querySelector('.cc-stats').innerHTML =
          '<span><span class="green">'+c.wins+'</span> / <span class="red">'+c.losses+'</span> · WR <span class="'+wrCls+'">'+wrStr+'</span></span>'
        + '<span style="color:#8b949e">open: '+c.open_orders+' ($'+(c.open_cost||0).toFixed(2)+')</span>';
      card.querySelector('.cc-strat').innerHTML = 'strategy: <span style="color:#e6edf3">'+stratShort+'</span>';
      card.querySelector('.cc-pills').innerHTML = pillsHTML(c);
    }

    // First-pass create / subsequent-pass in-place update.
    // Keyed by data-coin so the canvas + drag state survive.
    var grid = document.getElementById('coins');
    var existing = {};
    grid.querySelectorAll('[data-coin]').forEach(function(el){ existing[el.dataset.coin] = el; });
    var seenSet = {};
    (coins||[]).forEach(function(c){
      seenSet[c.coin] = true;
      var card = existing[c.coin];
      if (!card) {
        // Create + append; sparkline draws once after creation.
        var holder = document.createElement('div');
        holder.innerHTML = cardHTML(c);
        card = holder.firstElementChild;
        grid.appendChild(card);
        drawSparkline(card.querySelector('canvas.spark'), c.coin);
      }
      updateCard(card, c);
    });
    // Remove cards for coins no longer present (rare; defensive)
    Object.keys(existing).forEach(function(coin){
      if (!seenSet[coin]) existing[coin].remove();
    });

    // Sparkline redraw is done on initial card create (above) and every 60s
    // in the dedicated tick below — NOT every 10s, to avoid flicker.

    const stats = await (await fetch('/api/stats')).json();
    document.getElementById('stats').innerHTML = Object.entries(stats).map(function(e){
      return '<div class="stat"><div class="lbl">'+e[0]+'</div><div class="val">'+e[1]+'</div></div>';
    }).join('');

    const orders = await (await fetch('/api/orders')).json();
    const recent = (orders||[]).filter(function(o){return o.status==='settled'||o.status==='filled';}).slice(0,20);
    document.getElementById('recent-fills').innerHTML = '<table><thead><tr><th>time</th><th>mode</th><th>strategy</th><th>coin</th><th>side</th><th>limit</th><th>n</th><th>result</th><th>pnl</th></tr></thead><tbody>' +
      recent.map(function(o){
        var pnl = o.pnl_usd;
        var pnlCls = pnl > 0 ? 'green' : (pnl < 0 ? 'red' : '');
        var live = o.live_order_id && o.live_order_id.length > 0;
        var modeBadge = live
          ? '<span style="background:#3b2c0d;color:#ffd778;padding:1px 6px;border-radius:8px;font-size:10px;font-weight:700">LIVE</span>'
          : '<span style="background:#1c2128;color:#8b949e;padding:1px 6px;border-radius:8px;font-size:10px">paper</span>';
        return '<tr><td>'+new Date(o.ts_placed*1000).toLocaleTimeString()+'</td><td>'+modeBadge+'</td><td>'+(o.strategy||'').split('.')[0]+'</td><td>'+o.coin+'</td><td>'+o.side+'</td><td class="num">'+o.limit_cents+'¢</td><td class="num">'+o.count+'</td><td class="'+(o.result==='WIN'?'green':o.result==='LOSS'?'red':'')+'">'+(o.result||'-')+'</td><td class="num '+pnlCls+'">'+(pnl!=null?'$'+pnl.toFixed(2):'-')+'</td></tr>';
      }).join('') + '</tbody></table>';
  } catch(e) { console.error(e); }
}
function drawSparkline(cv, coin) {
  if (!cv) return;
  fetch('/api/candles?coin='+coin+'&res=60&n=30', {cache:'no-store'}).then(function(r){return r.json();}).then(function(d){
    var cs = d.candles || [];
    var ctx = cv.getContext('2d');
    var W = cv.width, H = cv.height;
    ctx.fillStyle = '#010409'; ctx.fillRect(0,0,W,H);
    if (!cs.length) return;
    var lo = Math.min.apply(null, cs.map(function(c){return c.l;}));
    var hi = Math.max.apply(null, cs.map(function(c){return c.h;}));
    var rng = (hi-lo) || 1;
    var first = cs[0].o, last = cs[cs.length-1].c;
    var color = last >= first ? '#3fb950' : '#f85149';
    ctx.strokeStyle = color; ctx.lineWidth = 1.5; ctx.beginPath();
    cs.forEach(function(c,i){
      var x = (i/(cs.length-1||1))*(W-2)+1;
      var y = H - ((c.c-lo)/rng)*(H-4) - 2;
      if (i===0) ctx.moveTo(x,y); else ctx.lineTo(x,y);
    });
    ctx.stroke();
    ctx.lineTo(W-1, H); ctx.lineTo(1, H); ctx.closePath();
    ctx.fillStyle = color + '22';
    ctx.fill();
  }).catch(function(){});
}
function redrawAllSparklines() {
  document.querySelectorAll('canvas.spark').forEach(function(cv){
    drawSparkline(cv, cv.getAttribute('data-coin'));
  });
}
setInterval(redrawAllSparklines, 60000); // refresh charts every 60s (decoupled from data refresh)
refresh(); setInterval(refresh, 10000);
</script>
` + pageEnd
	w.Write([]byte(html))
}

// ---- /coin/<coin> detail ----
func (s *Server) handleCoinPage(w http.ResponseWriter, r *http.Request) {
	coin := r.URL.Path[len("/coin/"):]
	if coin == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	html := pageStart(coin, "/") + `
<div class="page-header">` + coin + `</div>
<div class="page-sub">Per-strategy P&L, recent orders, current market state</div>

<h2>Strategies on ` + coin + `</h2>
<div class="card"><div id="coin-strategies"></div></div>

<h2>Recent orders on ` + coin + `</h2>
<div class="card"><div id="coin-orders"></div></div>

<script>
const COIN = "` + coin + `";
async function refresh() {
  try {
    const orders = await (await fetch('/api/orders')).json();
    const coinOrders = (orders||[]).filter(function(o){return o.coin === COIN;});
    // Strategy stats for this coin
    var byStrat = {};
    coinOrders.forEach(function(o){
      var k = (o.strategy||'').split('.')[0];
      if (!byStrat[k]) byStrat[k] = {n:0, w:0, l:0, pnl:0};
      byStrat[k].n++;
      if (o.result === 'WIN') byStrat[k].w++;
      if (o.result === 'LOSS') byStrat[k].l++;
      if (o.pnl_usd != null) byStrat[k].pnl += o.pnl_usd;
    });
    document.getElementById('coin-strategies').innerHTML = '<table><thead><tr><th>strategy</th><th class="num">orders</th><th class="num">W</th><th class="num">L</th><th class="num">WR</th><th class="num">pnl</th></tr></thead><tbody>' +
      Object.entries(byStrat).map(function(e){
        var s = e[1];
        var wr = (s.w+s.l) > 0 ? (s.w/(s.w+s.l)*100).toFixed(0)+'%' : '—';
        var pnlCls = s.pnl > 0 ? 'green' : (s.pnl < 0 ? 'red' : '');
        return '<tr><td>'+e[0]+'</td><td class="num">'+s.n+'</td><td class="num green">'+s.w+'</td><td class="num red">'+s.l+'</td><td class="num">'+wr+'</td><td class="num '+pnlCls+'">$'+s.pnl.toFixed(2)+'</td></tr>';
      }).join('') + '</tbody></table>';

    document.getElementById('coin-orders').innerHTML = '<table><thead><tr><th>id</th><th>time</th><th>strategy</th><th>side</th><th>limit</th><th>n</th><th>status</th><th>result</th><th>pnl</th></tr></thead><tbody>' +
      coinOrders.slice(0,50).map(function(o){
        var pnl = o.pnl_usd;
        var pnlCls = pnl > 0 ? 'green' : (pnl < 0 ? 'red' : '');
        return '<tr><td>'+o.id+'</td><td>'+new Date(o.ts_placed*1000).toLocaleTimeString()+'</td><td>'+(o.strategy||'').split('.')[0]+'</td><td>'+o.side+'</td><td class="num">'+o.limit_cents+'¢</td><td class="num">'+o.count+'</td><td>'+o.status+'</td><td class="'+(o.result==='WIN'?'green':o.result==='LOSS'?'red':'')+'">'+(o.result||'-')+'</td><td class="num '+pnlCls+'">'+(pnl!=null?'$'+pnl.toFixed(2):'-')+'</td></tr>';
      }).join('') + '</tbody></table>';
  } catch(e) { console.error(e); }
}
refresh();
setInterval(refresh, 10000);

// ---- Candle chart ----
var chartCanvas = document.getElementById('chart');
var ctx = chartCanvas.getContext('2d');
function fitCanvas() {
  var dpr = window.devicePixelRatio || 1;
  var rect = chartCanvas.getBoundingClientRect();
  chartCanvas.width = rect.width * dpr;
  chartCanvas.height = 320 * dpr;
  ctx.setTransform(dpr,0,0,dpr,0,0);
}
async function drawChart() {
  fitCanvas();
  var res = document.getElementById('chartRes').value;
  var d = await (await fetch('/api/candles?coin='+COIN+'&res='+res+'&n=180')).json();
  var candles = d.candles || [];
  var W = chartCanvas.clientWidth, H = 320;
  ctx.fillStyle = '#010409'; ctx.fillRect(0,0,W,H);
  if (!candles.length) { ctx.fillStyle='#8b949e'; ctx.font='14px monospace'; ctx.fillText('no candles yet (wait a minute)', 20, 30); return; }
  var pad = {l:60,r:10,t:10,b:24};
  var iw = W-pad.l-pad.r, ih = H-pad.t-pad.b;
  var lo = Math.min.apply(null, candles.map(function(c){return c.l;}));
  var hi = Math.max.apply(null, candles.map(function(c){return c.h;}));
  var rng = (hi-lo) || 1;
  var pxY = function(p){ return pad.t + ih - (p-lo)/rng * ih; };
  var bw = iw / candles.length;
  ctx.strokeStyle = '#21262d'; ctx.fillStyle = '#6e7681'; ctx.font = '11px monospace';
  for (var g=0; g<=4; g++) {
    var y = pad.t + (ih*g/4);
    ctx.beginPath(); ctx.moveTo(pad.l,y); ctx.lineTo(W-pad.r,y); ctx.stroke();
    var pv = hi - (hi-lo)*g/4;
    ctx.fillText(pv.toFixed(2), 4, y+4);
  }
  candles.forEach(function(c, i){
    var x = pad.l + i*bw + bw/2;
    var up = c.c >= c.o;
    ctx.strokeStyle = up ? '#3fb950' : '#f85149';
    ctx.fillStyle = up ? '#3fb950' : '#f85149';
    ctx.beginPath(); ctx.moveTo(x, pxY(c.h)); ctx.lineTo(x, pxY(c.l)); ctx.stroke();
    var top = pxY(Math.max(c.o,c.c));
    var bot = pxY(Math.min(c.o,c.c));
    var bwd = Math.max(1, bw*0.7);
    ctx.fillRect(x-bwd/2, top, bwd, Math.max(1, bot-top));
  });
  var last = candles[candles.length-1];
  document.getElementById('chartLast').textContent = 'last $'+last.c.toFixed(2)+' (' + candles.length + ' bars)';
}
document.getElementById('chartRes').onchange = drawChart;
drawChart();
setInterval(drawChart, 15000);
window.addEventListener('resize', drawChart);
</script>
` + pageEnd
	w.Write([]byte(html))
}

// ---- /strategies ----
func (s *Server) handleStrategiesPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	html := pageStart("Strategies", "/strategies") + `
<div class="page-header">Strategies</div>
<div class="page-sub">Per-strategy P&L, WR, status (auto-refresh 10s)</div>
<div class="card"><div id="content"></div></div>
<script>
async function refresh() {
  const data = await (await fetch('/api/strategies')).json();
  document.getElementById('content').innerHTML = '<table><thead><tr><th>strategy</th><th class="num">orders</th><th class="num">W</th><th class="num">L</th><th class="num">WR</th><th class="num">pnl</th></tr></thead><tbody>' +
    (data||[]).map(function(s){
      var wr = (s.wins+s.losses) > 0 ? (s.wr*100).toFixed(1)+'%' : '—';
      var pnlCls = s.pnl > 0 ? 'green' : (s.pnl < 0 ? 'red' : '');
      return '<tr><td>'+s.strategy+'</td><td class="num">'+s.n+'</td><td class="num green">'+s.wins+'</td><td class="num red">'+s.losses+'</td><td class="num">'+wr+'</td><td class="num '+pnlCls+'">$'+s.pnl.toFixed(2)+'</td></tr>';
    }).join('') + '</tbody></table>';
}
refresh(); setInterval(refresh, 10000);
</script>
` + pageEnd
	w.Write([]byte(html))
}

// ---- /orders ----
func (s *Server) handleOrdersPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	html := pageStart("Orders", "/orders") + `
<div class="page-header">Orders</div>
<div class="page-sub">Last 200 orders across all strategies (auto-refresh 10s)</div>
<div class="card"><div id="content"></div></div>
<script>
async function refresh() {
  const orders = await (await fetch('/api/orders')).json();
  document.getElementById('content').innerHTML = '<table><thead><tr><th>id</th><th>time</th><th>mode</th><th>strategy</th><th>coin</th><th>ticker</th><th>side</th><th>limit</th><th>n</th><th>status</th><th>result</th><th>pnl</th></tr></thead><tbody>' +
    (orders||[]).map(function(o){
      var pnl = o.pnl_usd;
      var pnlCls = pnl > 0 ? 'green' : (pnl < 0 ? 'red' : '');
      var live = o.live_order_id && o.live_order_id.length > 0;
      var modeBadge = live ? '<span style="background:#3b2c0d;color:#ffd778;padding:1px 6px;border-radius:8px;font-size:10px;font-weight:700">LIVE</span>' : '<span style="background:#1c2128;color:#8b949e;padding:1px 6px;border-radius:8px;font-size:10px">paper</span>';
      return '<tr><td>'+o.id+'</td><td>'+new Date(o.ts_placed*1000).toLocaleTimeString()+'</td><td>'+modeBadge+'</td><td>'+(o.strategy||'').split('.')[0]+'</td><td>'+o.coin+'</td><td><code>'+o.ticker.slice(-12)+'</code></td><td>'+o.side+'</td><td class="num">'+o.limit_cents+'¢</td><td class="num">'+o.count+'</td><td>'+o.status+'</td><td class="'+(o.result==='WIN'?'green':o.result==='LOSS'?'red':'')+'">'+(o.result||'-')+'</td><td class="num '+pnlCls+'">'+(pnl!=null?'$'+pnl.toFixed(2):'-')+'</td></tr>';
    }).join('') + '</tbody></table>';
}
refresh(); setInterval(refresh, 10000);
</script>
` + pageEnd
	w.Write([]byte(html))
}

// ---- /whales ----
func (s *Server) handleWhalesPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	html := pageStart("Whales", "/whales") + `
<div class="page-header">Whale watchlist</div>
<div class="page-sub">22 seeded + auto-enrolled (95%+ WR over 100+ fires) — auto-refresh 30s</div>
<div class="card"><div id="content"></div></div>
<script>
async function refresh() {
  const whales = await (await fetch('/api/whales')).json();
  document.getElementById('content').innerHTML = '<table><thead><tr><th>nick</th><th>source</th><th>fires (24h)</th><th>notes</th></tr></thead><tbody>' +
    (whales||[]).map(function(w){
      return '<tr><td><strong>'+w.nick+'</strong></td><td>'+w.source+'</td><td class="num">'+(w.recent_fires||0)+'</td><td>'+(w.notes||'')+'</td></tr>';
    }).join('') + '</tbody></table>';
}
refresh(); setInterval(refresh, 30000);
</script>
` + pageEnd
	w.Write([]byte(html))
}

// ---- /panel ----
func (s *Server) handlePanelPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	html := pageStart("Panel", "/panel") + `
<div class="page-header">LLM Panel reviews</div>
<div class="page-sub">Every 3 hours, panel reviews recent activity + proposes tweaks. LLM providers wired in Phase 2.</div>
<div class="card"><div id="content"></div></div>
<script>
async function refresh() {
  const panel = await (await fetch('/api/panel')).json();
  if (!panel || panel.length === 0) {
    document.getElementById('content').innerHTML = '<p style="color:#8b949e">No reviews yet. First panel review fires at +3h from startup.</p>';
    return;
  }
  document.getElementById('content').innerHTML = '<table><thead><tr><th>id</th><th>ts</th><th>window</th><th>consensus</th></tr></thead><tbody>' +
    panel.map(function(p){
      return '<tr><td>'+p.id+'</td><td>'+new Date(p.ts*1000).toLocaleString()+'</td><td>'+new Date(p.window_start*1000).toLocaleTimeString()+'-'+new Date(p.window_end*1000).toLocaleTimeString()+'</td><td><code>'+(p.consensus_json||'').slice(0,200)+'</code></td></tr>';
    }).join('') + '</tbody></table>';
}
refresh(); setInterval(refresh, 30000);
</script>
` + pageEnd
	w.Write([]byte(html))
}

// ---- /health ----
func (s *Server) handleHealthPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	html := pageStart("Health", "/health") + `
<div class="page-header">Health</div>
<div class="page-sub">Service state, DB stats, observer connection</div>
<div class="stat-grid" id="content"></div>
<script>
async function refresh() {
  const stats = await (await fetch('/api/stats')).json();
  document.getElementById('content').innerHTML = Object.entries(stats).map(function(e){
    return '<div class="stat"><div class="lbl">'+e[0]+'</div><div class="val">'+e[1]+'</div></div>';
  }).join('');
}
refresh(); setInterval(refresh, 10000);
</script>
` + pageEnd
	w.Write([]byte(html))
}

// ---- API: coin cards ----
func (s *Server) handleCoinCards(w http.ResponseWriter, r *http.Request) {
	type coinCard struct {
		Coin         string                 `json:"coin"`
		Snap         *shared.MarketSnapshot `json:"snap"`
		Ticker       string                 `json:"ticker"`
		SecsLeft     int                    `json:"secs_left"`
		Spot         float64                `json:"spot"`
		Orders       int                    `json:"orders"`
		OpenOrders   int                    `json:"open_orders"`
		OpenCost     float64                `json:"open_cost"`
		Wins         int                    `json:"wins"`
		Losses       int                    `json:"losses"`
		Settled      int                    `json:"settled"`
		WR           float64                `json:"wr"`
		PnL          float64                `json:"pnl"`
		Recent       []float64              `json:"recent"`
		LastStrategy string                 `json:"last_strategy"`
	}
	out := []coinCard{}
	for _, coin := range COINS {
		var c coinCard
		c.Coin = coin
		// Active snapshot — pick the soonest-to-close (secs_left > 0 vs now).
		// Fall back to the first matching snap so the prob bar never goes dark
		// when state has only stale tickers.
		now := time.Now()
		bestSecs := int(1 << 30)
		var fallback *shared.MarketSnapshot
		for _, snap := range s.state.ActiveTickers() {
			if snap.Coin != coin {
				continue
			}
			snapCopy := snap
			if fallback == nil {
				fallback = &snapCopy
			}
			sl := int(snap.CloseUTC.Sub(now).Seconds())
			if sl > 0 && sl < bestSecs {
				c.Snap = &snapCopy
				c.Ticker = snap.Ticker
				c.SecsLeft = sl
				bestSecs = sl
			}
		}
		if c.Snap == nil && fallback != nil {
			c.Snap = fallback
			c.Ticker = fallback.Ticker
			c.SecsLeft = int(fallback.CloseUTC.Sub(now).Seconds())
			if c.SecsLeft < 0 {
				c.SecsLeft = 0
			}
		}
		// Real spot from coin_spot (kalshi_ticks.coin_price is strike, not spot)
		s.db.QueryRow("SELECT usd FROM coin_spot WHERE coin=? ORDER BY ts DESC LIMIT 1", coin).Scan(&c.Spot)

		s.db.QueryRow("SELECT COUNT(*) FROM orders WHERE coin=?", coin).Scan(&c.Orders)
		s.db.QueryRow("SELECT COUNT(*) FROM orders WHERE coin=? AND result='WIN'", coin).Scan(&c.Wins)
		s.db.QueryRow("SELECT COUNT(*) FROM orders WHERE coin=? AND result='LOSS'", coin).Scan(&c.Losses)
		c.Settled = c.Wins + c.Losses
		if c.Settled > 0 {
			c.WR = float64(c.Wins) / float64(c.Settled)
		}
		var pnl sql.NullFloat64
		s.db.QueryRow("SELECT COALESCE(SUM(pnl_usd),0) FROM orders WHERE coin=?", coin).Scan(&pnl)
		c.PnL = pnl.Float64

		// Open (un-settled) orders + total cost
		s.db.QueryRow("SELECT COUNT(*) FROM orders WHERE coin=? AND result IS NULL", coin).Scan(&c.OpenOrders)
		var openCost sql.NullFloat64
		s.db.QueryRow("SELECT COALESCE(SUM(count_requested * limit_price_cents / 100.0), 0) FROM orders WHERE coin=? AND result IS NULL", coin).Scan(&openCost)
		c.OpenCost = openCost.Float64

		// Last 10 settled pnls (newest first)
		recRows, _ := s.db.Query("SELECT COALESCE(pnl_usd,0) FROM orders WHERE coin=? AND result IS NOT NULL ORDER BY ts_placed DESC LIMIT 10", coin)
		for recRows != nil && recRows.Next() {
			var pv float64
			recRows.Scan(&pv)
			c.Recent = append(c.Recent, pv)
		}
		if recRows != nil {
			recRows.Close()
		}

		// Most recent strategy that fired on this coin
		s.db.QueryRow("SELECT COALESCE(strategy,'') FROM orders WHERE coin=? ORDER BY ts_placed DESC LIMIT 1", coin).Scan(&c.LastStrategy)

		out = append(out, c)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// ---- API: stats ----
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	var n int
	s.db.QueryRow("SELECT COUNT(*) FROM kalshi_ticks").Scan(&n); out["ticks"] = n
	s.db.QueryRow("SELECT COUNT(*) FROM kalshi_tape").Scan(&n); out["tape_total"] = n
	s.db.QueryRow("SELECT COUNT(DISTINCT taker_nick) FROM kalshi_tape WHERE taker_nick != ''").Scan(&n); out["named_whales"] = n
	s.db.QueryRow("SELECT COUNT(*) FROM whales_watchlist").Scan(&n); out["watchlist"] = n
	s.db.QueryRow("SELECT COUNT(*) FROM orders").Scan(&n); out["orders"] = n
	s.db.QueryRow("SELECT COUNT(*) FROM orders WHERE status='settled' AND result='WIN'").Scan(&n); out["wins"] = n
	s.db.QueryRow("SELECT COUNT(*) FROM orders WHERE status='settled' AND result='LOSS'").Scan(&n); out["losses"] = n
	s.db.QueryRow("SELECT COUNT(*) FROM orders WHERE result='UNFILLED'").Scan(&n); out["unfilled"] = n
	s.db.QueryRow("SELECT COUNT(*) FROM market_results").Scan(&n); out["mkt_results"] = n
	var pnl sql.NullFloat64
	s.db.QueryRow("SELECT COALESCE(SUM(pnl_usd),0) FROM orders").Scan(&pnl); out["pnl_total"] = pnl.Float64
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) handleMarkets(w http.ResponseWriter, r *http.Request) {
	snaps := s.state.ActiveTickers()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snaps)
}

func (s *Server) handleOrders(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT id, ts_placed, strategy, coin, ticker, side,
		limit_price_cents, count_requested, status, result, pnl_usd, COALESCE(live_order_id,'')
		FROM orders ORDER BY id DESC LIMIT 200`)
	if err != nil { http.Error(w, err.Error(), 500); return }
	defer rows.Close()
	type row struct {
		ID int `json:"id"`; TsPlaced int64 `json:"ts_placed"`; Strategy string `json:"strategy"`
		Coin string `json:"coin"`; Ticker string `json:"ticker"`; Side string `json:"side"`
		LimitCents int `json:"limit_cents"`; Count int `json:"count"`; Status string `json:"status"`
		Result *string `json:"result"`; PnL *float64 `json:"pnl_usd"`
		LiveOrderID string `json:"live_order_id"`
	}
	var out []row
	for rows.Next() {
		var r row
		rows.Scan(&r.ID, &r.TsPlaced, &r.Strategy, &r.Coin, &r.Ticker, &r.Side, &r.LimitCents, &r.Count, &r.Status, &r.Result, &r.PnL, &r.LiveOrderID)
		out = append(out, r)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) handleStrategies(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT strategy, COUNT(*),
		SUM(CASE WHEN result='WIN' THEN 1 ELSE 0 END),
		SUM(CASE WHEN result='LOSS' THEN 1 ELSE 0 END),
		ROUND(COALESCE(SUM(pnl_usd),0), 2) AS pnl
		FROM orders GROUP BY strategy ORDER BY pnl DESC`)
	if err != nil { http.Error(w, err.Error(), 500); return }
	defer rows.Close()
	type ss struct {
		Strategy string `json:"strategy"`; N int `json:"n"`; Wins int `json:"wins"`
		Losses int `json:"losses"`; PnL float64 `json:"pnl"`; WR float64 `json:"wr"`
	}
	var out []ss
	for rows.Next() {
		var x ss
		rows.Scan(&x.Strategy, &x.N, &x.Wins, &x.Losses, &x.PnL)
		if x.Wins+x.Losses > 0 { x.WR = float64(x.Wins) / float64(x.Wins+x.Losses) }
		out = append(out, x)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) handleWhales(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT w.nick, w.source, w.notes,
		(SELECT COUNT(*) FROM kalshi_tape t WHERE t.taker_nick = w.nick
		 AND t.ts >= strftime('%s','now','-1 day')) as recent_fires
		FROM whales_watchlist w ORDER BY recent_fires DESC, w.nick`)
	if err != nil { http.Error(w, err.Error(), 500); return }
	defer rows.Close()
	type whale struct {
		Nick string `json:"nick"`; Source string `json:"source"`
		Notes string `json:"notes"`; RecentFires int `json:"recent_fires"`
	}
	var out []whale
	for rows.Next() {
		var x whale
		rows.Scan(&x.Nick, &x.Source, &x.Notes, &x.RecentFires)
		out = append(out, x)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) handlePanel(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT id, ts, window_start, window_end, consensus_json
		FROM panel_reviews ORDER BY id DESC LIMIT 20`)
	if err != nil { http.Error(w, err.Error(), 500); return }
	defer rows.Close()
	type rev struct {
		ID int `json:"id"`; TS int64 `json:"ts"`; WindowStart int64 `json:"window_start"`
		WindowEnd int64 `json:"window_end"`; ConsensusJSON string `json:"consensus_json"`
	}
	var out []rev
	for rows.Next() {
		var x rev
		rows.Scan(&x.ID, &x.TS, &x.WindowStart, &x.WindowEnd, &x.ConsensusJSON)
		out = append(out, x)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}


// handleCancelStrategy cancels every still-open live order whose strategy starts
// with the given prefix. Body: GET /admin/cancel-strategy?prefix=pattern_f
// Returns per-order results as JSON. Real-money endpoint — guarded only by
// requiring an explicit prefix (no default).
func (s *Server) handleCancelStrategy(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	if prefix == "" {
		http.Error(w, `{"error":"prefix query arg required"}`, 400)
		return
	}
	if s.kalshi == nil {
		http.Error(w, `{"error":"kalshi adapter unavailable"}`, 500)
		return
	}
	rows, err := s.db.Query(`SELECT id, live_order_id, strategy, coin, ticker, side, limit_price_cents, count_requested
		FROM orders
		WHERE live_order_id IS NOT NULL AND live_order_id != ''
		  AND status IN ('placed','filled')
		  AND result IS NULL
		  AND strategy LIKE ?`, prefix+"%")
	if err != nil { http.Error(w, err.Error(), 500); return }

	type row struct {
		ID int64; OID, Strategy, Coin, Ticker, Side string
		LimitCents, Contracts int
	}
	var list []row
	for rows.Next() {
		var x row
		rows.Scan(&x.ID, &x.OID, &x.Strategy, &x.Coin, &x.Ticker, &x.Side, &x.LimitCents, &x.Contracts)
		list = append(list, x)
	}
	rows.Close()

	type res struct {
		ID int64 `json:"id"`
		OID string `json:"oid"`
		Ticker string `json:"ticker"`
		Strategy string `json:"strategy"`
		HTTPStatus int `json:"http_status"`
		Body string `json:"body,omitempty"`
		DBUpdated bool `json:"db_updated"`
	}
	out := make([]res, 0, len(list))
	for _, o := range list {
		st, body, err := s.kalshi.Delete("/portfolio/orders/" + o.OID)
		r := res{ID: o.ID, OID: o.OID, Ticker: o.Ticker, Strategy: o.Strategy, HTTPStatus: st}
		if err != nil {
			r.Body = err.Error()
		} else {
			r.Body = string(body)
			if st >= 200 && st < 300 {
				_, derr := s.db.Exec(`UPDATE orders SET status='canceled', result='UNFILLED', pnl_usd=0, ts_canceled=? WHERE id=?`,
					timeNowUnix(), o.ID)
				r.DBUpdated = derr == nil
			}
		}
		out = append(out, r)
		shared.Info("admin", "canceled", map[string]any{"id": o.ID, "oid": o.OID, "status": st})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"prefix": prefix,
		"attempted": len(list),
		"results": out,
	})
}

func timeNowUnix() int64 { return time.Now().Unix() }


// handleAdminKalshi proxies a few Kalshi portfolio endpoints so we can audit
// real activity vs what's in our DB. Query: ?path=portfolio/settlements
func (s *Server) handleAdminKalshi(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		http.Error(w, `{"error":"path required (e.g. portfolio/settlements)"}`, 400)
		return
	}
	if s.kalshi == nil {
		http.Error(w, `{"error":"kalshi adapter unavailable"}`, 500)
		return
	}
	var st int; var body []byte; var err error
	switch r.Method {
	case "POST":
		var postBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&postBody)
		st, body, err = s.kalshi.Post("/"+path, postBody)
	case "DELETE":
		st, body, err = s.kalshi.Delete("/"+path)
	default:
		st, body, err = s.kalshi.Get("/"+path)
	}
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(st)
	w.Write(body)
}
