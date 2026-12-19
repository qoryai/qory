## qory apiary variable unset

Remove a variable or a secret from a scope on Qory Apiary

### Synopsis

Remove the variable or secret NAME that one scope sets. A name the scope inherits
stays: remove it from the scope that sets it.

qory signs the request with your member key in ~/.config/qory/apiary/<host>/member, so
Qory Apiary shows you as the person who removed NAME.

--server selects the server by its URL. Without it, qory takes the one server it has a
member key for.

--verbose adds nothing here.

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

```
qory apiary variable unset <NAME> [flags]
```

### Examples

```
  qory apiary variable unset API_URL --org acme
  qory apiary variable unset TEST_PASSWORD --workspace acme/web
```

### Options

```
  -h, --help                                help for unset
      --org <org>                           the organisation <org>, such as acme
      --server string                       the Qory Apiary server, by its URL; needed when member keys for several servers are on this computer
      --target <org>/<workspace>/<target>   the target <org>/<workspace>/<target>, by the tg_ id in the address of the target's page
      --workspace <org>/<workspace>         the workspace <org>/<workspace>, such as acme/web
```

### Options inherited from parent commands

```
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory apiary variable](qory_apiary_variable.md)	 - List, set and unset variables and secrets on Qory Apiary

