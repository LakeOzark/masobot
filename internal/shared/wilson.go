package shared

import "math"

// WilsonLB returns the 95% Wilson lower bound on a binomial proportion.
// Used as the v3 gate: a strategy may run only if WilsonLB > break_even.
// Conservative — accounts for small-sample uncertainty.
// At 100% WR over 50 fires: WilsonLB ≈ 92.9%.
// At 90% WR over 100 fires: WilsonLB ≈ 82.9%.
func WilsonLB(wins, losses int, z float64) float64 {
	n := wins + losses
	if n == 0 {
		return 0
	}
	p := float64(wins) / float64(n)
	nf := float64(n)
	denom := 1.0 + z*z/nf
	center := p + z*z/(2*nf)
	margin := z * math.Sqrt((p*(1-p)+z*z/(4*nf))/nf)
	return (center - margin) / denom
}

// Wilson95LB is the common case (z=1.96).
func Wilson95LB(wins, losses int) float64 {
	return WilsonLB(wins, losses, 1.96)
}
