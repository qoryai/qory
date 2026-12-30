package hostrun

import (
	"fmt"
	"time"
)

// LimitText is limit, whole seconds, as a line for a person has it: "5 minutes", "1 minute" or
// "90 seconds".
func LimitText(limit time.Duration) string {
	n, unit := limit/time.Second, "second"
	if limit%time.Minute == 0 {
		n, unit = limit/time.Minute, "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}
