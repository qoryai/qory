package pushcheck

import "time"

// SetTimes sets how long one check and its fetch may take, and returns what sets them back.
func SetTimes(budget, fetch time.Duration) func() {
	oldBudget, oldFetch := Budget, fetchWait
	Budget, fetchWait = budget, fetch
	return func() { Budget, fetchWait = oldBudget, oldFetch }
}

// SetEngineWait sets how long one engine command may take, and returns what sets it back.
func SetEngineWait(d time.Duration) func() {
	old := engineWait
	engineWait = d
	return func() { engineWait = old }
}
