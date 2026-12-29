package hostrun_test

import (
	"testing"
	"time"

	"github.com/qoryai/qory/internal/hostrun"
)

// TestLimitText has the limits that qory shows.
func TestLimitText(t *testing.T) {
	for limit, want := range map[time.Duration]string{
		5 * time.Minute: "5 minutes", time.Minute: "1 minute", time.Hour: "60 minutes", 90 * time.Second: "90 seconds", time.Second: "1 second",
	} {
		if got := hostrun.LimitText(limit); got != want {
			t.Errorf("%s is %q, want %q", limit, got, want)
		}
	}
}
