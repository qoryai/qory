package cmd

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"sync"

	"github.com/qoryai/forager/contracts"
	integrations "github.com/qoryai/integrations/contracts"
	"github.com/qoryai/qory/internal/render"
)

// foragerRuntime is one runtime of Forager's runtime list: its name, its title, the
// program's name as a person reads it, its fixed variables, the values Forager sets in
// every launch of it, by name, and its agent variables, the names it sets in the
// processes it starts to mark them as run by an agent. Only these four members are read,
// by exact case.
type foragerRuntime struct {
	Name           string            `json:"name,case:strict"`
	Title          string            `json:"title,case:strict"`
	Fixed          map[string]string `json:"fixed,case:strict"`
	AgentVariables []string          `json:"agent_variables,case:strict"`
}

// foragerList is Forager's runtime list, the contract's runtimes.json, in its order:
// the runtimes Forager ships a descriptor for.
var foragerList = sync.OnceValues(func() ([]foragerRuntime, error) {
	return readRuntimeList(func() ([]byte, error) { return fs.ReadFile(contracts.FS, "runtimes.json") })
})

// textRuntimeListUnread is the error of a runtime list that does not read, with its cause.
const textRuntimeListUnread = "Install qory again: its list of runtimes can't be read.\n%w"

// readRuntimeList reads the runtime list that read returns, as [readForagerList] does. An
// error of either is wrapped once in [textRuntimeListUnread].
func readRuntimeList(read func() ([]byte, error)) ([]foragerRuntime, error) {
	b, err := read()
	if err == nil {
		var list []foragerRuntime
		if list, err = readForagerList(b); err == nil {
			return list, nil
		}
	}
	return nil, fmt.Errorf(textRuntimeListUnread, err)
}

// readForagerList reads b, a runtimes.json, as [foragerList] has it. A member of a
// runtime object that [foragerRuntime] does not define is not read. A runtime object
// whose must_understand lists such a member, or is not a list of JSON Pointers, is an
// error, which contains the runtime's place in the list.
func readForagerList(b []byte) ([]foragerRuntime, error) {
	var list struct {
		Runtimes []json.RawMessage `json:"runtimes,case:strict"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("runtimes.json: %w", err)
	}
	out := make([]foragerRuntime, 0, len(list.Runtimes))
	for i, raw := range list.Runtimes {
		if err := integrations.CheckMustUnderstand(raw, foragerRuntime{}); err != nil {
			return nil, fmt.Errorf("runtimes.json: runtime %d: %w", i+1, err)
		}
		var rt foragerRuntime
		if err := json.Unmarshal(raw, &rt); err != nil {
			return nil, fmt.Errorf("runtimes.json: runtime %d: %w", i+1, err)
		}
		out = append(out, rt)
	}
	return out, nil
}

// agentVariables is the session's [qoryInputs.AgentVariables]: the agent variables of
// every runtime in Forager's runtime list, see [agentVariablesOf]. A test replaces it
// with SetAgentVariablesFrom.
var agentVariables = func() ([]string, error) { return agentVariablesFrom(foragerList) }

// agentVariablesFrom is [agentVariablesOf] of the runtime list that list returns, or its
// error.
func agentVariablesFrom(list func() ([]foragerRuntime, error)) ([]string, error) {
	l, err := list()
	if err != nil {
		return nil, err
	}
	return agentVariablesOf(l), nil
}

// agentVariablesOf is the agent variables of every runtime of list, sorted, each name
// once, in a new list; [] when no runtime has any. It covers every runtime, not only the
// run's, since a process can inherit the variables of the runtime that started it.
func agentVariablesOf(list []foragerRuntime) []string {
	out := []string{}
	for _, rt := range list {
		out = append(out, rt.AgentVariables...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// runtimeTitle is the name of rt's program as a person reads it: the title in Forager's
// runtime list, see [foragerList], when the list has one for rt, or else rt's
// [render.TitleOf], also when the list does not read.
func runtimeTitle(rt render.Runtime) string {
	return runtimeTitleIn(foragerList, rt)
}

// runtimeTitleIn is [runtimeTitle] with the runtime list that list returns.
func runtimeTitleIn(list func() ([]foragerRuntime, error), rt render.Runtime) string {
	l, _ := list()
	for _, d := range l {
		if d.Name == rt.Name() && d.Title != "" {
			return d.Title
		}
	}
	return render.TitleOf(rt)
}

// foragerFixed is the fixed variables of the runtime name in Forager's runtime list,
// NAME=value sorted by name; none for a runtime that has none or is not in the list.
func foragerFixed(name string) ([]string, error) {
	list, err := foragerList()
	if err != nil {
		return nil, err
	}
	for _, rt := range list {
		if rt.Name == name {
			var out []string
			for _, n := range slices.Sorted(maps.Keys(rt.Fixed)) {
				out = append(out, n+"="+rt.Fixed[n])
			}
			return out, nil
		}
	}
	return nil, nil
}
