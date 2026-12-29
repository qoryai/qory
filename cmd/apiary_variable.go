package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/term"
	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/integrations/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/ui"
)

// The forms of the values of qory apiary variable, as variables.schema.json states them:
// a scope's slugs, the target's id, and the name of a variable or secret.
var (
	slugShape         = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
	targetShape       = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?/[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?/tg_[0-9a-hjkmnp-tv-z]{16}$`)
	variableNameShape = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// variableSetVersion is the version of the body of a set and an unset.
const variableSetVersion = 1

// codeForbidden is the code of Qory Apiary's refusal of a set or an unset by a member
// whose role may not write.
const codeForbidden = "forbidden"

// maxVariableValue is the most bytes of a value qory sends: a secret's limit in
// variable-set.schema.json. Qory Apiary checks the lower limit of a variable.
const maxVariableValue = 16384

// memberServerUsage is the help of --server of the commands that read a member key.
const memberServerUsage = "the Qory Apiary server, by its URL; needed when member keys for several servers are on this computer"

// variableScopeFlags are the scope flags of qory apiary variable, as given, and --server.
type variableScopeFlags struct {
	org, workspace, target string
	server                 string
}

// add adds the scope flags and --server, with the help serverHelp, to c.
func (f *variableScopeFlags) add(c *cobra.Command, serverHelp string) {
	c.Flags().StringVar(&f.org, "org", "", "the organisation `<org>`, such as acme")
	c.Flags().StringVar(&f.workspace, "workspace", "", "the workspace `<org>/<workspace>`, such as acme/web")
	c.Flags().StringVar(&f.target, "target", "", "the target `<org>/<workspace>/<target>`, by the tg_ id in the address of the target's page")
	c.Flags().StringVar(&f.server, "server", "", serverHelp)
}

// variableScope is a scope after its check: the value of the query parameter scope, and
// its level, as [contracts.VariableEntry] Scope gives it.
type variableScope struct {
	value, level string
}

// check returns the scope of the one scope flag cmd was given, after its form checks. No
// scope flag, several, and a value outside its form are input errors whose first line is
// the fix.
func (f variableScopeFlags) check(cmd *cobra.Command) (variableScope, error) {
	type flag struct {
		name, value, level string
		ok                 bool
		fix                string
	}
	var given []flag
	for _, g := range []flag{
		{"org", f.org, contracts.VariableScopeOrganisation, slugShape.MatchString(f.org),
			"Pass --org as the organisation's slug, such as acme: a-z, 0-9 and -."},
		{"workspace", f.workspace, contracts.VariableScopeWorkspace, workspaceShape.MatchString(f.workspace),
			"Pass --workspace as <org>/<workspace>, such as acme/web: two slugs of a-z, 0-9 and -."},
		{"target", f.target, contracts.VariableScopeTarget, targetShape.MatchString(f.target),
			"Pass --target as <org>/<workspace>/<target>, with the tg_ id in the address of the target's page, such as acme/web/tg_0123456789abcdef."},
	} {
		if cmd.Flags().Changed(g.name) {
			given = append(given, g)
		}
	}
	if len(given) != 1 {
		return variableScope{}, input(errors.New("Pass one of --org, --workspace and --target: the command works at one scope."))
	}
	g := given[0]
	if !g.ok {
		return variableScope{}, input(fmt.Errorf("%s\nYou passed %s.", g.fix, exports.Value(g.value, true)))
	}
	return variableScope{value: g.value, level: g.level}, nil
}

// oneVariableName is the Args of qory apiary variable set and unset: one argument, a
// variable's name. No error contains an argument, which may be a value given by mistake.
func oneVariableName(command string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return input(fmt.Errorf("Pass one name, such as API_URL: %s takes the name alone, and reads a value on standard input.", command))
		}
		if !variableNameShape.MatchString(args[0]) {
			return input(errors.New("Pass a name of letters, digits and _ that does not start with a digit, at most 128 characters, such as API_URL."))
		}
		return nil
	}
}

// newApiaryVariable builds the variable group of qory apiary.
func newApiaryVariable() *cobra.Command {
	c := &cobra.Command{
		Use:   "variable",
		Short: "List, set and unset variables and secrets on Qory Apiary",
		Long: `List the variables and secrets of an organisation, a workspace or a target on Qory
Apiary, and set and unset them.

  list    list the variables and secrets of a scope
  set     set a variable or a secret, with the value from standard input
  unset   remove a variable or a secret that a scope sets

Each command takes one scope:

  --org <org>                            an organisation, such as acme
  --workspace <org>/<workspace>          a workspace, such as acme/web
  --target <org>/<workspace>/<target>    a target, by the tg_ id in the address of
                                         its page, such as acme/web/tg_0123456789abcdef

list signs its request with the diagnostics key, which qory apiary enrol makes. set and
unset sign theirs with your member key, which qory apiary login makes, so Qory Apiary
shows you as the person who made the change.

More: ` + apiaryDocs,
	}
	c.AddCommand(newApiaryVariableList(), newApiaryVariableSet(), newApiaryVariableUnset())
	return c
}

// newApiaryVariableList builds qory apiary variable list.
func newApiaryVariableList() *cobra.Command {
	var f variableScopeFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List the variables and secrets of a scope on Qory Apiary",
		Long: `List the variables and secrets in force at one scope, one line per name: the name,
the scope that sets it, its value or secret, locked or -, and set here or inherited.

A workspace has the names of its organisation too, and a target those of its
organisation and its workspace. When two scopes set a name, the lower one's value is in
force, unless a scope above locks the name. qory never prints a secret's value: Qory
Apiary does not send it.

qory signs the request with the diagnostics key in ~/.config/qory/apiary/<host>, and
prints the list only after its signature verifies under the server key pinned there.
--json prints the list as Qory Apiary sent it, so a pipe or a file receives JSON alone.

--server selects the server by its URL. Without it, qory takes the one server it has a
diagnostics key for.

--verbose adds nothing here.

More: ` + apiaryDocs,
		Example: `  qory apiary variable list --workspace acme/web
  qory apiary variable list --target acme/web/tg_0123456789abcdef --json`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return listVariables(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), cmd, f, asJSON)
		},
	}
	f.add(c, serverUsage)
	c.Flags().BoolVar(&asJSON, "json", false, "print the list as Qory Apiary sent it, one JSON object")
	return c
}

// newApiaryVariableSet builds qory apiary variable set.
func newApiaryVariableSet() *cobra.Command {
	var f variableScopeFlags
	var secret bool
	c := &cobra.Command{
		Use:   "set <NAME>",
		Short: "Set a variable or a secret on Qory Apiary, from standard input",
		Long: `Set the variable NAME at one scope, or with --secret the secret NAME, to the value on
standard input. A new name is made; a name the scope sets already gets the new value.

qory reads standard input to its end and removes one line ending at the end, so echo
and a file both work. A secret's value may have more lines. At a terminal, qory asks for
the value and does not show what you type. qory never prints the value.

Locks, hosts and secrets with several values are set on the scope's page in Qory
Apiary.

qory signs the request with your member key in ~/.config/qory/apiary/<host>/member, so
Qory Apiary shows you as the person who set NAME.

--server selects the server by its URL. Without it, qory takes the one server it has a
member key for.

--verbose adds nothing here.

More: ` + apiaryDocs,
		Example: `  echo https://api.example.com | qory apiary variable set API_URL --org acme
  qory apiary variable set TEST_PASSWORD --secret --workspace acme/web < password.txt
  qory apiary variable set TEST_USER --target acme/web/tg_0123456789abcdef`,
		Args: oneVariableName("qory apiary variable set"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return setVariable(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), cmd, f, args[0], secret)
		},
	}
	c.Flags().BoolVar(&secret, "secret", false, "set a secret in place of a variable")
	f.add(c, memberServerUsage)
	return c
}

// newApiaryVariableUnset builds qory apiary variable unset.
func newApiaryVariableUnset() *cobra.Command {
	var f variableScopeFlags
	c := &cobra.Command{
		Use:   "unset <NAME>",
		Short: "Remove a variable or a secret from a scope on Qory Apiary",
		Long: `Remove the variable or secret NAME that one scope sets. A name the scope inherits
stays: remove it from the scope that sets it.

qory signs the request with your member key in ~/.config/qory/apiary/<host>/member, so
Qory Apiary shows you as the person who removed NAME.

--server selects the server by its URL. Without it, qory takes the one server it has a
member key for.

--verbose adds nothing here.

More: ` + apiaryDocs,
		Example: `  qory apiary variable unset API_URL --org acme
  qory apiary variable unset TEST_PASSWORD --workspace acme/web`,
		Args: oneVariableName("qory apiary variable unset"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return unsetVariable(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), cmd, f, args[0])
		},
	}
	f.add(c, memberServerUsage)
	return c
}

// listVariables checks the scope, sends the signed GET /v1/variables with the diagnostics
// key and prints the verified list to out: one line per name, or with --json the body as
// it came. The line for an empty list goes to report.
func listVariables(ctx context.Context, out, report io.Writer, cmd *cobra.Command, f variableScopeFlags, asJSON bool) error {
	scope, err := f.check(cmd)
	if err != nil {
		return err
	}
	key, instance, err := apiaryKey(report, "qory apiary variable list", kindDiagnostics, f.server, cmd.Flags().Changed("server"))
	if err != nil {
		return err
	}
	status, b, err := signedRequest(ctx, key, instance, http.MethodGet, "/v1/variables?"+scopeQuery(scope), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return notAccepted(key.Host, "the variables of "+scope.value, accesskey.ReadRefusal(status, b), status)
	}
	list, err := readVariableList(b)
	if err != nil {
		return fmt.Errorf("Check the variables of %s with the instance admin of %s: the response does not follow variables.schema.json, so qory printed nothing.", scope.value, key.Host)
	}
	if asJSON {
		return writeLine(out, b)
	}
	if len(list.Variables) == 0 {
		fmt.Fprintf(report, "%s has no variables or secrets.\n", scope.value)
		return nil
	}
	u := ui.New(out)
	u.Title(key.Host, scope.value)
	rows := make([][]string, 0, len(list.Variables))
	for _, v := range list.Variables {
		rows = append(rows, variableLine(v, scope.level))
	}
	u.Table(rows)
	return nil
}

// variableLine is the cells of one name's line, for a list at the level level: the name,
// the scope that sets it, "secret" or the value quoted, "locked" or -, and "set here" or
// "inherited".
func variableLine(v contracts.VariableEntry, level string) []string {
	value := "secret"
	if !v.Secret && v.Value != nil {
		value = exports.Value(*v.Value, true)
	}
	locked := "-"
	if v.Locked {
		locked = "locked"
	}
	where := "inherited"
	if v.Scope == level {
		where = "set here"
	}
	return []string{accesskey.ShownName(v.Name, false), v.Scope, value, locked, where}
}

// variableListSchema is variables.schema.json of the diagnostics contract, compiled once.
var variableListSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return contracts.CompileDiagnostics("variables.schema.json")
})

// readVariableList reads b, the body of a verified 200 to GET /v1/variables, after it
// passes variables.schema.json.
func readVariableList(b []byte) (*contracts.VariableList, error) {
	s, err := variableListSchema()
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if err := s.Validate(doc); err != nil {
		return nil, err
	}
	var list contracts.VariableList
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	return &list, nil
}

// setVariable checks the scope, reads the member key and the value from in, and sends the
// signed POST /v1/variables/<name>. On a verified 204 it prints the result line to out.
func setVariable(ctx context.Context, in io.Reader, out, report io.Writer, cmd *cobra.Command, f variableScopeFlags, name string, secret bool) error {
	scope, err := f.check(cmd)
	if err != nil {
		return err
	}
	const command = "qory apiary variable set"
	key, instance, err := apiaryKey(report, command, kindMember, f.server, cmd.Flags().Changed("server"))
	if err != nil {
		return err
	}
	value, err := readVariableValue(in, report, name)
	if err != nil {
		return err
	}
	body, err := json.Marshal(contracts.VariableSet{Version: variableSetVersion, Time: variableTime(), Secret: secret, Value: value})
	if err != nil {
		return err
	}
	status, b, err := signedRequest(ctx, key, instance, http.MethodPost, "/v1/variables/"+name+"?"+scopeQuery(scope), body)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return variableNotAccepted(key.Host, "set", name, scope.value, status, b)
	}
	fmt.Fprintf(out, "Set %s on %s.\n", name, scope.value)
	return nil
}

// unsetVariable checks the scope, reads the member key and sends the signed POST
// /v1/variables/<name>/unset. On a verified 204 it prints the result line to out.
func unsetVariable(ctx context.Context, out, report io.Writer, cmd *cobra.Command, f variableScopeFlags, name string) error {
	scope, err := f.check(cmd)
	if err != nil {
		return err
	}
	key, instance, err := apiaryKey(report, "qory apiary variable unset", kindMember, f.server, cmd.Flags().Changed("server"))
	if err != nil {
		return err
	}
	body, err := json.Marshal(contracts.VariableUnset{Version: variableSetVersion, Time: variableTime()})
	if err != nil {
		return err
	}
	status, b, err := signedRequest(ctx, key, instance, http.MethodPost, "/v1/variables/"+name+"/unset?"+scopeQuery(scope), body)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return variableNotAccepted(key.Host, "unset", name, scope.value, status, b)
	}
	fmt.Fprintf(out, "Removed %s from %s.\n", name, scope.value)
	return nil
}

// scopeQuery is the query of a request about scope: scope alone.
func scopeQuery(scope variableScope) string {
	return url.Values{contracts.VariablesQueryScope: {scope.value}}.Encode()
}

// variableTime is the time of a set's or an unset's body: now, in UTC, to the second.
func variableTime() string {
	return diagnosticsClock().UTC().Format(time.RFC3339)
}

// readVariableValue reads the value of the variable name from in: at a terminal one
// line that is not shown, after a prompt on prompt; otherwise everything to the end of
// in, less one line ending at its end, \n or \r\n. A value over [maxVariableValue] bytes
// and one that is not UTF-8 are input errors, and no error contains the value.
func readVariableValue(in io.Reader, prompt io.Writer, name string) (string, error) {
	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		fmt.Fprintf(prompt, "Value of %s, not shown: ", name)
		b, err := term.ReadPassword(f.Fd())
		fmt.Fprintln(prompt)
		if err != nil {
			return "", fmt.Errorf("Type the value at the terminal, or pass it on standard input: reading it failed: %w.", err)
		}
		return checkVariableValue(b)
	}
	b, err := io.ReadAll(io.LimitReader(in, maxVariableValue+3))
	if err != nil {
		return "", fmt.Errorf("Pass the value on standard input: reading it failed: %w.", err)
	}
	if line, ok := bytes.CutSuffix(b, []byte("\n")); ok {
		b = bytes.TrimSuffix(line, []byte("\r"))
	}
	return checkVariableValue(b)
}

// checkVariableValue returns b as a string when it is at most [maxVariableValue] bytes
// of UTF-8, and otherwise an input error that does not contain it.
func checkVariableValue(b []byte) (string, error) {
	switch {
	case len(b) > maxVariableValue:
		return "", input(fmt.Errorf("Pass a value of at most %d bytes on standard input: the value is longer.", maxVariableValue))
	case !utf8.Valid(b):
		return "", input(errors.New("Pass the value as UTF-8 text on standard input: the value has bytes that are not UTF-8."))
	}
	return string(b), nil
}

// variableNotAccepted is the error of a verified refusal, with the status status and the
// body b, from the server host, of a set or an unset, verb, of name at scope. not_saved
// contains Qory Apiary's sentence for the field it did not save; forbidden and not_found
// have a line each, and any other code the line of [notAccepted].
func variableNotAccepted(host, verb, name, scope string, status int, b []byte) error {
	ref := accesskey.ReadRefusal(status, b)
	if ref == nil {
		return notAccepted(host, name+" on "+scope, ref, status)
	}
	switch ref.Code {
	case contracts.VariableNotSaved:
		var body contracts.VariableRefusal
		if json.Unmarshal(b, &body) == nil {
			return fmt.Errorf("%s did not save %s on %s: %s %s (%s, %d).", host, name, scope, accesskey.ShownName(body.Field, false), exports.Value(body.Message, false), ref.Code, status)
		}
	case codeForbidden:
		return fmt.Errorf("Ask an owner or admin of %s to %s %s: your role cannot change variables (%s, %d).", scope, verb, name, ref.Code, status)
	case codeNotFound:
		return fmt.Errorf("Check %s: it does not exist on %s, or you are not a member of it (%s, %d).", scope, host, ref.Code, status)
	}
	return notAccepted(host, name+" on "+scope, ref, status)
}
