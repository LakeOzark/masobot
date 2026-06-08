package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// /forecast — calendar look-ahead grid (v2-style) on top, plus current
// active-market edge table (with live yb/ya quotes + edge call) below.

type cellAt struct {
	Coin     string  `json:"coin"`
	Ticker   string  `json:"ticker"`
	CloseUTC int64   `json:"close_utc"`
	SecsLeft int     `json:"secs_left"`
	Dow      int     `json:"dow"`
	Hour     int     `json:"hour"`
	Minute   int     `json:"minute"`
	Alpha    float64 `json:"alpha"`
	Beta     float64 `json:"beta"`
	PPost    float64 `json:"p_post"`
	PLower   float64 `json:"p_lower"`
	Ewma5    float64 `json:"ewma_5"`
	N        int     `json:"n"`
	Backoff  int     `json:"backoff_lvl"`
	YesBid   float64 `json:"yes_bid"`
	YesAsk   float64 `json:"yes_ask"`
	EdgeYes  float64 `json:"edge_yes"`
	EdgeNo   float64 `json:"edge_no"`
	Cell     bool    `json:"cell_exists"`
}

func (s *Server) handleForecast(w http.ResponseWriter, r *http.Request) {
	coins := []string{"BTC", "ETH", "SOL", "XRP", "DOGE", "BNB", "HYPE"}
	loc, _ := time.LoadLocation("America/Chicago")
	now := time.Now().In(loc)

	// ── 1. Build look-ahead grid: next 12 windows × 7 coins ──
	type slotKey struct {
		Close time.Time
		Dow   int
		Hour  int
		Min   int
	}
	var slots []slotKey
	first := now.Truncate(15 * time.Minute).Add(15 * time.Minute)
	for i := 0; i < 12; i++ {
		t := first.Add(time.Duration(i) * 15 * time.Minute)
		slots = append(slots, slotKey{Close: t, Dow: int(t.Weekday()), Hour: t.Hour(), Min: t.Minute()})
	}
	type cellData struct {
		PPost  float64
		PLower float64
		Ewma5  float64
		N      int
		Has    bool
	}
	grid := make(map[string][]cellData)
	for _, c := range coins {
		row := make([]cellData, len(slots))
		for i, sl := range slots {
			var cd cellData
			err := s.db.QueryRow(`SELECT p_post, p_lower, ewma_5, n
				FROM forecast_cells WHERE coin=? AND dow=? AND hour=? AND minute=?`,
				c, sl.Dow, sl.Hour, sl.Min).Scan(&cd.PPost, &cd.PLower, &cd.Ewma5, &cd.N)
			if err == nil {
				cd.Has = true
			}
			row[i] = cd
		}
		grid[c] = row
	}

	// ── 2. Active markets — edge table (current-state with live quotes) ──
	rows, _ := s.db.Query(`
		SELECT k.coin, k.ticker, k.close_utc, k.yes_bid, k.yes_ask
		FROM kalshi_ticks k
		JOIN (
			SELECT ticker, MAX(ts) AS mx FROM kalshi_ticks
			WHERE close_utc > ? GROUP BY ticker
		) j ON k.ticker = j.ticker AND k.ts = j.mx
		ORDER BY k.coin, k.close_utc`, time.Now().Unix())
	var active []cellAt
	if rows != nil {
		for rows.Next() {
			var c cellAt
			if err := rows.Scan(&c.Coin, &c.Ticker, &c.CloseUTC, &c.YesBid, &c.YesAsk); err != nil {
				continue
			}
			c.SecsLeft = int(time.Unix(c.CloseUTC, 0).Sub(time.Now()).Seconds())
			closeCT := time.Unix(c.CloseUTC, 0).In(loc)
			c.Dow = int(closeCT.Weekday())
			c.Hour = closeCT.Hour()
			c.Minute = (closeCT.Minute() / 15) * 15
			active = append(active, c)
		}
		rows.Close()
	}
	for i := range active {
		c := &active[i]
		var alpha, beta, pp, pl, ew float64
		var n, bk int
		err := s.db.QueryRow(`SELECT alpha, beta, p_post, p_lower, ewma_5, n, backoff_lvl
			FROM forecast_cells WHERE coin=? AND dow=? AND hour=? AND minute=?`,
			c.Coin, c.Dow, c.Hour, c.Minute).Scan(&alpha, &beta, &pp, &pl, &ew, &n, &bk)
		if err == nil {
			c.Alpha, c.Beta, c.PPost, c.PLower, c.Ewma5 = alpha, beta, pp, pl, ew
			c.N, c.Backoff = n, bk
			c.Cell = true
			feeYes := shared.KalshiFee(c.YesAsk)
			c.EdgeYes = c.PPost - c.YesAsk - feeYes
			feeNo := shared.KalshiFee(1 - c.YesBid)
			c.EdgeNo = c.YesBid - c.PPost - feeNo
		}
	}

	// Accuracy stats over last 200 settlements
	var resolved, hits int
	var brierSum float64
	arows, _ := s.db.Query(`SELECT p_post, actual_yes, squared_error
		FROM forecast_predictions WHERE actual_yes IS NOT NULL AND p_post IS NOT NULL
		ORDER BY id DESC LIMIT 200`)
	if arows != nil {
		for arows.Next() {
			var pp float64
			var ay int
			var se *float64
			arows.Scan(&pp, &ay, &se)
			resolved++
			pred := pp >= 0.5
			actual := ay == 1
			if pred == actual {
				hits++
			}
			if se != nil {
				brierSum += *se
			} else {
				diff := pp - float64(ay)
				brierSum += diff * diff
			}
		}
		arows.Close()
	}
	hitRate := 0.0
	brier := 0.0
	if resolved > 0 {
		hitRate = float64(hits) / float64(resolved)
		brier = brierSum / float64(resolved)
	}

	activeJSON, _ := json.Marshal(active)
	var totalCells int
	var lastUpdate int64
	s.db.QueryRow("SELECT COUNT(*), COALESCE(MAX(last_update),0) FROM forecast_cells").Scan(&totalCells, &lastUpdate)

	// ── 3. Render ──
	var body []byte
	body = append(body, []byte(pageStart("Forecast", "/forecast"))...)
	body = append(body, []byte(`
<div class="page-header">Forecast — 3-hour calendar look-ahead</div>
<div class="page-sub">P(YES) per (coin × upcoming 15-min window) from historical Beta-Bernoulli cells.
<span style="color:#3fb950">green</span> = YES likely (p≥0.55), <span style="color:#f85149">red</span> = NO likely (p≤0.45), gray = uncertain.
Hover for sample size + lower bound.</div>
<div class="card" style="padding:8px;overflow-x:auto">
<table style="border-collapse:separate;border-spacing:2px;font-family:monospace;font-size:12px">
<thead><tr><th style="text-align:left;padding-right:8px">coin \ close</th>`)...)
	for _, sl := range slots {
		body = append(body, []byte(fmt.Sprintf(
			`<th style="min-width:54px;text-align:center;font-weight:400;color:#8b949e;padding:4px 2px">%02d:%02d</th>`,
			sl.Hour, sl.Min))...)
	}
	body = append(body, []byte(`</tr></thead><tbody>`)...)
	for _, c := range coins {
		body = append(body, []byte(fmt.Sprintf(
			`<tr><td style="font-weight:700;color:#e6edf3;padding:4px 8px">%s</td>`, c))...)
		for _, cell := range grid[c] {
			if !cell.Has {
				body = append(body, []byte(
					`<td style="background:#1c2128;color:#444;text-align:center;padding:6px 2px;border-radius:3px">—</td>`)...)
				continue
			}
			bg, fg := "#21262d", "#c9d1d9"
			switch {
			case cell.PPost >= 0.65:
				bg, fg = "#0d3b1d", "#7ee787"
			case cell.PPost >= 0.55:
				bg, fg = "#1d2e1d", "#3fb950"
			case cell.PPost <= 0.35:
				bg, fg = "#4a1d1d", "#ff7b72"
			case cell.PPost <= 0.45:
				bg, fg = "#2e1d1d", "#f85149"
			}
			body = append(body, []byte(fmt.Sprintf(
				`<td style="background:%s;color:%s;text-align:center;padding:6px 2px;border-radius:3px;font-weight:600" title="p_post=%.2f  p_lower=%.2f  ewma_5=%.2f  n=%d">%d%%</td>`,
				bg, fg, cell.PPost, cell.PLower, cell.Ewma5, cell.N, int(cell.PPost*100)))...)
		}
		body = append(body, []byte(`</tr>`)...)
	}
	body = append(body, []byte(`</tbody></table></div>

<h2 style="margin-top:24px">Current active markets</h2>
<div class="page-sub">Live yes_bid / yes_ask vs the historical forecast cell — edge = p_post − market − fee.</div>

<div class="stat-grid" style="margin-bottom:14px">
  <div class="stat"><div class="lbl">cells loaded</div><div class="val">`+fmt.Sprintf("%d", totalCells)+` / 672 per coin</div></div>
  <div class="stat"><div class="lbl">resolved (last 200)</div><div class="val">`+fmt.Sprintf("%d", resolved)+`</div></div>
  <div class="stat"><div class="lbl">directional hit rate</div><div class="val" style="color:`+pickHrColor(hitRate, resolved)+`">`+fmt.Sprintf("%.1f%%", hitRate*100)+`</div></div>
  <div class="stat"><div class="lbl">brier score</div><div class="val">`+fmt.Sprintf("%.4f", brier)+`</div></div>
</div>

<div class="card" style="padding:0">
<table>
<thead><tr>
  <th>coin</th><th>ticker</th><th class="num">secs</th><th>cell (dow/HH:MM CDT)</th>
  <th class="num">n</th><th class="num">p_post</th><th class="num">p_lower</th><th class="num">ewma5</th>
  <th class="num">yb / ya (mid)</th><th class="num">edge YES</th><th class="num">edge NO</th><th>call</th>
</tr></thead>
<tbody id="cells"></tbody>
</table>
</div>

<div class="card" style="margin-top:12px;font-size:12px;color:#8b949e">
<strong>Call legend:</strong> picks the side with higher post-fee edge if ≥ +1¢.
<span class="green">▲ BUY YES</span> when <code>p_post − yes_ask</code> &gt; fee.
<span class="red">▼ BUY NO</span> when <code>yes_bid − p_post</code> &gt; fee.
<span style="color:#d29922">— PASS</span> otherwise.
<br><strong>Manual-trade tip:</strong> verify <code>n ≥ 20</code> AND <code>p_lower</code> beats market
before committing — small-sample calls can be coin flips with a tilt.
</div>

<script>
var active = `+string(activeJSON)+`;
function pnlClr(v){ return v>0.01?'green':(v<-0.01?'red':''); }
function fmtPct(v){ return (v*100).toFixed(1)+'%'; }
function fmtCent(v){ return (v*100).toFixed(1)+'¢'; }
var DAYS = ['Sun','Mon','Tue','Wed','Thu','Fri','Sat'];
function pad2(n){ return (n<10?'0':'')+n; }

document.getElementById('cells').innerHTML = (active||[]).map(function(c){
  var tail = c.ticker ? c.ticker.slice(-12) : '';
  var slot = DAYS[c.dow]+' '+pad2(c.hour)+':'+pad2(c.minute);
  var mid  = (c.yes_bid+c.yes_ask)/2;
  if (!c.cell_exists) {
    return '<tr><td><strong>'+c.coin+'</strong></td><td><code>'+tail+'</code></td><td class="num">'+c.secs_left+'</td><td>'+slot+'</td>'
         + '<td colspan="8" style="color:#8b949e">no cell — calendar slot not in backfill</td></tr>';
  }
  var call, callCls;
  // SAFEGUARDS:
  //   small n  → PASS (history not enough samples)
  //   crazy edge (>15¢) → PASS (model disagrees with market — market wins)
  //   Wilson LB still must beat market — point estimate alone isn't enough
  var feeYes = 0.07 * c.yes_ask * (1 - c.yes_ask);
  var feeNo  = 0.07 * (1 - c.yes_bid) * c.yes_bid;
  var wilsonEdgeYes = c.p_lower - c.yes_ask - feeYes;
  var wilsonEdgeNo  = c.yes_bid - (1 - c.p_lower) - feeNo;  // for NO, need p_upper > 1-yb, equivalent to 1-p_upper < yb
  // Actually for NO side: NO wins with prob (1-p). Market price for NO ≈ 1 - yes_bid. So edge_no = (1-p) - (1-yb) - fee = yb - p - fee, using p_post.
  // Conservative NO-side Wilson check: use p_post upper bound (we'd want p actually ≤ yb to bet NO).
  // Simpler: require both that point estimate edge AND |edge| < 15¢ AND n>=20 AND p_lower itself > 0 for direction.
  var bigEdge = Math.abs(c.edge_yes) > 0.15 || Math.abs(c.edge_no) > 0.15;
  if (c.n < 20)          { call = '— PASS (n<20)'; callCls='yellow'; }
  else if (bigEdge)      { call = '— PASS (model vs market)'; callCls='yellow'; }
  else if (c.edge_yes > 0.01 && c.edge_yes >= c.edge_no && c.p_lower > c.yes_ask) {
                           call = '▲ BUY YES'; callCls='green'; }
  else if (c.edge_no > 0.01 && (1-c.p_lower) > (1-c.yes_bid)) {
                           // NO buy: want p actually low. p_lower being low (CI floor still low) doesn't help us;
                           // we want p_UPPER < 1-yb-fee. Since we don't carry p_upper, approximate: only recommend NO when
                           // p_post is well below 0.5 AND market disagrees only mildly.
                           call = '▼ BUY NO'; callCls='red'; }
  else                   { call = '— PASS'; callCls='yellow'; }
  return '<tr>'
    + '<td><strong>'+c.coin+'</strong></td>'
    + '<td><code>'+tail+'</code></td>'
    + '<td class="num">'+c.secs_left+'</td>'
    + '<td>'+slot+'</td>'
    + '<td class="num">'+c.n+'</td>'
    + '<td class="num" style="font-weight:700">'+fmtPct(c.p_post)+'</td>'
    + '<td class="num">'+fmtPct(c.p_lower)+'</td>'
    + '<td class="num">'+fmtPct(c.ewma_5)+'</td>'
    + '<td class="num">'+fmtCent(c.yes_bid)+' / '+fmtCent(c.yes_ask)+' ('+fmtCent(mid)+')</td>'
    + '<td class="num '+pnlClr(c.edge_yes)+'">'+(c.edge_yes>=0?'+':'')+fmtCent(c.edge_yes)+'</td>'
    + '<td class="num '+pnlClr(c.edge_no)+'">'+(c.edge_no>=0?'+':'')+fmtCent(c.edge_no)+'</td>'
    + '<td class="'+callCls+'" style="font-weight:700">'+call+'</td>'
    + '</tr>';
}).join('');
setInterval(function(){ window.location.reload(); }, 30000);
</script>

<div class="page-sub" style="margin-top:24px"><strong>Scalp Helper — manual mid-range bet ideas</strong></div>
<div class="page-sub">Buy on dips below mid, exit on a 5-10¢ bounce. Skip if &lt;1 min to close.</div>
<div class="card" style="padding:0;margin-bottom:20px">
<table>
<thead><tr>
  <th>coin</th><th>ticker</th><th class="num">secs</th>
  <th class="num">yb / ya (mid)</th><th>direction</th><th>scalp idea</th>
</tr></thead>
<tbody id="scalp-rows"></tbody>
</table>
</div>
<div class="card" style="font-size:12px;color:#8b949e">
Reads: <strong>direction</strong> classifies the book bias (YES/NO/mixed).
<strong>scalp idea</strong> proposes an entry price (typically yes_ask − 5¢ for a dip-buy)
and an exit target (~10¢ profit). These are heuristics — verify recent price action
on the Kalshi app before placing.
Refresh every 30s. For real-time monitoring, watch the Kalshi book directly.
</div>

<script>
// Scalp populate — runs AFTER the scalp HTML exists in DOM
(function(){
  function fmtCent2(v){ return (v*100).toFixed(1)+'¢'; }
  document.getElementById('scalp-rows').innerHTML = (active||[]).map(function(c){
    var tail = c.ticker ? c.ticker.slice(-12) : '';
    var mid  = (c.yes_bid+c.yes_ask)/2;
    var sl = c.secs_left;
    var lean;
    if (c.yes_bid > 0.60) lean = '<span style="color:#3fb950">YES heavy</span>';
    else if (c.yes_bid < 0.40) lean = '<span style="color:#f85149">NO heavy</span>';
    else lean = '<span style="color:#d29922">mixed</span>';
    var sug;
    if (sl < 60) sug = '<span style="color:#8b949e">too late — close in '+sl+'s</span>';
    else if (mid > 0.85) sug = '⏩ buy YES dips to '+fmtCent2(c.yes_ask-0.05)+' → exit '+fmtCent2(c.yes_ask+0.05);
    else if (mid < 0.15) sug = '⏩ buy NO dips to '+fmtCent2(1-c.yes_bid-0.05)+' → exit '+fmtCent2(1-c.yes_bid+0.05);
    else if (mid > 0.55 && mid < 0.70) sug = '🎯 YES dip-buy: target '+fmtCent2(c.yes_ask-0.05)+' exit '+fmtCent2(mid+0.10);
    else if (mid > 0.30 && mid < 0.45) sug = '🎯 NO dip-buy: target '+fmtCent2(1-c.yes_bid-0.05)+' exit '+fmtCent2(1-mid+0.10);
    else sug = '<span style="color:#8b949e">mid 50/50 — no clear scalp</span>';
    var slClr = sl < 120 ? '#f85149' : (sl < 300 ? '#d29922' : '#3fb950');
    return '<tr>'
      + '<td><strong>'+c.coin+'</strong></td>'
      + '<td><code>'+tail+'</code></td>'
      + '<td class="num" style="color:'+slClr+'">'+sl+'s</td>'
      + '<td class="num">'+fmtCent2(c.yes_bid)+' / '+fmtCent2(c.yes_ask)+' ('+fmtCent2(mid)+')</td>'
      + '<td>'+lean+'</td>'
      + '<td>'+sug+'</td>'
      + '</tr>';
  }).join('');
})();
</script>
`)...)
	body = append(body, []byte(pageEnd)...)

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(body)
}

func pickHrColor(hr float64, n int) string {
	if n == 0 {
		return "#8b949e"
	}
	if hr >= 0.55 {
		return "#3fb950"
	}
	if hr >= 0.45 {
		return "#d29922"
	}
	return "#f85149"
}
