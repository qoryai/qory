package cmd

import (
	"strings"

	"github.com/qoryai/qory/internal/integration"
)

// changeNouns finds an integration's words for a change request of kind at system, nil
// for none, as [config.Forager.ChangeNoun] does. A nil changeNouns finds none.
type changeNouns func(system, kind string) *integration.Noun

// one is the word for one change request of kind at system: the integration's, or
// "change request" when no described integration has one.
func (n changeNouns) one(system, kind string) string {
	if n == nil {
		return integration.ChangeWord(nil, 1)
	}
	return integration.ChangeWord(n(system, kind), 1)
}

// upperFirst is s with its first letter in upper case, for a word that starts a line. A
// noun of an integration is lower-case letters a to z, spaces and hyphens.
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
