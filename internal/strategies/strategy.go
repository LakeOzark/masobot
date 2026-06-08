package strategies

import (
	"time"

	"github.com/crustaison/masobot/internal/market"
	"github.com/crustaison/masobot/internal/shared"
)

// Strategy is the interface every strategy implements.
// Engine calls Evaluate on each tick; strategy returns 0+ OrderIntents.
type Strategy interface {
	Name() string
	Enabled() bool
	Evaluate(now time.Time, snap shared.MarketSnapshot, state *market.State) []shared.OrderIntent
}
