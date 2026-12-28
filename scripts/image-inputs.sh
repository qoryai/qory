#!/bin/sh
# Print the tag of the agent, agent-docker and prebuild images built from what a commit has,
# with the Debian packages of one week: inputs-<id>-<the snapshot's day>, such as
# inputs-<id>-20261228.
#
#   DEBIAN_SNAPSHOT=... FETCH_IMAGE=... NODE_IMAGE=... scripts/image-inputs.sh <commit>
#
# The id is a hash of everything that goes into the three images or into a project's image:
# the files that git has at the commit under the paths below, without the Go tests, and the
# values of the build arguments. The commit and the version are not in it. DEBIAN_SNAPSHOT
# is what scripts/debian-snapshot.sh prints. Its day is in the tag, so the first publish of
# a week builds the images again, with Debian's newer packages. A path that the commit does
# not have is an error: without it, a change there would not change the id.
set -eu

commit=${1:?usage: image-inputs.sh <commit>}
snapshot=${DEBIAN_SNAPSHOT:?set it to the value that the images are built with}
inputs="FETCH_IMAGE=${FETCH_IMAGE:?set it to the value that the images are built with}
NODE_IMAGE=${NODE_IMAGE:?set it to the value that the images are built with}"

for path in images/agent images/agent-docker images/prebuild \
	internal/devcontainer internal/prebuild internal/pool/prebuild/step.go; do
	files=$(git ls-tree -r --full-tree "$commit" -- "$path" | grep -v -e '_test\.go$' -e '/testdata/') || {
		echo "image-inputs: correct the paths in scripts/image-inputs.sh: $commit has no $path" >&2
		exit 1
	}
	inputs="$inputs
$files"
done

id=$(printf '%s\n' "$inputs" | git hash-object --stdin)
echo "inputs-$id-${snapshot%T*}"
