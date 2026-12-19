## qory apiary variable list

List the variables and secrets of a scope on Qory Apiary

### Synopsis

List the variables and secrets in force at one scope, one line per name: the name,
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

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

```
qory apiary variable list [flags]
```

### Examples

```
  qory apiary variable list --workspace acme/web
  qory apiary variable list --target acme/web/tg_0123456789abcdef --json
```

### Options

```
  -h, --help                                help for list
      --json                                print the list as Qory Apiary sent it, one JSON object
      --org <org>                           the organisation <org>, such as acme
      --server string                       the Qory Apiary server, by its URL; needed when diagnostics keys for several servers are on this computer
      --target <org>/<workspace>/<target>   the target <org>/<workspace>/<target>, by the tg_ id in the address of the target's page
      --workspace <org>/<workspace>         the workspace <org>/<workspace>, such as acme/web
```

### Options inherited from parent commands

```
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory apiary variable](qory_apiary_variable.md)	 - List, set and unset variables and secrets on Qory Apiary

