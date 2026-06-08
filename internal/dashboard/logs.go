package dashboard

import (
	"bufio"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
)

// ---- /logs page ----
//
// Default mode: full nav + filters + 70vh log pane
// ?popout=1:    minimal chrome, log fills viewport
//
// Filters: component, level, hide-ticks (default on), search, font-size +/-.
// Tick filter drops periodic noise: collector/spot poll cycle, engine evaluated, tape wrote.

func (s *Server) handleLogsPage(w http.ResponseWriter, r *http.Request) {
	popout := r.URL.Query().Get("popout") == "1"

	popoutBtnHTML := ""
	if !popout {
		popoutBtnHTML = `<button id="popoutBtn" title="Open log in a popout window" style="background:#21262d;color:#e6edf3;border:1px solid #30363d;padding:4px 12px;border-radius:4px;cursor:pointer">popout ⤢</button>`
	}

	controlsBar := `<div class="card" style="padding:8px 12px;display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin:0 0 8px 0">
  <label>component:
    <select id="component" style="background:#0d1117;color:#e6edf3;border:1px solid #30363d;padding:4px 8px;border-radius:4px">
      <option value="">all</option>
      <option>collector</option>
      <option>engine</option>
      <option>execution</option>
      <option>accounting</option>
      <option>watchlist</option>
      <option>watchlist_tape</option>
      <option>reconcile</option>
      <option>panel</option>
      <option>enroller</option>
      <option>observer</option>
      <option>spot</option>
      <option>whale</option>
      <option>results</option>
      <option>tape</option>
      <option>dashboard</option>
    </select>
  </label>
  <label>level:
    <select id="level" style="background:#0d1117;color:#e6edf3;border:1px solid #30363d;padding:4px 8px;border-radius:4px">
      <option value="">all</option>
      <option>info</option>
      <option>warn</option>
      <option>error</option>
    </select>
  </label>
  <label title="Drops collector/spot poll cycle, engine evaluated, tape wrote — keep on unless you're debugging the pollers."><input type="checkbox" id="hideTicks" checked> hide ticks</label>
  <label>search: <input id="search" type="text" placeholder="msg substring" style="background:#0d1117;color:#e6edf3;border:1px solid #30363d;padding:4px 8px;border-radius:4px;width:200px"></label>
  <label><input type="checkbox" id="follow" checked> follow</label>
  <button id="clear" style="background:#21262d;color:#e6edf3;border:1px solid #30363d;padding:4px 12px;border-radius:4px;cursor:pointer">clear</button>
  <div style="display:flex;align-items:center;gap:4px;border-left:1px solid #30363d;padding-left:10px;margin-left:4px">
    <button id="fontMinus" title="smaller font" style="background:#21262d;color:#e6edf3;border:1px solid #30363d;padding:2px 9px;border-radius:4px;cursor:pointer;font-family:monospace">A−</button>
    <span id="fontSizeLbl" style="color:#8b949e;font-size:11px;font-family:monospace;min-width:28px;text-align:center">12px</span>
    <button id="fontPlus" title="larger font" style="background:#21262d;color:#e6edf3;border:1px solid #30363d;padding:2px 9px;border-radius:4px;cursor:pointer;font-family:monospace">A+</button>
  </div>
  ` + popoutBtnHTML + `<span id="status" style="color:#8b949e;font-size:12px;margin-left:auto"></span>
</div>`

	logPaneStyle := "height:70vh"
	bodyOpen := ""
	bodyClose := ""
	if popout {
		logPaneStyle = "height:calc(100vh - 70px)"
		bodyOpen = `<!DOCTYPE html><html><head><meta charset="UTF-8"><title>autobet-v3 logs (popout)</title><style>` + baseCSS + `
body{padding:8px}
.card{margin:0 0 6px 0;padding:6px 10px}
</style></head><body>`
		bodyClose = `</body></html>`
	} else {
		bodyOpen = pageStart("Logs", "/logs") + `
<div class="page-header">Live log</div>
<div class="page-sub">journald stream from autobet-v3. <a href="#" id="openPopout">Open in popout window</a> · in-page A−/A+ zoom is independent of browser zoom (browser zoom is shared across windows of the same origin).</div>`
		bodyClose = pageEnd
	}

	html := bodyOpen + controlsBar + `
<pre id="log" style="background:#010409;border:1px solid #30363d;border-radius:6px;padding:12px;font-family:monospace;font-size:12px;line-height:1.45;` + logPaneStyle + `;overflow:auto;margin:0;white-space:pre-wrap"></pre>
<script>
var es = null;
var logEl = document.getElementById('log');
var statusEl = document.getElementById('status');
var componentEl = document.getElementById('component');
var levelEl = document.getElementById('level');
var hideTicksEl = document.getElementById('hideTicks');
var searchEl = document.getElementById('search');
var followEl = document.getElementById('follow');
var clearEl = document.getElementById('clear');
var popoutBtn = document.getElementById('popoutBtn');
var openPopoutLink = document.getElementById('openPopout');
var fontMinus = document.getElementById('fontMinus');
var fontPlus = document.getElementById('fontPlus');
var fontSizeLbl = document.getElementById('fontSizeLbl');

// ---- Font size (independent of browser zoom) ----
var FONT_KEY = 'autobet_log_fontsize';
var fontSize = parseInt(localStorage.getItem(FONT_KEY) || '12', 10);
function applyFont(){
  logEl.style.fontSize = fontSize + 'px';
  fontSizeLbl.textContent = fontSize + 'px';
  localStorage.setItem(FONT_KEY, String(fontSize));
}
applyFont();
fontMinus.onclick = function(){ if (fontSize > 8) { fontSize -= 1; applyFont(); } };
fontPlus.onclick  = function(){ if (fontSize < 24) { fontSize += 1; applyFont(); } };

function levelColor(lvl) {
  if (lvl === 'error') return '#f85149';
  if (lvl === 'warn')  return '#d29922';
  if (lvl === 'info')  return '#7ee787';
  return '#8b949e';
}

// Coin brand colors (close to each project's canonical color)
var COIN_COLORS = {
  BTC:  '#f7931a',
  ETH:  '#8a9fff',
  SOL:  '#14f195',
  XRP:  '#00aae4',
  DOGE: '#c2a633',
  BNB:  '#f3ba2f',
  HYPE: '#9eecc8'
};
function coinSpan(c){
  if (!c) return '';
  var col = COIN_COLORS[c] || '#e6edf3';
  return '<span style="color:'+col+';font-weight:700">'+c+'</span>';
}
function sideSpan(s){
  if (!s) return '';
  var u = String(s).toUpperCase();
  if (u === 'YES') return '<span style="color:#3fb950;font-weight:700">YES</span>';
  if (u === 'NO')  return '<span style="color:#f85149;font-weight:700">NO</span>';
  return '<span>'+s+'</span>';
}

// CDT formatter (America/Chicago, auto-DST). Format: MM-DD HH:MM:SS CDT
var CT_FMT = null;
try {
  CT_FMT = new Intl.DateTimeFormat('en-US', {
    timeZone:    'America/Chicago',
    month:       '2-digit',
    day:         '2-digit',
    hour:        '2-digit',
    minute:      '2-digit',
    second:      '2-digit',
    hourCycle:   'h23',
    hour12:      false,
    timeZoneName: 'short'
  });
} catch(e) {}
function fmtCT(isoStr){
  if (!isoStr) return '';
  var d = new Date(isoStr);
  if (isNaN(d)) return '';
  if (CT_FMT) {
    // en-US format: "05/23, 23:32:02 CDT" — normalize
    var parts = CT_FMT.formatToParts(d);
    var p = {};
    parts.forEach(function(x){ p[x.type] = x.value; });
    return p.month+'-'+p.day+' '+p.hour+':'+p.minute+':'+p.second+' '+(p.timeZoneName||'CDT');
  }
  return d.toISOString().substring(5,19).replace('T',' ');
}

// Compute order cost in $ from contracts + limit cents.
// Kalshi: buy YES @ limit_cents pays limit_cents per contract;
// buy NO  @ limit_cents pays limit_cents per contract (limit is the price you pay).
function orderCost(contracts, limit){
  if (contracts == null || limit == null) return null;
  var c = Number(contracts), l = Number(limit);
  if (!isFinite(c) || !isFinite(l)) return null;
  return c * l / 100.0;
}

// Periodic-tick noise: collector/spot poll cycle, engine evaluated, tape wrote.
var TICK_NOISE = {
  'collector|poll cycle': 1,
  'spot|poll cycle':      1,
  'engine|evaluated':     1,
  'tape|wrote':           1
};

function shouldShow(obj) {
  if (hideTicksEl.checked) {
    var key = (obj.component || '') + '|' + (obj.msg || '');
    if (TICK_NOISE[key]) return false;
  }
  var c = componentEl.value;
  var l = levelEl.value;
  var s = searchEl.value.toLowerCase();
  if (c && obj.component !== c) return false;
  if (l && obj.level !== l) return false;
  if (s && JSON.stringify(obj).toLowerCase().indexOf(s) === -1) return false;
  return true;
}

function escapeHtml(s){
  return String(s).replace(/[&<>"']/g, function(c){
    return ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'})[c];
  });
}

function appendLine(raw) {
  var obj;
  try { obj = JSON.parse(raw); } catch(e) { obj = {msg: raw, level: 'info'}; }
  if (!shouldShow(obj)) return;
  var ts   = fmtCT(obj.ts);
  var comp = (obj.component || '?').padEnd(11);
  var lvl  = (obj.level || 'info').padEnd(5);
  var msg  = obj.msg || '';

  var coin = obj.coin;
  var side = obj.side;
  var contracts = obj.contracts != null ? obj.contracts : obj.count;
  var limit = obj.limit != null ? obj.limit : obj.limit_cents;
  var cost = orderCost(contracts, limit);

  var highlights = '';
  if (coin)              highlights += ' ' + coinSpan(coin);
  if (side)              highlights += ' ' + sideSpan(side);
  if (contracts != null) highlights += ' <span style="color:#e6edf3">x'+contracts+'</span>';
  if (limit != null)     highlights += ' <span style="color:#8b949e">@</span><span style="color:#e6edf3">'+limit+'¢</span>';
  if (cost != null)      highlights += ' <span style="color:#d29922;font-weight:600">$'+cost.toFixed(2)+'</span>';
  // Strategy pill — pulled out of the dim 'rest' so the active pattern
  // pops at a glance. base = before the first '.', variant after.
  var strat = obj.strategy;
  if (strat) {
    var base = strat, variant = '';
    var dot = strat.indexOf('.');
    if (dot >= 0) { base = strat.slice(0, dot); variant = strat.slice(dot+1); }
    var bg, fg, prefix = '';
    if (base === 'pattern_ox') {
      // The mirror strategy — highest priority signal; magenta with bull icon
      bg = '#3a0c4d';
      fg = '#e879f9';
      prefix = '🐂 ';
    } else if (base === 'pattern_l') {
      // Live certainty chase — gold
      bg = '#3b2c0d'; fg = '#ffd778';
    } else if (base === 'pattern_f') {
      // Cheap lottery — muted teal
      bg = '#0d2c2c'; fg = '#7ee7d8';
    } else {
      // Stable hue per other strategy base
      var hsh = 0;
      for (var ci = 0; ci < base.length; ci++) hsh = (hsh*31 + base.charCodeAt(ci)) % 360;
      bg = 'hsl('+hsh+',55%,18%)';
      fg = 'hsl('+hsh+',75%,72%)';
    }
    var pill = '<span style="background:'+bg+';color:'+fg+';padding:1px 6px;border-radius:10px;font-weight:700">'+prefix+escapeHtml(base);
    if (variant) pill += '<span style="opacity:.65;margin-left:4px">.'+escapeHtml(variant)+'</span>';
    pill += '</span>';
    highlights += ' ' + pill;
  }


  var SKIP = {ts:1, component:1, level:1, msg:1, coin:1, side:1, contracts:1, count:1, limit:1, limit_cents:1, strategy:1, nick:1};
  var rest = '';
  for (var k in obj) {
    if (SKIP[k]) continue;
    var v = obj[k];
    var vs = (typeof v === 'object') ? JSON.stringify(v) : String(v);
    rest += ' <span style="color:#6e7681">'+escapeHtml(k)+'=</span><span style="color:#8b949e">'+escapeHtml(vs)+'</span>';
  }

  var line = document.createElement('div');
  // Whale nick gets promoted next to the component so the trader is
  // visible at a glance (was buried in the dim rest soup).
  var nickHtml = '';
  if (obj.nick) {
    // Highlight the proven 95%+ WR whales differently
    var ELITE = {reverendrenegade:1,'missing.ox':1,'szg.szg':1,smedtoshi:1,'16rainman':1,'golden.ch1ld':1,'bobdole69':1};
    var isElite = ELITE[obj.nick];
    var bg = isElite ? '#3b2c0d' : '#1c2128';
    var fg = isElite ? '#ffd778' : '#d2a8ff';
    nickHtml = ' <span style="background:'+bg+';color:'+fg+';padding:1px 6px;border-radius:10px;font-weight:'+(isElite?'700':'600')+'">'+escapeHtml(obj.nick)+'</span>';
  }
  line.innerHTML =
      '<span style="color:#6e7681">'+ts+'</span> '
    + '<span style="color:#79c0ff">'+comp+'</span>'
    + nickHtml + ' '
    + '<span style="color:'+levelColor(obj.level)+'">'+lvl+'</span> '
    + '<span>'+escapeHtml(msg)+'</span>'
    + highlights
    + rest;
  logEl.appendChild(line);
  while (logEl.childNodes.length > 2000) logEl.removeChild(logEl.firstChild);
  if (followEl.checked) logEl.scrollTop = logEl.scrollHeight;
}

function connect() {
  if (es) es.close();
  es = new EventSource('/api/logs/stream');
  es.onopen  = function() { statusEl.textContent = 'connected'; statusEl.style.color = '#3fb950'; };
  es.onerror = function() { statusEl.textContent = 'disconnected — retrying...'; statusEl.style.color = '#f85149'; };
  es.onmessage = function(e) { appendLine(e.data); };
}

clearEl.onclick = function() { logEl.innerHTML = ''; };

function openPopout(e) {
  if (e) e.preventDefault();
  var w = 1100, h = 650;
  var l = (screen.width - w) / 2, t = (screen.height - h) / 2;
  window.open('/logs?popout=1', 'autobet-v3-logs', 'width='+w+',height='+h+',left='+l+',top='+t+',menubar=no,toolbar=no,location=no,status=no');
}
if (popoutBtn)       popoutBtn.onclick = openPopout;
if (openPopoutLink)  openPopoutLink.onclick = openPopout;

// Preload last 200 lines (tail uses larger N so filtering still gives plenty)
fetch('/api/logs/tail?n=400').then(function(r){return r.text();}).then(function(t){
  t.split('\n').forEach(function(l){ if(l.trim()) appendLine(l); });
  connect();
});
</script>` + bodyClose

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, html)
}

// ---- /api/logs/tail?n=N ----

func (s *Server) handleLogsTail(w http.ResponseWriter, r *http.Request) {
	n := r.URL.Query().Get("n")
	if n == "" {
		n = "200"
	}
	cmd := exec.Command("journalctl", "--user", "-u", "autobet-v3", "-n", n, "--no-pager", "-o", "cat")
	out, err := cmd.Output()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(out)
}

// ---- /api/logs/stream (SSE) ----

func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}

	cmd := exec.CommandContext(r.Context(), "journalctl", "--user", "-u", "autobet-v3", "-f", "-n", "0", "--no-pager", "-o", "cat")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if err := cmd.Start(); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer cmd.Process.Kill()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		line = strings.ReplaceAll(line, "\r", "")
		fmt.Fprintf(w, "data: %s\n\n", line)
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		default:
		}
	}
}
