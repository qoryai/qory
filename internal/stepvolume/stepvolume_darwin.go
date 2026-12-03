package stepvolume

import "context"

// volumeDir is the folder where the disk image in cache is mounted, see [attach].
func volumeDir(ctx context.Context, cache string) (string, error) { return attach(ctx, cache) }
