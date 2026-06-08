package shared

import (
	"testing"
	"time"
)

func TestParseTicker(t *testing.T) {
	// 2026-05-23 16:30 ET = 20:30 UTC close (was the v2 bug victim)
	tk, err := ParseTicker("KXBTC15M-26MAY231630-30")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if tk.Coin != "BTC" {
		t.Errorf("expected coin BTC, got %s", tk.Coin)
	}
	expectedClose := time.Date(2026, 5, 23, 20, 30, 0, 0, time.UTC)
	if !tk.CloseUTC.Equal(expectedClose) {
		t.Errorf("expected close %v, got %v", expectedClose, tk.CloseUTC)
	}
	expectedOpen := expectedClose.Add(-15 * time.Minute)
	if !tk.OpenUTC.Equal(expectedOpen) {
		t.Errorf("expected open %v, got %v", expectedOpen, tk.OpenUTC)
	}
}

func TestSecsLeft(t *testing.T) {
	tk, _ := ParseTicker("KXBTC15M-26MAY231630-30")
	now := time.Date(2026, 5, 23, 20, 25, 0, 0, time.UTC) // 5 min before close
	if got := tk.SecsLeft(now); got != 300 {
		t.Errorf("expected 300s left, got %d", got)
	}
	// Post-close should be negative
	postClose := time.Date(2026, 5, 23, 20, 41, 0, 0, time.UTC)
	if got := tk.SecsLeft(postClose); got >= 0 {
		t.Errorf("expected negative, got %d", got)
	}
}
