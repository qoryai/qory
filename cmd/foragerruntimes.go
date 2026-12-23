package cmd

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtimelist"
)

// foragerRuntime is one runtime of Forager's runtime list, as [runtimelist.Runtime] reads
// it.
type foragerRuntime = runtimelist.Runtime

// limitsIn is the limits of the runtime name in the runtime list that list returns; nil
// when the list has none for it, also when the list does not read: it is compiled into
// qory, and TestForagerAndQoryListTheSameRuntimes reads it.
func limitsIn(list func() ([]foragerRuntime, error), name string) *runtimelist.Limits {
	l, _ := list()
	for _, rt := range l {
		if rt.Name == name {
			return rt.Limits
		}
	}
	return nil
}

// foragerList is Forager's runtime list, [runtimelist.Forager].
var foragerList = runtimelist.Forager

// readRuntimeList reads the runtime list that read returns, see [runtimelist.From].
func readRuntimeList(read func() ([]byte, error)) ([]foragerRuntime, error) {
	return runtimelist.From(read)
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

// withShellCallCap is l with the shell-call cap of limits, the runtime's limits in
// Forager's runtime list: the variable limits.shell_call_setting set to
// limits.shell_call_max_ms, a fixed variable, in place of a variable of that name in l.
// The descriptor is the one source of the cap. l is returned as it is when the runtime
// has no cap or no variable that sets it.
func withShellCallCap(l render.Launch, limits *runtimelist.Limits) render.Launch {
	if limits == nil || limits.ShellCallSetting == "" || limits.ShellCallMaxMS == nil {
		return l
	}
	same := func(kv string) bool { n, _, _ := strings.Cut(kv, "="); return n == limits.ShellCallSetting }
	l.Fixed = append(slices.DeleteFunc(slices.Clone(l.Fixed), same), limits.ShellCallSetting+"="+strconv.FormatInt(*limits.ShellCallMaxMS, 10))
	slices.Sort(l.Fixed)
	l.Defaults = slices.DeleteFunc(slices.Clone(l.Defaults), same)
	return l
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
