#!/bin/sh
# Print the digests of images that all have one tag, as one line of JSON, or {} when one of
# them does not have it.
#
#   scripts/find-images.sh <tag> <key>=<image>...
#
#   {"agent":{"index":"sha256:…","amd64":"sha256:…","arm64":"sha256:…"},…,"revision":"…"}
#
# The revision is the commit in the last image's label. A tag that the registry does not
# have is no error. Any other failure is one, as the tag may be there.
set -eu

tag=${1:?usage: find-images.sh <tag> <key>=<image>...}
shift
err=$(mktemp)
trap 'rm -f "$err"' EXIT

found='{}'
for arg in "$@"; do
	image=${arg#*=}
	text=$(docker buildx imagetools inspect "$image:$tag" 2>"$err") || {
		cat "$err" >&2
		case $(cat "$err") in
		*"$image:$tag: not found"*) echo '{}'; exit 0 ;;
		esac
		echo "find-images: run this job again: the look-up of $image:$tag failed" >&2
		exit 1
	}
	index=$(printf '%s\n' "$text" | awk '/^Digest:/ { print $2; exit }')
	raw=$(docker buildx imagetools inspect --raw "$image@$index")
	found=$(printf '%s' "$raw" | jq -ce --argjson found "$found" --arg key "${arg%%=*}" --arg index "$index" '
		(.manifests | map({(.platform.architecture): .digest}) | add) as $of
		| select($of.amd64 and $of.arm64)
		| $found + {($key): {index: $index, amd64: $of.amd64, arm64: $of.arm64}}') || {
		echo "find-images: $image:$tag is not an index of an amd64 and an arm64 image" >&2
		exit 1
	}
done

config=$(docker buildx imagetools inspect --format '{{json .Image}}' "$image@$index")
printf '%s' "$config" | jq -c --argjson found "$found" '
	$found + {revision: (.["linux/amd64"].config.Labels["org.opencontainers.image.revision"] // "an earlier commit")}'
