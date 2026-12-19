## qory apiary run diagnose

Print a run's diagnostics document from Qory Apiary

### Synopsis

Print a run's diagnostics document: the run, its queue entry, each dispatch, the
preparation of its machine, its last events, the end of its log, and each output it
stored with its delivery, as one JSON document.

Copy Run id from Details on the run's page, and pass it. The id is rn_ and 16
characters, and the Qory Apiary API also returns it. A run number is per workspace, so it
does not identify a run.

qory signs the request with the diagnostics key in ~/.config/qory/apiary/<host>, and
prints the document only after its signature verifies under the server key pinned
there. The document goes to stdout as Qory Apiary sent it, so a pipe or a file receives
JSON alone; errors go to stderr.

--server selects the server by its URL. Without it, qory takes the one server it has a
diagnostics key for.

--verbose adds nothing here.

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

```
qory apiary run diagnose <run id> [flags]
```

### Examples

```
  qory apiary run diagnose rn_0123456789abcdef
  qory apiary run diagnose rn_0123456789abcdef --server https://apiary.example
  qory apiary run diagnose rn_0123456789abcdef > diagnostics.json
```

### Options

```
  -h, --help            help for diagnose
      --server string   the Qory Apiary server, by its URL; needed when diagnostics keys for several servers are on this computer
```

### Options inherited from parent commands

```
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory apiary run](qory_apiary_run.md)	 - List runs and read what Qory Apiary recorded about one

