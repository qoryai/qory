package prebuild

import (
	"testing"
	"time"
)

// ShortenGrace sets [grace] and [cleanWait] to d for the test.
func ShortenGrace(t *testing.T, d time.Duration) {
	oldGrace, oldClean := grace, cleanWait
	grace, cleanWait = d, 10*d
	t.Cleanup(func() { grace, cleanWait = oldGrace, oldClean })
}

// SetLocalBundles makes paths the files where the system the build runs on keeps its
// authorities, for the test.
func SetLocalBundles(t *testing.T, paths ...string) {
	old := localBundles
	localBundles = func() []string { return paths }
	t.Cleanup(func() { localBundles = old })
}

// SetShimProgram makes path the program the docker shim's link names, for the test.
func SetShimProgram(t *testing.T, path string) {
	old := shimProgram
	shimProgram = func() (string, error) { return path, nil }
	t.Cleanup(func() { shimProgram = old })
}

// ToolsDockerfile is the Dockerfile of the tools step for the wall user user, uid:gid,
// which adds node from the context when copyNode is set.
func ToolsDockerfile(base, kind, user string, copyNode bool) string {
	u, err := parseUser(user)
	if err != nil {
		panic(err)
	}
	return toolsDockerfile(base, toolsBase(kind), u, copyNode)
}

// WriteToolsContext writes the tools step's build context for the wall user user, uid:gid,
// to the new folder dir, as the build does.
func WriteToolsContext(dir, base, kind, user, parsers, node string, copyNode bool) error {
	u, err := parseUser(user)
	if err != nil {
		return err
	}
	return writeToolsContext(dir, base, toolsBase(kind), u, parsers, node, copyNode)
}

// NodeLink is [nodeLink].
func NodeLink(at string) string { return nodeLink(at) }

// DockerPins is the Docker engine and Compose plugin versions and sums the tools step
// installs, by the name of the ARG of images/agent-docker/Dockerfile that has the same
// value.
var DockerPins = map[string]string{
	"DOCKER_VERSION":       dockerVersion,
	"DOCKER_SHA256_AMD64":  dockerAMD64Sum,
	"DOCKER_SHA256_ARM64":  dockerARM64Sum,
	"COMPOSE_VERSION":      composeVersion,
	"COMPOSE_SHA256_AMD64": composeAMD64Sum,
	"COMPOSE_SHA256_ARM64": composeARM64Sum,
}
