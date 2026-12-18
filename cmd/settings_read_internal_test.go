package cmd

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// permissionsOf is the permissions of the settings JSON data.
func permissionsOf(t *testing.T, data string) map[string]any {
	t.Helper()
	var s struct {
		Permissions map[string]any `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	return s.Permissions
}

// hooksOffOf is the disableAllHooks of the settings JSON data, nil when it has none.
func hooksOffOf(t *testing.T, data string) any {
	t.Helper()
	var s map[string]any
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	return s["disableAllHooks"]
}

// autoModeOf is the disableAutoMode of the settings JSON data, nil when it has none.
func autoModeOf(t *testing.T, data string) any {
	t.Helper()
	var s map[string]any
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	return s["disableAutoMode"]
}

// The rules of a read run for the store's folder.
const (
	readStoreRule = "Read(//tmp/qory-artifacts/**)"
	editStoreRule = "Edit(//tmp/qory-artifacts/**)"
)

// The rules of a read run for qory destination clone and the folder of its clones.
const (
	destinationRule = "Bash(/qory/qory destination *)"
	readClonesRule  = "Read(//tmp/qory-destinations/**)"
)

// TestReadRulesLeaveNoWriteUnderTheCheckout is the settings of a read run whose composed
// settings allow every edit: an Edit rule that denies the checkout's path and /workspace
// is present, and a deny wins over any allow in Claude Code. The only edit qory allows is
// in the store, which lies outside both. The rules have no bare Edit or Write, which would
// remove the tool from the agent, also in the store.
func TestReadRulesLeaveNoWriteUnderTheCheckout(t *testing.T) {
	data, err := readRules(map[string]any{"permissions": map[string]any{"allow": []any{"Edit", "Write"}}}, "", "/home/a/co")
	if err != nil {
		t.Fatal(err)
	}
	p := permissionsOf(t, string(data))
	deny, _ := p["deny"].([]any)
	for _, rule := range []string{"Edit(//home/a/co/**)", "Edit(//workspace/**)", "NotebookEdit"} {
		if !slices.Contains(deny, any(rule)) {
			t.Errorf("deny %v has no %s", deny, rule)
		}
	}
	if slices.Contains(deny, any("Edit")) || slices.Contains(deny, any("Write")) {
		t.Errorf("deny %v removes a file tool", deny)
	}
	allow, _ := p["allow"].([]any)
	if want := []any{"Edit", "Write", "Bash(/qory/qory artifact *)", "Bash(/qory/qory run verdict *)", "Bash(/qory/qory work-item *)", destinationRule, readStoreRule, editStoreRule, readClonesRule}; !reflect.DeepEqual(allow, want) {
		t.Errorf("allow %v, want %v", allow, want)
	}
	for _, under := range []string{"/home/a/co", workspaceInWall} {
		if strings.HasPrefix(tempStoreDir+"/", under+"/") {
			t.Errorf("the store %s lies under %s", tempStoreDir, under)
		}
	}
}

// TestReadRulesOpenTheStoreToAComposedBlock is settings with
// blockReadsOutsideWorkingDirectories, as a composed module sets it: the key stays, the
// store joins the directories the file lists, once, and a value that is no array stops
// the run.
func TestReadRulesOpenTheStoreToAComposedBlock(t *testing.T) {
	data, err := readRules(map[string]any{"permissions": map[string]any{
		"blockReadsOutsideWorkingDirectories": true,
		"additionalDirectories":               []any{"/data", "/tmp/qory-artifacts"},
	}}, "", "/co")
	if err != nil {
		t.Fatal(err)
	}
	p := permissionsOf(t, string(data))
	if p["blockReadsOutsideWorkingDirectories"] != true {
		t.Errorf("the block is gone: %v", p)
	}
	if got, want := p["additionalDirectories"], []any{"/data", "/tmp/qory-artifacts", "/tmp/qory-destinations"}; !reflect.DeepEqual(got, want) {
		t.Errorf("additionalDirectories %v, want %v", got, want)
	}
	_, err = readRules(map[string]any{"permissions": map[string]any{"additionalDirectories": "/data"}}, "", "/co")
	if want := "set permissions.additionalDirectories in the Claude Code settings to a JSON array: a run of a read workflow adds rules to it, so the run does not start"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// TestReadRulesEscapeTheCheckoutsPath is a checkout whose path contains the characters
// of a gitignore pattern. The rule matches that path, as Claude Code 2.1.316 reads it: a
// [, ] and * escaped, a backslash written as four, and a ? left as a pattern, which also
// matches any other character there. The checkout at /workspace has one rule.
func TestReadRulesEscapeTheCheckoutsPath(t *testing.T) {
	if got, want := readDeny(`/a[1]/b*c?d\e`), []string{"NotebookEdit", `Edit(//a\[1\]/b\*c?d\\\\e/**)`, "Edit(//workspace/**)"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := readDeny("/workspace"), []string{"NotebookEdit", "Edit(//workspace/**)"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestReadAllowOpensOnlyTheCommandsOfAWorkItem is the Bash rules of a read run: one for
// each group of work item commands, and one for qory destination. No rule opens the helper as a whole, because its
// hidden verbs, such as run exec, start any program past dontAsk. Each rule leads to a
// command that exists and is not hidden.
func TestReadAllowOpensOnlyTheCommandsOfAWorkItem(t *testing.T) {
	var got []string
	for _, rule := range readAllow() {
		if strings.HasPrefix(rule, "Bash") {
			got = append(got, rule)
		}
	}
	want := []string{"Bash(/qory/qory artifact *)", "Bash(/qory/qory run verdict *)", "Bash(/qory/qory work-item *)", destinationRule}
	if !slices.Equal(got, want) {
		t.Errorf("Bash rules %q, want %q", got, want)
	}
	for _, bare := range []string{"Bash", "Bash(*)", "Bash(/qory/qory *)", "Bash(/qory/qory:*)", "Bash(/qory/qory)"} {
		if slices.Contains(readAllow(), bare) {
			t.Errorf("readAllow has %s", bare)
		}
	}
	root := Root()
	for _, verbs := range [][]string{{"artifact"}, {"run", "verdict"}, {"work-item"}, {"destination"}} {
		c, rest, err := root.Find(verbs)
		if err != nil || len(rest) != 0 || c.Hidden || c.Name() != verbs[len(verbs)-1] {
			t.Errorf("%v finds %s, rest %q, hidden %v, %v", verbs, c.Name(), rest, c.Hidden, err)
		}
	}
}

// TestInlineSettingsAddsTheReadRules is the settings of a read workflow's run: the
// file's permissions get NotebookEdit and an Edit rule for the checkout and for
// /workspace in deny, and a Bash rule for each command of a work item and for qory
// destination, a Read and an Edit rule for the store, and a Read rule for the folder of
// the clones in allow, each once, after the rules the file has, both folders in additionalDirectories,
// defaultMode dontAsk in place of the file's, and disableBypassPermissionsMode disable,
// with disableAutoMode disable in place of the file's allow; every other key stays, < > &
// as they are. Settings the launch passes as
// JSON get the same, and a launch with no settings gets --settings with the rules alone.
func TestInlineSettingsAddsTheReadRules(t *testing.T) {
	content := `{"model": "a-model", "disableAutoMode": "allow", "hooks": {"Stop": "a && b <c>"}, "permissions": {"allow": ["WebSearch", "Bash(/qory/qory artifact *)"], "deny": ["Bash", "Write"], "defaultMode": "acceptEdits"}}`
	home, file := settingsHome(t, content)
	got, err := inlineSettings("--settings", []string{"--settings", file}, []string{"-p", "hi"}, home, "/co", nil, false)
	if err != nil || len(got) != 4 || got[0] != "--settings" || !slices.Equal(got[2:], []string{"-p", "hi"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	p := permissionsOf(t, got[1])
	want := map[string]any{
		"allow":       []any{"WebSearch", "Bash(/qory/qory artifact *)", "Bash(/qory/qory run verdict *)", "Bash(/qory/qory work-item *)", destinationRule, readStoreRule, editStoreRule, readClonesRule},
		"deny":        []any{"Bash", "Write", "NotebookEdit", "Edit(//co/**)", "Edit(//workspace/**)"},
		"defaultMode": "dontAsk",

		"disableBypassPermissionsMode": "disable",
		"additionalDirectories":        []any{"/tmp/qory-artifacts", "/tmp/qory-destinations"},
	}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("permissions %v, want %v", p, want)
	}
	if !strings.Contains(got[1], `"model": "a-model"`) || !strings.Contains(got[1], `"Stop": "a && b <c>"`) {
		t.Errorf("the other keys changed:\n%s", got[1])
	}
	if autoMode := autoModeOf(t, got[1]); autoMode != "disable" {
		t.Errorf("disableAutoMode %v, want disable", autoMode)
	}

	got, err = inlineSettings("--settings", []string{"--settings=" + `{"model":"x"}`}, nil, home, "/co", nil, false)
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0], "--settings={") {
		t.Fatalf("JSON already: got %q, %v", got, err)
	}
	want = map[string]any{
		"allow":       []any{"Bash(/qory/qory artifact *)", "Bash(/qory/qory run verdict *)", "Bash(/qory/qory work-item *)", destinationRule, readStoreRule, editStoreRule, readClonesRule},
		"deny":        []any{"NotebookEdit", "Edit(//co/**)", "Edit(//workspace/**)"},
		"defaultMode": "dontAsk",

		"disableBypassPermissionsMode": "disable",
		"additionalDirectories":        []any{"/tmp/qory-artifacts", "/tmp/qory-destinations"},
	}
	if p := permissionsOf(t, strings.TrimPrefix(got[0], "--settings=")); !reflect.DeepEqual(p, want) {
		t.Errorf("JSON already: permissions %v, want %v", p, want)
	}
	if autoMode := autoModeOf(t, strings.TrimPrefix(got[0], "--settings=")); autoMode != "disable" {
		t.Errorf("JSON already: disableAutoMode %v, want disable", autoMode)
	}

	got, err = inlineSettings("--settings", []string{"--verbose"}, []string{"-p", "hi"}, home, "/co", nil, false)
	if err != nil || len(got) != 5 || !slices.Equal(got[:2], []string{"--verbose", "--settings"}) || !slices.Equal(got[3:], []string{"-p", "hi"}) {
		t.Fatalf("no settings: got %q, %v", got, err)
	}
	if p := permissionsOf(t, got[2]); !reflect.DeepEqual(p, want) {
		t.Errorf("no settings: permissions %v, want %v", p, want)
	}
	if autoMode := autoModeOf(t, got[2]); autoMode != "disable" {
		t.Errorf("no settings: disableAutoMode %v, want disable", autoMode)
	}
}

// TestInlineSettingsLeavesAWriteRunsSettings is the settings of an unwalled run that is not
// a read workflow's: the file's bytes, unchanged, and no --settings for a launch with none.
func TestInlineSettingsLeavesAWriteRunsSettings(t *testing.T) {
	content := `{"permissions": {"deny": ["Bash"]}}`
	home, file := settingsHome(t, content)
	got, err := inlineSettings("--settings", []string{"--settings", file}, nil, home, "", nil, false)
	if err != nil || !slices.Equal(got, []string{"--settings", content}) {
		t.Errorf("got %q, %v", got, err)
	}
	got, err = inlineSettings("--settings", []string{"--verbose"}, nil, home, "", nil, false)
	if err != nil || !slices.Equal(got, []string{"--verbose"}) {
		t.Errorf("no settings: got %q, %v", got, err)
	}
}

// TestInlineSettingsOfAWalledWriteSession is the settings of a walled session that writes:
// the file's permissions get defaultMode bypassPermissions in place of the file's and
// blockReadsOutsideWorkingDirectories false in place of the file's true, with allow and
// deny as they are and no disableBypassPermissionsMode, and disableAllHooks is false in
// place of the file's true; every other key stays, < > & as they are. Settings the launch
// passes as JSON get the same, and a launch with no settings gets --settings with those
// permissions and that key alone. Permissions that is no object, and settings of the
// launch that are no JSON object, stop the run with their lines.
func TestInlineSettingsOfAWalledWriteSession(t *testing.T) {
	content := `{"model": "a-model", "disableAllHooks": true, "hooks": {"Stop": "a && b <c>"}, "permissions": {"allow": ["WebSearch"], "deny": ["Read(./.env)"], "defaultMode": "dontAsk", "blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable"}}`
	home, file := settingsHome(t, content)
	got, err := inlineSettings("--settings", []string{"--settings", file}, []string{"-p", "hi"}, home, "", nil, true)
	if err != nil || len(got) != 4 || got[0] != "--settings" || !slices.Equal(got[2:], []string{"-p", "hi"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	want := map[string]any{"allow": []any{"WebSearch"}, "deny": []any{"Read(./.env)"}, "defaultMode": "bypassPermissions", "blockReadsOutsideWorkingDirectories": false}
	if p := permissionsOf(t, got[1]); !reflect.DeepEqual(p, want) {
		t.Errorf("permissions %v, want %v", p, want)
	}
	if !strings.Contains(got[1], `"model": "a-model"`) || !strings.Contains(got[1], `"Stop": "a && b <c>"`) {
		t.Errorf("the other keys changed:\n%s", got[1])
	}
	if hooksOff := hooksOffOf(t, got[1]); hooksOff != false {
		t.Errorf("disableAllHooks %v, want false", hooksOff)
	}

	got, err = inlineSettings("--settings", []string{"--settings=" + `{"model":"x","permissions":{"disableBypassPermissionsMode":"disable"}}`}, nil, home, "", nil, true)
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0], "--settings={") {
		t.Fatalf("JSON already: got %q, %v", got, err)
	}
	alone := map[string]any{"defaultMode": "bypassPermissions", "blockReadsOutsideWorkingDirectories": false}
	if p := permissionsOf(t, strings.TrimPrefix(got[0], "--settings=")); !reflect.DeepEqual(p, alone) || !strings.Contains(got[0], `"model": "x"`) || hooksOffOf(t, strings.TrimPrefix(got[0], "--settings=")) != false {
		t.Errorf("JSON already: %s", got[0])
	}

	got, err = inlineSettings("--settings", []string{"--verbose"}, []string{"-p", "hi"}, home, "", nil, true)
	if err != nil || len(got) != 5 || !slices.Equal(got[:2], []string{"--verbose", "--settings"}) || !slices.Equal(got[3:], []string{"-p", "hi"}) {
		t.Fatalf("no settings: got %q, %v", got, err)
	}
	var only map[string]any
	if err := json.Unmarshal([]byte(got[2]), &only); err != nil || !reflect.DeepEqual(only, map[string]any{"permissions": alone, "disableAllHooks": false}) {
		t.Errorf("no settings: %s, %v", got[2], err)
	}

	home, file = settingsHome(t, `{"permissions": []}`)
	_, err = inlineSettings("--settings", []string{"--settings", file}, nil, home, "", nil, true)
	if want := "set permissions in the Claude Code settings " + file + " to a JSON object: a walled run that writes sets the permission mode in it, so the run does not start"; err == nil || err.Error() != want || ExitCode(err) != ExitInput {
		t.Errorf("permissions that is no object: %v (exit %d), want %q", err, ExitCode(err), want)
	}
	_, err = inlineSettings("--settings", []string{"--settings", `{"a": 1} {}`}, nil, home, "", nil, true)
	if want := "pass one JSON object to --settings in harness.launch: a walled run that writes sets the permission mode in it, and the value is not one JSON object, so the run does not start"; err == nil || err.Error() != want || ExitCode(err) != ExitInput {
		t.Errorf("JSON of the launch: %v (exit %d), want %q", err, ExitCode(err), want)
	}
}

// TestInlineSettingsOfWalledLimitedSessionsKeepTheirRules is the settings of a walled read
// run, review session and check-writer session: the same as without the wall, with
// defaultMode dontAsk, disableBypassPermissionsMode disable and disableAutoMode disable,
// from settings that ask for bypassPermissions and allow auto mode.
func TestInlineSettingsOfWalledLimitedSessionsKeepTheirRules(t *testing.T) {
	content := `{"disableAutoMode": "allow", "permissions": {"defaultMode": "bypassPermissions", "disableBypassPermissionsMode": "allow"}}`
	home, file := settingsHome(t, content)
	for name, c := range map[string]struct {
		readRoot string
		review   *reviewFolders
	}{
		"read run":             {readRoot: "/co"},
		"review session":       {readRoot: "/work", review: &reviewDirs},
		"check-writer session": {review: checkWriterFolders(t)},
	} {
		for _, launch := range [][]string{{"--settings", file}, {"--settings", content}, {"--verbose"}} {
			walled, err := inlineSettings("--settings", launch, nil, home, c.readRoot, c.review, true)
			if err != nil {
				t.Fatalf("%s, %q: %v", name, launch, err)
			}
			unwalled, err := inlineSettings("--settings", launch, nil, home, c.readRoot, c.review, false)
			if err != nil || !slices.Equal(walled, unwalled) {
				t.Errorf("%s, %q: walled %q, unwalled %q, %v", name, launch, walled, unwalled, err)
			}
			p := permissionsOf(t, walled[len(walled)-1])
			if p["defaultMode"] != "dontAsk" || p["disableBypassPermissionsMode"] != "disable" {
				t.Errorf("%s, %q: permissions %v", name, launch, p)
			}
			if autoMode := autoModeOf(t, walled[len(walled)-1]); autoMode != "disable" {
				t.Errorf("%s, %q: disableAutoMode %v, want disable", name, launch, autoMode)
			}
		}
	}
}

// TestInlineSettingsRefusesReadRulesItCannotAdd stops a read workflow's run whose
// settings have permissions that is no object, or an allow or a deny that is no array,
// and one whose settings of the launch are no JSON object: each returns an input error
// with its line.
func TestInlineSettingsRefusesReadRulesItCannotAdd(t *testing.T) {
	for content, want := range map[string]string{
		`{"permissions": []}`:               "set permissions in the Claude Code settings %s to a JSON object: a run of a read workflow adds rules to it, so the run does not start",
		`{"permissions": {"deny": "Edit"}}`: "set permissions.deny in the Claude Code settings %s to a JSON array: a run of a read workflow adds rules to it, so the run does not start",
		`{"permissions": {"allow": {}}}`:    "set permissions.allow in the Claude Code settings %s to a JSON array: a run of a read workflow adds rules to it, so the run does not start",
	} {
		home, file := settingsHome(t, content)
		_, err := inlineSettings("--settings", []string{"--settings", file}, nil, home, "/co", nil, false)
		if err == nil || err.Error() != strings.Replace(want, "%s", file, 1) || ExitCode(err) != ExitInput {
			t.Errorf("%s: %v (exit %d)", content, err, ExitCode(err))
		}
	}
	home, _ := settingsHome(t, "{}")
	_, err := inlineSettings("--settings", []string{"--settings", `{"a": 1} {}`}, nil, home, "/co", nil, false)
	if want := "pass one JSON object to --settings in harness.launch: a run of a read workflow adds rules to it, and the value is not one JSON object, so the run does not start"; err == nil || err.Error() != want {
		t.Errorf("JSON of the launch: %v, want %q", err, want)
	}
}
