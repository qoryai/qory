package cmd

import (
	"strings"

	"github.com/qoryai/qory/internal/config"
)

// allowedDefaults is the harness's defaults, NAME=value, without the ones whose name
// Forager's deny list matches, regardless of case, see [config.Denied]: what a run takes
// of them.
func allowedDefaults(defaults []string) ([]string, error) {
	var out []string
	for _, kv := range defaults {
		name, _, _ := strings.Cut(kv, "=")
		denied, err := config.Denied(name)
		if err != nil {
			return nil, err
		}
		if !denied {
			out = append(out, kv)
		}
	}
	return out, nil
}
