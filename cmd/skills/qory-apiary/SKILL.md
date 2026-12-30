---
name: qory-apiary
description: Read runs on a Qory Apiary server, and set the variables and secrets that a run waits for, with qory apiary. Use when a person asks why a run on Qory Apiary failed or stopped, or when a run waits for variables.
---

# Qory Apiary

## Keys

qory signs each request with a key on this computer.

- `run list`, `run diagnose` and `variable list` need a diagnostics key. An instance
  admin makes its code under Instance settings > Diagnostics keys in Qory Apiary.
  The person enrols it once with `qory apiary enrol <server> <code>`.
- `variable set` and `variable unset` need the person's log-in. The person runs
  `qory apiary login <address>` once in their terminal, where qory asks for their password.

If a command stops for a missing key or log-in, give the person the command to run. For the
diagnostics key, tell them where to get the code.

If keys for several servers are on this computer, add `--server <url>` to each command.

## Commands

```sh
qory apiary run list [--workspace <org>/<workspace>] [--state <state>] [--since <time>] [--json]
qory apiary run diagnose <run id>
qory apiary variable list --target <org>/<workspace>/<target> [--json]
qory apiary variable set <NAME> [--secret] --target <org>/<workspace>/<target>
qory apiary variable unset <NAME> --target <org>/<workspace>/<target>
```

- `run diagnose` prints the run's diagnostics document as JSON.
- `variable set` reads the value on standard input.
- `--org <org>` or `--workspace <org>/<workspace>` in place of `--target` sets a name for
  every target of the organisation or the workspace.

## Find why a run failed

Run `qory apiary run list --state failed --since 24h`, then
`qory apiary run diagnose <run id>` for the run. Read `run.reason`, `preparation.stopped`,
`events` and `log`. In `outputs`, read each output's `delivery` and, when it is `failed`,
its `reason`; an output without `delivery` was not sent. An output whose `type` is not in
`run.target.change_kinds` is not sent.

## Set the variables that a run waits for

1. Find the run that waits. Run `qory apiary run list --state pending`, then
   `qory apiary run diagnose <run id>` for each run. The run that waits has
   `queue.waits_for_variables`, the names still missing, and `queue.continues`, the id of
   the run that stopped. If the person named the run that stopped, take the run whose
   `queue.continues` is that id.
2. Take `run.target.scope` from the diagnostics document of the run that waits. It is
   the value of `--target`.
3. For each name in `queue.waits_for_variables`, ask the person whether it is a secret.
   - For a variable, ask for the value, then run
     `printf '%s' '<value>' | qory apiary variable set <NAME> --target <run.target.scope>`.
     Write each `'` in the value as `'\''`.
   - For a secret, give the person the command
     `qory apiary variable set <NAME> --secret --target <run.target.scope>` to run in
     their terminal, where qory asks for the value without showing it. Wait until they
     say it is done.
4. Run `qory apiary run diagnose <run id>` for the run that waits again, until
   `queue.waits_for_variables` is gone and `run.state` is no longer `pending`.

## Secrets

- Never ask for a secret's value. If the person pastes one, do not use it: tell them to
  run the command of step 3 in their terminal.
- The diagnostics document contains the secrets that the run printed, in `leaked_secrets`,
  `events` and `log`. Never print or repeat them. For each entry of `leaked_secrets`, tell the
  person its `message`, `kind` and `id`, and never its `value`.
