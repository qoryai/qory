package commitcopy

import (
	"path/filepath"

	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/worktree"
)

// Of is a [Copy] for a clone of checkout that the caller made at dir, a path with links
// resolved, such as the clone of a locked step; env is as in [Source]. run gets the folder of
// the copy, without a clone, so [Copy.Remove] and [RemoveLeft] remove what the commands made
// in Docker, and leave dir to the caller.
func Of(run foragerdir.Dir, dir, checkout string, env []string) (*Copy, error) {
	main, err := worktree.MemberMain(checkout)
	if err != nil {
		return nil, err
	}
	folder, err := makeFolder(run)
	if err != nil {
		return nil, err
	}
	return &Copy{Dir: dir, Env: environment(env, movesOf(env, checkout, main, dir), dir, filepath.Base(folder)), folder: folder}, nil
}
