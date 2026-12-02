package config

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/contracts"

	"github.com/qoryai/qory/internal/exports"
)

// AgentPrefix is the prefix, in exact case, of the name of a variable that a walled run
// passes into the agent's container, where the variable has its name with the prefix
// removed once: AGENT_X reaches the agent as X, and AGENT_AGENT_X as AGENT_X.
const AgentPrefix = "AGENT_"

// AgentFault is why a walled run refuses the name of a variable that it would pass into
// the agent's container, see [CheckAgentName].
type AgentFault int

// The faults of a name with [AgentPrefix].
const (
	// AgentNameFine is a name the agent's container may get, or a name without the prefix.
	AgentNameFine AgentFault = iota
	// AgentNameEmpty is the prefix alone.
	AgentNameEmpty
	// AgentNameInvalid is a name whose rest is not a variable's name.
	AgentNameInvalid
	// AgentNameForagers is a name whose rest is Forager's: [ForagersOwn], or a name or
	// a pattern of the deny list.
	AgentNameForagers
	// AgentNameForgeToken is a name whose rest is a forge token's variable of the deny list.
	AgentNameForgeToken
	// AgentNameModelKey is a name whose rest is a model key's variable of the deny list.
	AgentNameModelKey
)

// The words that the refusals of a name with [AgentPrefix] share, in --env and in
// wall.env: an example name, the shape of the rest, why a forge token and a model key are
// refused, and where they go on a run without a run key. A run given a run key refuses a
// gateway section in forager.yaml, so the place is for the other runs only.
const (
	TextAgentExample    = "such as AGENT_MAPS_KEY"
	TextAgentShape      = "after AGENT_ use A-Z, a-z, 0-9 and _, not a digit first"
	TextForgeTokenWay   = "the gateway gives the agent its forge token"
	TextModelKeyWay     = "the gateway gives the agent its model key"
	TextForgeTokenPlace = "Without a run key, define the token under gateway.credentials in " + ForagerFileName + "."
	TextModelKeyPlace   = "Without a run key, define a model key under gateway.credentials in " + ForagerFileName + "."
)

// deniedList is Forager's deny list, the contract's denied-variables.json, read once.
var deniedList = sync.OnceValues(contracts.DeniedVariables)

// Denied reports whether a name or a pattern of Forager's deny list, in which * matches
// any run of characters, matches the whole of name, regardless of case. Its forge tokens
// and model keys are not matched here.
func Denied(name string) (bool, error) {
	d, err := deniedList()
	if err != nil {
		return false, err
	}
	upper := strings.ToUpper(name)
	return slices.ContainsFunc(d.Names, func(n string) bool { return strings.ToUpper(n) == upper }) ||
		slices.ContainsFunc(d.Patterns, func(p string) bool { return glob(strings.ToUpper(p), upper) }), nil
}

// CheckAgentName is the name a walled run's variable, name, has in the agent's
// container, and why the run refuses it. A name without [AgentPrefix] in exact case is
// returned as it is, and is fine. Of one with the prefix, the rest after the prefix is
// returned, and checked as the agent's container would get it: the prefix alone, a rest
// that is not a variable's name, a rest that is [ForagersOwn] or that the deny list
// matches regardless of case, its forge tokens and model keys included, are refused.
func CheckAgentName(name string) (string, AgentFault, error) {
	rest, ok := strings.CutPrefix(name, AgentPrefix)
	switch {
	case !ok:
		return name, AgentNameFine, nil
	case rest == "":
		return rest, AgentNameEmpty, nil
	case !envName.MatchString(rest):
		return rest, AgentNameInvalid, nil
	case ForagersOwn(rest):
		return rest, AgentNameForagers, nil
	}
	d, err := deniedList()
	if err != nil {
		return rest, AgentNameFine, err
	}
	equal := func(n string) bool { return strings.EqualFold(n, rest) }
	switch {
	case slices.ContainsFunc(d.ForgeTokens, equal):
		return rest, AgentNameForgeToken, nil
	case slices.ContainsFunc(d.ModelKeys, equal):
		return rest, AgentNameModelKey, nil
	}
	denied, err := Denied(rest)
	if err != nil || !denied {
		return rest, AgentNameFine, err
	}
	return rest, AgentNameForagers, nil
}

// agentNameRefused is the refusal of wall.env[i], name, in the file at path, when
// [CheckAgentName] refuses it, else nil. A refusal contains names, never a value.
func agentNameRefused(path string, i int, name string) error {
	rest, fault, err := CheckAgentName(name)
	if err != nil {
		return err
	}
	where := "wall.env is in " + exports.HidePath(path) + "."
	shown, rest := accesskey.ShownName(name, false), accesskey.ShownName(rest, false)
	switch fault {
	case AgentNameEmpty:
		return exports.Refuse(fmt.Sprintf("Remove wall.env[%d], or add a name after %s in it, %s.", i, AgentPrefix, TextAgentExample), "It is "+AgentPrefix+" alone.", where)
	case AgentNameInvalid:
		return exports.Refuse(fmt.Sprintf("Rename wall.env[%d]: %s.", i, TextAgentShape), "It is "+shown+".", where)
	case AgentNameForagers:
		return exports.Refuse(fmt.Sprintf("Remove wall.env[%d].", i), fmt.Sprintf("It is %s, and wall.env never sets %s.", shown, rest), where)
	}
	return credentialInWallEnv(i, shown, fault, where)
}

// WallEnvCredential is the refusal of wall.env[i], name, in the file at path, when name
// has no [AgentPrefix] and the agent's container would get it only as a forge token or a
// model key of the deny list, which the gateway gives the agent; else nil. A
// walled run whose setup container gets name has Forager's own line for it instead. The
// refusal is [agentNameRefused]'s for the name with the prefix, citing name as it is.
func WallEnvCredential(path string, i int, name string) error {
	_, fault, err := CheckAgentName(AgentPrefix + name)
	if err != nil {
		return err
	}
	return credentialInWallEnv(i, accesskey.ShownName(name, false), fault, "wall.env is in "+exports.HidePath(path)+".")
}

// credentialInWallEnv is the refusal of wall.env[i], shown, for fault [AgentNameForgeToken]
// or [AgentNameModelKey], with where as its last line; nil for another fault.
func credentialInWallEnv(i int, shown string, fault AgentFault, where string) error {
	switch fault {
	case AgentNameForgeToken:
		return exports.Refuse(fmt.Sprintf("Remove wall.env[%d].", i), "It is "+shown+", and "+TextForgeTokenWay+".", TextForgeTokenPlace, where)
	case AgentNameModelKey:
		return exports.Refuse(fmt.Sprintf("Remove wall.env[%d].", i), "It is "+shown+", and "+TextModelKeyWay+".", TextModelKeyPlace, where)
	}
	return nil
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
