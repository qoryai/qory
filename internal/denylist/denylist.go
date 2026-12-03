// Package denylist matches a variable's name against Forager's deny list, the forager/v1
// contract's denied-variables.json: the variables a run leaves out of a harness's
// values, such as PATH, LD_PRELOAD and the *_PROXY names. Every package that checks a
// name against that list reads it here.
package denylist

import (
	"slices"
	"strings"
	"sync"

	"github.com/qoryai/forager/contracts"
)

// List is Forager's deny list, read once. A caller reads its slices and does not write
// to them.
var List = sync.OnceValues(contracts.DeniedVariables)

// Denied reports whether a name or a pattern of the deny list, in which * matches any
// run of characters, matches the whole of name, regardless of case. Its forge tokens
// and model keys are not matched here.
func Denied(name string) (bool, error) {
	d, err := List()
	if err != nil {
		return false, err
	}
	upper := strings.ToUpper(name)
	return slices.ContainsFunc(d.Names, func(n string) bool { return strings.ToUpper(n) == upper }) ||
		slices.ContainsFunc(d.Patterns, func(p string) bool { return glob(strings.ToUpper(p), upper) }), nil
}

// Credential reports whether name is a forge token's or a model key's variable of the
// deny list, such as GH_TOKEN or ANTHROPIC_API_KEY, regardless of case.
func Credential(name string) (bool, error) {
	d, err := List()
	if err != nil {
		return false, err
	}
	equal := func(n string) bool { return strings.EqualFold(n, name) }
	return slices.ContainsFunc(d.ForgeTokens, equal) || slices.ContainsFunc(d.ModelKeys, equal), nil
}

// glob reports whether pattern, in which * matches any run of characters, the empty run
// included, matches the whole of name.
func glob(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	name = name[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(name, part)
		if i < 0 {
			return false
		}
		name = name[i+len(part):]
	}
	return len(name) >= len(last) && strings.HasSuffix(name, last)
}
