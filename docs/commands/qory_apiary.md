## qory apiary

Debug runs and set variables on a Qory Apiary server

### Synopsis

Work with a Qory Apiary server as a person who debugs its runs and sets their
variables and secrets.

  enrol              make a diagnostics or member key and enrol it with a code from
                     Qory Apiary
  run list           list the runs, the last created first
  run diagnose       print a run's diagnostics document
  variable list      list the variables and secrets of a scope
  variable set       set a variable or a secret, with the value from standard input
  variable unset     remove a variable or a secret that a scope sets

The commands sign their requests with an access key made on this computer, whose secret
stays in ~/.config/qory/apiary/<host>. Qory Apiary keeps its public half.

  diagnostics key   lists runs, reads their diagnostics and lists variables and
                    secrets; an instance admin makes its code
  member key        sets and unsets variables and secrets as you, in
                    ~/.config/qory/apiary/<host>/member; you make its code on your
                    account page

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

### Options

```
  -h, --help   help for apiary
```

### Options inherited from parent commands

```
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory](qory.md)	 - Get your coding agent ready to work, and keep it in check
* [qory apiary enrol](qory_apiary_enrol.md)	 - Enrol a diagnostics or member key with a code from Qory Apiary
* [qory apiary run](qory_apiary_run.md)	 - List runs and read what Qory Apiary recorded about one
* [qory apiary variable](qory_apiary_variable.md)	 - List, set and unset variables and secrets on Qory Apiary

