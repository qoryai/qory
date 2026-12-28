package cmd

import "time"

// SetLoginPause makes qory apiary login wait d before it sends a request again, and
// returns what restores the default.
func SetLoginPause(d time.Duration) func() {
	before := loginPause
	loginPause = d
	return func() { loginPause = before }
}
