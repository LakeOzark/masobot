package shared

import "time"

// StartOfTodayCDT returns the unix timestamp of midnight CDT today.
//
// Used as a default budgetResetTs for strategies that want their daily
// budget / kill-switch window to:
//   - survive process restarts within the same day, and
//   - auto-roll at midnight CDT.
//
// Previously strategies used time.Now().Unix() in their constructors, which
// meant every restart reset the per-coin loss counters and budgets —
// defeating the sudden-death kill switches.
func StartOfTodayCDT() int64 {
	cdt := time.FixedZone("CDT", -5*3600)
	now := time.Now().In(cdt)
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, cdt)
	return midnight.Unix()
}
