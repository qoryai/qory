package parsers_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/images/agent/parsers"
)

// TestTheDockerfileHasTheSameList compares what stands in the Dockerfile and in this package.
func TestTheDockerfileHasTheSameList(t *testing.T) {
	b, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(b)
	const fix = "Make images/agent/Dockerfile and images/agent/parsers/parsers.go the same"

	var copied []parsers.Wasm
	for _, m := range regexp.MustCompile(`(?m)^ && cp node_modules/(\S+\.wasm) grammars/(\S+)`).FindAllStringSubmatch(dockerfile, -1) {
		copied = append(copied, parsers.Wasm{From: m[1], To: m[2]})
	}
	if !slices.Equal(copied, parsers.Grammars) {
		t.Errorf("%s: the Dockerfile copies %v, and Grammars is %v.", fix, copied, parsers.Grammars)
	}

	arg := func(name string) string {
		m := regexp.MustCompile(`(?m)^ARG ` + name + `=(\S+)$`).FindStringSubmatch(dockerfile)
		if m == nil {
			t.Fatalf("the Dockerfile has no %s", name)
		}
		return m[1]
	}
	if sum := arg("SWIFT_GRAMMAR_SHA256"); sum != parsers.SwiftSHA256 {
		t.Errorf("%s: the sum of Swift is %s and %s.", fix, sum, parsers.SwiftSHA256)
	}
	m := regexp.MustCompile(`(?m)^ADD (\S+/tree-sitter-swift\.wasm) `).FindStringSubmatch(dockerfile)
	if m == nil {
		t.Fatal("the Dockerfile adds no Swift grammar")
	}
	if url := strings.ReplaceAll(m[1], "${SWIFT_GRAMMAR_VERSION}", arg("SWIFT_GRAMMAR_VERSION")); url != parsers.SwiftURL {
		t.Errorf("%s: the address of Swift is %s and %s.", fix, url, parsers.SwiftURL)
	}
	if !strings.Contains(dockerfile, "/opt/qory/parsers/grammars/"+parsers.Swift+"\n") {
		t.Errorf("%s: the Dockerfile does not copy %s.", fix, parsers.Swift)
	}
}
