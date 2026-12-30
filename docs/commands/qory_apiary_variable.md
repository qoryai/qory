## qory apiary variable

List, set and unset variables and secrets on Qory Apiary

### Synopsis

List the variables and secrets of an organisation, a workspace or a target on Qory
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

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

### Options

```
  -h, --help   help for variable
```

### Options inherited from parent commands

```
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory apiary](qory_apiary.md)	 - Log in to Qory Apiary, debug its runs and set variables
* [qory apiary variable list](qory_apiary_variable_list.md)	 - List the variables and secrets of a scope on Qory Apiary
* [qory apiary variable set](qory_apiary_variable_set.md)	 - Set a variable or a secret on Qory Apiary, from standard input
* [qory apiary variable unset](qory_apiary_variable_unset.md)	 - Remove a variable or a secret from a scope on Qory Apiary

