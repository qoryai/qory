package codex

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/render"
)

// ReadSettings is the file [ReadRulesName] of a walled read run's home: Codex execpolicy
// rules, one prefix_rule that allows each command of p.Commands, then one that forbids
// each command of p.Denied. Codex reads the rules from its home, so settings and shown
// are not used.
//
// shortcut: Codex's rules state commands alone, and a walled run starts Codex with its
// sandbox off, so nothing here denies an edit of p.NoEdit or a command that no rule
// forbids; the read-only mount of the checkout and the wall are the limit. Replace it
// when Codex can state folders, or a decision for every other command, in its rules.
func (codex) ReadSettings(_ map[string]any, _ string, p render.ReadPlaces) ([]byte, error) {
	var out bytes.Buffer
	for _, command := range p.Commands {
		fmt.Fprintf(&out, "prefix_rule(pattern=[%s], decision=\"allow\")\n", pattern(command))
	}
	for _, command := range p.Denied {
		fmt.Fprintf(&out, "prefix_rule(pattern=[%s], decision=\"forbidden\", justification=%s)\n",
			pattern(command), strconv.Quote("read run: "+strings.Join(command, " ")+" is denied"))
	}
	return out.Bytes(), nil
}

// pattern is the words of command as the items of a prefix_rule's pattern.
func pattern(command []string) string {
	words := make([]string, len(command))
	for i, w := range command {
		words[i] = strconv.Quote(w)
	}
	return strings.Join(words, ", ")
}
