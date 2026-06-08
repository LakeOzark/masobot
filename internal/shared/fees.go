package shared

// KalshiFee returns the per-contract fee for a fill at given price.
// Maker/taker fees on Kalshi are roughly 7% × p × (1-p).
// At extreme prices (0.01, 0.99), fees are tiny ($0.0007).
// At mid prices (0.50), fees peak (~$0.0175).
// Source: Kalshi fee schedule + observed maker_fees_dollars from /portfolio/orders.
func KalshiFee(priceDollars float64) float64 {
	return 0.07 * priceDollars * (1.0 - priceDollars)
}
