package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/crustaison/masobot/internal/shared"
)

// GET /api/ab
// Groups strategies into A/B pairs by base prefix (everything before final '.'),
// then returns side-by-side variant stats per pair (per-coin breakdown + total).
func (s *Server) handleAB(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`
		SELECT strategy, coin, COALESCE(result,'OPEN') AS result, COALESCE(pnl_usd,0), COALESCE(fees_dollars,0)
		FROM orders
		WHERE strategy IS NOT NULL AND strategy != ''`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()

	type bucket struct {
		Wins    int     `json:"wins"`
		Losses  int     `json:"losses"`
		Open    int     `json:"open"`
		PnlUSD  float64 `json:"pnl_usd"`
		FeesUSD float64 `json:"fees_usd"`
	}
	// pair -> variant -> coin -> bucket  (coin=="*" = total)
	pairs := map[string]map[string]map[string]*bucket{}
	pairOrder := []string{}

	for rows.Next() {
		var strat, coin, result string
		var pnl, fees float64
		if err := rows.Scan(&strat, &coin, &result, &pnl, &fees); err != nil {
			continue
		}
		base := strat
		variant := ""
		if idx := strings.LastIndex(strat, "."); idx >= 0 {
			base = strat[:idx]
			variant = strat[idx+1:]
		}
		if variant == "" {
			variant = "default"
		}
		if _, ok := pairs[base]; !ok {
			pairs[base] = map[string]map[string]*bucket{}
			pairOrder = append(pairOrder, base)
		}
		if _, ok := pairs[base][variant]; !ok {
			pairs[base][variant] = map[string]*bucket{}
		}
		for _, c := range []string{coin, "*"} {
			b, ok := pairs[base][variant][c]
			if !ok {
				b = &bucket{}
				pairs[base][variant][c] = b
			}
			b.PnlUSD += pnl
			b.FeesUSD += fees
			switch result {
			case "WIN":
				b.Wins++
			case "LOSS":
				b.Losses++
			default:
				b.Open++
			}
		}
	}
	sort.Strings(pairOrder)

	type variantOut struct {
		Variant     string             `json:"variant"`
		Total       *bucket            `json:"total"`
		ByCoin      map[string]*bucket `json:"by_coin"`
		WinRate     float64            `json:"win_rate"`
		WilsonLB    float64            `json:"wilson_lb"`
		PnlPerOrder float64            `json:"pnl_per_order"`
		Settled     int                `json:"settled"`
	}
	type pairOut struct {
		Base      string       `json:"base"`
		Variants  []variantOut `json:"variants"`
		WinnerKey string       `json:"winner_key"`
		PnlDiff   float64      `json:"pnl_diff"`
	}

	out := make([]pairOut, 0, len(pairOrder))
	for _, base := range pairOrder {
		variants := pairs[base]
		po := pairOut{Base: base}
		variantKeys := make([]string, 0, len(variants))
		for k := range variants {
			variantKeys = append(variantKeys, k)
		}
		sort.Strings(variantKeys)
		bestPnl := -1e9
		for _, vk := range variantKeys {
			total := variants[vk]["*"]
			byCoin := map[string]*bucket{}
			for k, v := range variants[vk] {
				if k == "*" {
					continue
				}
				byCoin[k] = v
			}
			settled := total.Wins + total.Losses
			wr := 0.0
			lb := 0.0
			if settled > 0 {
				wr = float64(total.Wins) / float64(settled)
				lb = shared.Wilson95LB(total.Wins, total.Losses)
			}
			ppo := 0.0
			if total.Wins+total.Losses+total.Open > 0 {
				ppo = total.PnlUSD / float64(total.Wins+total.Losses+total.Open)
			}
			vo := variantOut{
				Variant:     vk,
				Total:       total,
				ByCoin:      byCoin,
				WinRate:     wr,
				WilsonLB:    lb,
				PnlPerOrder: ppo,
				Settled:     settled,
			}
			po.Variants = append(po.Variants, vo)
			if total.PnlUSD > bestPnl {
				bestPnl = total.PnlUSD
				po.WinnerKey = vk
			}
		}
		if len(po.Variants) >= 2 {
			po.PnlDiff = po.Variants[0].Total.PnlUSD - po.Variants[1].Total.PnlUSD
		}
		out = append(out, po)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
	_ = fmt.Sprintf // keep fmt import if needed later
}

// ---- /ab page ----
func (s *Server) handleABPage(w http.ResponseWriter, r *http.Request) {
	html := pageStart("AB Attribution", "/ab") + `
<div class="page-header">A/B variant attribution</div>
<div class="page-sub">Per strategy base, compare variants side-by-side. Wilson 95% lower bound + per-coin breakdown.</div>
<div id="ab"></div>
<script>
function pnlClr(v){ return v>0?'green':(v<0?'red':''); }
function pad(s,n){ s=String(s); while(s.length<n) s+=' '; return s; }

async function refresh() {
  var d = await (await fetch('/api/ab')).json();
  var html = '';
  (d||[]).forEach(function(p){
    html += '<div class="card" style="padding:14px 16px">';
    html += '<h2 style="margin:0 0 8px;color:#79c0ff">'+p.base+'</h2>';
    html += '<table><thead><tr><th>variant</th><th class="num">orders</th><th class="num">W</th><th class="num">L</th><th class="num">open</th><th class="num">WR</th><th class="num">Wilson LB</th><th class="num">pnl</th><th class="num">fees</th><th class="num">pnl/order</th></tr></thead><tbody>';
    p.variants.forEach(function(v){
      var t = v.total;
      var n = t.wins+t.losses+t.open;
      var winner = (v.variant === p.winner_key && p.variants.length>1) ? ' ★' : '';
      html += '<tr><td><strong>'+v.variant+'</strong>'+winner+'</td>';
      html += '<td class="num">'+n+'</td>';
      html += '<td class="num green">'+t.wins+'</td>';
      html += '<td class="num red">'+t.losses+'</td>';
      html += '<td class="num">'+t.open+'</td>';
      html += '<td class="num">'+(v.settled>0?(v.win_rate*100).toFixed(0)+'%':'—')+'</td>';
      html += '<td class="num">'+(v.settled>0?(v.wilson_lb*100).toFixed(0)+'%':'—')+'</td>';
      html += '<td class="num '+pnlClr(t.pnl_usd)+'">$'+t.pnl_usd.toFixed(2)+'</td>';
      html += '<td class="num">$'+t.fees_usd.toFixed(2)+'</td>';
      html += '<td class="num '+pnlClr(v.pnl_per_order)+'">$'+v.pnl_per_order.toFixed(3)+'</td>';
      html += '</tr>';
    });
    html += '</tbody></table>';
    // per-coin breakdown table (variants as columns)
    var coins = {};
    p.variants.forEach(function(v){ Object.keys(v.by_coin).forEach(function(c){coins[c]=true;}); });
    var coinList = Object.keys(coins).sort();
    if (coinList.length) {
      html += '<div style="margin-top:12px;font-size:12px;color:#8b949e">Per-coin pnl</div>';
      html += '<table><thead><tr><th>coin</th>';
      p.variants.forEach(function(v){ html += '<th>'+v.variant+' (W/L)</th><th>'+v.variant+' pnl</th>'; });
      html += '</tr></thead><tbody>';
      coinList.forEach(function(c){
        html += '<tr><td>'+c+'</td>';
        p.variants.forEach(function(v){
          var b = v.by_coin[c];
          if (!b) { html += '<td>—</td><td>—</td>'; return; }
          html += '<td class="num">'+b.wins+'/'+b.losses+'</td>';
          html += '<td class="num '+pnlClr(b.pnl_usd)+'">$'+b.pnl_usd.toFixed(2)+'</td>';
        });
        html += '</tr>';
      });
      html += '</tbody></table>';
    }
    html += '</div>';
  });
  if (!html) html = '<div class="card">no orders yet</div>';
  document.getElementById('ab').innerHTML = html;
}
refresh(); setInterval(refresh, 10000);
</script>
` + pageEnd
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(html))
}
