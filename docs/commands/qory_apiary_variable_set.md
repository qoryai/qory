## qory apiary variable set

Set a variable or a secret on Qory Apiary, from standard input

### Synopsis

Set the variable NAME at one scope, or with --secret the secret NAME, to the value on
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

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

```
qory apiary variable set <NAME> [flags]
```

### Examples

```
  echo https://api.example.com | qory apiary variable set API_URL --org acme
  qory apiary variable set TEST_PASSWORD --secret --workspace acme/web < password.txt
  qory apiary variable set TEST_USER --target acme/web/tg_0123456789abcdef
```

### Options

```
  -h, --help                                help for set
      --org <org>                           the organisation <org>, such as acme
      --secret                              set a secret in place of a variable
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

