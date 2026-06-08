package adapter

import "github.com/crustaison/masobot/internal/shared"

import (
	"github.com/crustaison/masobot/internal/market"
)

// MarketSink is an interface so adapter can push to a market.State without circular import.
type MarketSink interface {
	Update(snap interface{})
}

// HACK: tightly couple. Will refactor later — fine for tonight.
var globalMarketState *market.State

func SetMarketState(s *market.State) { globalMarketState = s }


var globalIntents chan<- shared.OrderIntent

func SetIntents(c chan<- shared.OrderIntent) { globalIntents = c }
