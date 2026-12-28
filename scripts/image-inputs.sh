#!/bin/sh
# Print the tag of the agent, agent-docker and prebuild images built from what a commit has
# in the current month: inputs-<id>-<YYYY-MM>, in UTC.
#
#   FETCH_IMAGE=... NODE_IMAGE=... scripts/image-inputs.sh <commit>
#
# The id is a hash of everything that goes into the three images or into a project's image:
# the files that git has at the commit under the paths below, without the Go tests, and the
# values of the build arguments. The commit and the version are not in it. The month is in
# the tag, so the first publish of a month builds the images again, and each project's image
# after them, which then gets the newest versions of the packages that Qory adds, such as
# ffmpeg. A path that the commit does not have is an error: without it, a change there would
# not change the id.
set -eu

commit=${1:?usage: image-inputs.sh <commit>}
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
month=$(date -u +%Y-%m)
echo "inputs-$id-$month"
