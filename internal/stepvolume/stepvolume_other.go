//go:build !darwin

package stepvolume

import "context"

// volumeDir is "": off macOS there is no disk image, and a volume that ignores case keeps
// the stop of each step.
func volumeDir(context.Context, string) (string, error) { return "", nil }
