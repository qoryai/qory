package pushcheck

import "time"

// SetEngineWait sets how long one engine command may take, and returns what sets it back.
func SetEngineWait(d time.Duration) func() {
	old := engineWait
	engineWait = d
	return func() { engineWait = old }
}
