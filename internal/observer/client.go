package observer

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/crustaison/masobot/internal/shared"
)

// Observer is a thin client that posts heartbeats/metrics to the external
// observer service. Per v2 memory: observer lives at server.local:7780.
// v3 sends a heartbeat every 60s with current strategy stats.
type Observer struct {
	url    string
	client *http.Client
}

func New(url string) *Observer {
	return &Observer{url: url, client: &http.Client{Timeout: 5 * time.Second}}
}

func (o *Observer) Run(ctx context.Context, statsFunc func() map[string]any) {
	if o.url == "" {
		shared.Info("observer", "disabled (no url configured)", nil)
		return
	}
	shared.Info("observer", "starting", map[string]any{"url": o.url})
	tk := time.NewTicker(60 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			stats := statsFunc()
			stats["service"] = "autobet-v3"
			stats["ts"] = time.Now().Unix()
			body, _ := json.Marshal(stats)
			req, err := http.NewRequest("POST", o.url+"/ingest", bytes.NewReader(body))
			if err != nil {
				continue
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := o.client.Do(req)
			if err != nil {
				shared.Warn("observer", "post err", map[string]any{"err": err.Error()})
				continue
			}
			resp.Body.Close()
		}
	}
}
