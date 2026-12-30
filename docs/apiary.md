# Debug runs and set variables on Qory Apiary

`qory apiary run list` lists the runs on Qory Apiary, so that you can find the run that
failed. `qory apiary run diagnose <run id>` prints what Qory Apiary recorded about one
run, as one JSON document, so that a person or an agent can find why the run failed.
`qory apiary variable list`, `set` and `unset` list, set and remove the variables and
secrets of an organisation, a workspace or a target.

qory signs each request with a key stored on this computer, made once per server: a
diagnostics key for the lists and the diagnostics, which `qory apiary enrol <server> <code>`
makes, and your member key for `set` and `unset`, which `qory apiary login <address>` makes.

```sh
qory apiary enrol https://apiary.example qecd_F1XT-0RE0-0000-0000-0000-0000-00.uoES-kuj1vk0sq0qoGlmAg
qory apiary run list --state failed --since 24h
qory apiary run diagnose rn_0123456789abcdef
qory apiary run diagnose rn_0123456789abcdef --server https://apiary.example
qory apiary run diagnose rn_0123456789abcdef > diagnostics.json
qory apiary login https://apiary.example
qory apiary variable list --workspace acme/web
echo https://api.example.com | qory apiary variable set API_URL --workspace acme/web
```

To take on a work item in Claude Code or Codex, log in with `qory apiary login <address>`, see
[Take on a work item on your computer](work-item.md).

## The diagnostics key

A diagnostics key is an access key of kind `diagnostics`, an Ed25519 key made on this
computer. Its secret stays on this computer, and Qory Apiary keeps only its public half.
With the key, qory lists runs, reads their diagnostics and lists variables and secrets,
and nothing else.

A diagnostics key is kept apart from this machine's node access key: qory never reads it
from `forager.yaml` or from the files beside `forager.yaml`, and `qory apiary enrol`
writes neither.

## The member key

A member key is an access key of kind `member`, made on this computer when you log in with
`qory apiary login <address>`, see [Set it up](work-item.md#set-it-up). It acts as you: Qory
Apiary gives it your roles, for work items, variables and secrets alone, and shows you as the
person who made each change. qory writes the key to the directory `member` in the server's
directory, beside the diagnostics key.

Without Claude Code or Codex, the log-in stores the key, so `qory apiary variable set` works,
and then ends with the error `Claude Code or Codex not found. Install one, then run this again.`

To log out, open **Computers** on your account page in Qory Apiary. An instance admin can log
you out too.

## Enrol a diagnostics key

1. An instance admin issues a diagnostics enrolment code in Qory Apiary, under
   **Instance settings > Diagnostics keys**. The code starts with `qecd_`, is valid for
   15 minutes and works once.
2. Run `qory apiary enrol <server> <code>`, with the server's URL, such as
   `https://apiary.example`. The URL is https, or http to `localhost` or `127.0.0.1`
   alone, with no path, query or `#`.

qory makes the key in the key's directory, described in [The files](#the-files), and sends
Qory Apiary the public key, the name of this computer and a proof that this computer
has the secret. The response must be signed with the server key whose fingerprint is in
the code. qory then writes `access-key-secret`, `apiary.json` and `instance-id`, and
prints one line:

```text
Enrolled diagnostics key ak_0123456789abcdef for apiary.example.
```

The key is active from that response on. It stays active until an instance admin
revokes it under **Instance settings > Diagnostics keys**.

A code for another kind of key, such as a node's `qecn_` code, stops the command before
anything is made or sent. If the key's directory contains a key already, the command
stops too: remove `access-key-secret` and `apiary.json` from it to enrol a new key, and
revoke the old one.

### When the command stops

qory writes each step of the enrolment to the key's directory, so that a stop after
Qory Apiary used the code does not lose the key without a message:

1. Before the request, the new secret goes to `access-key-secret.new`, and
   `enrolment-pending` records the SHA-256 of the code, the key's fingerprint and the
   time.
2. When the signed response comes, qory writes it to `enrolment-answer`, with the
   request, before anything else changes.
3. qory renames `access-key-secret.new` to `access-key-secret`, writes `apiary.json` and
   `instance-id`, and removes `enrolment-pending` and `enrolment-answer`, in that order.

If the command stops after step 2, run the same command again: qory finishes the
enrolment from `enrolment-answer`, at any time, without sending the code again. If no
response came, the same command within the code's 15 minutes retries with the same key.
If Qory Apiary refuses the code or the key, qory moves the new secret aside to
`access-key-secret.old.<Unix time>`; get a new code then.

## The files

`qory apiary enrol` and `qory apiary login` write the keys to one directory per server, under
the user's configuration directory, `$XDG_CONFIG_HOME/qory` or `~/.config/qory`, and the
other `qory apiary` commands read them from there:

```text
~/.config/qory/apiary/                  mode 0700
  apiary.example/                       mode 0700, one directory per server
    access-key-secret                   mode 0600, the diagnostics key's secret, one line
    apiary.json                         mode 0600, the server, the key's id, the server's key
    instance-id                         mode 0600, this computer's instance id
    locks/key.lock                      the lock held while the key is written or read
    member/                             mode 0700, the member key, with the same files
```

During an enrolment, the key's directory also contains the files of the steps in
[When the command stops](#when-the-command-stops).

The directory's name is the server's host in lower case. When the server's URL has a
port other than 443 for https, or 80 for http, the name ends with `_` and the port:
`https://apiary.example:8443` is `apiary.example_8443`. When the URL is http, the name
starts with `http_`: `http://localhost:4000` is `http_localhost_4000`, and
`https://localhost:4000` is `localhost_4000`.

`apiary.json` is one JSON object:

```json
{
  "version": 1,
  "server": "https://apiary.example",
  "access_key_id": "ak_0123456789abcdef",
  "apiary_public_key": [{"alg": "ed25519", "public_key": "mptNqtgGKgLhLZxmOGfpBQkdeBNH7QN3Qs9ETNumy8Q"}]
}
```

`apiary_public_key` is the server's public key, the pin. qory prints a response only
after its signature verifies under one of the keys listed there.

qory stops with an error on a secret that it cannot keep private: an `access-key-secret` that is a
symbolic link or not a regular file, a file mode that grants anything to the group or
to others, and a server directory that does. The first line of each error is the fix,
such as ``Run `chmod 600 <path>` ``.

## List the runs

`qory apiary run list` prints one line per run, the last created first, 25 runs by
default:

```text
🐝 apiary.example · runs
  rn_0123456789abcdeh  42  acme/web  hello  7  completed  2026-11-01T10:02:10Z  13m32s
  rn_0123456789abcdeg  41  acme/web  hello  6  failed     2026-11-01T09:01:00Z  1m35s
  rn_0123456789abcdef  40  acme/web  -      -  pending    -                     -
Next page: qory apiary run list --workspace acme/web --limit 3 --before rn_0123456789abcdef
```

The columns are the run's id, its number in the workspace, the workspace as
`<organisation>/<workspace>`, the workflow, the work item's number, the state, when the
run started, in UTC, and how long it ran, such as `45s`, `4m12s` or `1h02m`. A `-`
stands for a value the run does not have. A run can run several workflows, one after the
other: the list shows the one that runs now or ran last, and before the first one starts,
the one that the run starts. A run that Qory Apiary sends as `paused` shows `stopped`. Any
other state that `--state` does not take is printed as Qory Apiary sent it.

Each flag selects runs, and a run is listed when it matches every flag given:

| Flag | Selects |
|---|---|
| `--workspace <org>/<workspace>` | the runs of one workspace, such as `acme/web`: two slugs of 1 to 40 characters, `a-z`, `0-9` and `-`, with no `-` at either end |
| `--work-item <number>` | the runs of one work item, by its number in the workspace; only with `--workspace` |
| `--workflow <name>` | the runs that run or ran one workflow, such as `hello`, or will start with it, also when the list shows another workflow of the run: `a-z` first, then `a-z`, `0-9` and `-`, 55 characters at most |
| `--state <state>` | the runs in one state: `pending`, `running`, `completed`, `failed`, `cancelled`, `stopped` or `lost` |
| `--since <time>` | the runs created at or after a time: a duration counted back from now, such as `30m`, `1h` or `24h`, or an RFC 3339 time, such as `2026-11-01T09:00:00Z` |
| `--limit <number>` | at most this many runs, from 1 to 100; 25 without the flag |
| `--before <run id>` | the runs after this run in the list: the next page |
| `--server <url>` | the runs on the server at that URL; needed when diagnostics keys for several servers are on this computer |

qory checks each value before it sends anything, sends `--since` as a time in UTC, and
sends `--state stopped` as `paused`.
It sends `GET <server>/v1/runs` with the flags as its query, signed with the key, and
waits at most 10 seconds. It reads the key of the server that `--server` selects, or
without `--server`, of the one server it has a key for.

When more runs match, the last line is the command that lists the next page: every
flag you gave, `--server` as you wrote it, `--since` as the time qory sent, and
`--before` with the last run of the page. The title line and the runs go to stdout, and
the line for the next page to stderr, so a pipe receives the title line and the runs,
and no next-page line. When no run matches, qory prints one line on stderr and exits 0.

With `--json`, qory prints the run list as Qory Apiary sent it, after its signature and
the contract's `runs.schema.json` check, and nothing else on stdout. The list follows
`contracts/diagnostics/v1/runs.schema.json` in
[qoryai/integrations](https://github.com/qoryai/integrations); its `next` is the value
of `--before` for the next page, and `null` on the last page.

## Run it

1. Copy **Run id** from Details on the run's page, or from `qory apiary run list`. The
   id is `rn_` and 16 characters, and the Qory Apiary API also returns it.
2. Run `qory apiary run diagnose <run id>`. With keys for several servers on
   this computer, add `--server <url>` to select one.

A run number is per workspace, so it does not identify a run. qory stops with an error,
before it sends anything, for a run number and for any other value that is not a run id.
It sends the run id as you typed it, `GET <server>/v1/runs/<run id>/diagnostics`, signed
with the key, and waits at most 10 seconds for each answer. The document goes to stdout
as Qory Apiary sent it, followed by a line ending when it has none. Nothing else goes to
stdout, so a pipe or a file receives JSON alone. Errors go to stderr.

One answer of Qory Apiary has at most 5,000 events and 8 MiB. For a longer run, qory
requests the earlier events page by page (`events_before=<sequence>`) and puts them in
front of the events of the first answer, so the printed document can have more than 5,000
events and 8 MiB. The events and the rest of the document stay as Qory Apiary sent them;
only `events_omitted` changes, to the number of earlier events still left out. It is 0
when the document has every event, and above 0 when Qory Apiary returns no earlier ones,
as a version without `events_before` does. When a request for a page fails, qory prints
the error and no document.

The document follows the diagnostics contract, `contracts/diagnostics/v1` in
[qoryai/integrations](https://github.com/qoryai/integrations). It contains the run, its
queue entry, each dispatch, the preparation of the machine with the step that stopped it,
its events and the end of the run's log. The document contains the run's `rn_` id
and not its number.

`outputs` lists the outputs that the run stored, oldest first. Each entry contains the
output's `id` and `type`, and, once Qory Apiary tried to send it, its `delivery`:
`sent`, `delivered` or `failed`. A failed entry contains the failure's code in `reason`,
and may contain what failed in `detail`. `run.target.change_kinds` lists the target's
kinds of change request, such as `pull-request`, and is `[]` when the target has none.

## Variables and secrets

`qory apiary variable` works at one scope, given by one of these flags:

| Flag | Scope |
|---|---|
| `--org <org>` | an organisation, such as `acme` |
| `--workspace <org>/<workspace>` | a workspace, such as `acme/web` |
| `--target <org>/<workspace>/<target>` | a target, by the `tg_` id in the address of its page, such as `acme/web/tg_0123456789abcdef` |

Each slug is 1 to 40 characters, `a-z`, `0-9` and `-`, with no `-` at either end, and a
target's id is `tg_` and 16 characters. A name is letters, digits and `_`, does not start
with a digit, and has at most 128 characters. qory checks the scope and the name before
it reads a key or sends anything. `--server <url>` selects the server when keys for
several servers are on this computer.

### List

`qory apiary variable list` prints the variables and secrets in force at the scope, one
line per name:

```text
🐝 apiary.example · acme/web
  API_URL        organisation  "https://api.example.com"  locked  inherited
  TEST_PASSWORD  workspace     secret                     -       set here
```

The columns are the name, the scope that sets the value in force, the value in quotes or
`secret`, `locked` when that scope locks the name against the scopes below it, and
`set here` or `inherited`. A workspace lists the names of its organisation too, and a
target those of its organisation and its workspace. Qory Apiary never sends a secret's
value. When the scope has no names, qory prints one line on stderr and exits 0.

qory sends `GET <server>/v1/variables?scope=<scope>`, signed with the diagnostics key.
With `--json`, it prints the list as Qory Apiary sent it, after its signature and the
contract's `variables.schema.json` check. The list follows
`contracts/diagnostics/v1/variables.schema.json` in
[qoryai/integrations](https://github.com/qoryai/integrations).

### Set and unset

`qory apiary variable set <NAME>` sets the variable `NAME` at the scope, or with
`--secret` the secret `NAME`, to the value on standard input:

```sh
echo https://api.example.com | qory apiary variable set API_URL --org acme
qory apiary variable set TEST_PASSWORD --secret --workspace acme/web < password.txt
```

qory reads standard input to its end, at most 16384 bytes of UTF-8, and removes one line
ending, `\n` or `\r\n`, at its end. A secret's value may have more lines; a variable's may
not. At a terminal, qory asks for the value and does not show what you type. qory never
takes the value as an argument and never prints it. A secret set here has one value and
no hosts; set locks, hosts and secrets with several values on the scope's page.

`qory apiary variable unset <NAME>` removes the variable or secret that the scope sets.
A name that the scope inherits stays: remove it from the scope that sets it.

On success, qory prints one line:

```text
Set API_URL on acme.
Removed API_URL from acme.
```

qory sends `POST <server>/v1/variables/<NAME>?scope=<scope>` for a set, and
`POST <server>/v1/variables/<NAME>/unset?scope=<scope>` for an unset, signed with your
member key over the body. The bodies follow `variable-set.schema.json` and
`variable-unset.schema.json` of the same contract. qory sends each request once.

## Give your agent the skill

`qory setup skill` writes the Qory Apiary skill into the skill folder of each runtime in
your home folder: `~/.agents/skills`, `~/.claude/skills` and `~/.gemini/skills`. With the
skill, an agent reads runs on Qory Apiary with the commands on this page. For a run that
waits for variables, the agent asks you for each variable's value, sets it on the run's
target, and reads the run again until it runs. For a secret, the agent gives you the
`qory apiary variable set` command, and you type the value at qory's prompt, which does
not show it. The agent never asks for a secret's value.

The skill is `qory-apiary/SKILL.md` in each folder. Each run of `qory setup skill` writes
it again from the qory you run, so run it after you update qory. Every other skill in the
folders stays as it is. qory prints one line per file it writes, and exits 1 when it
cannot write one.

qory signs the agent's commands with the keys on this computer: a diagnostics key to
read runs, which you enrol with `qory apiary enrol <server> <code>`, and your member key to
set variables, which you get with `qory apiary login <address>`.

## Errors

Each command exits 2 in these cases, and 1 for every other failure:

- a mistake in the command line: the arguments, the server URL, the code, the run id, a
  flag of `qory apiary run list` with a value outside its rule, or a scope or a name of
  `qory apiary variable` outside its rule
- neither `HOME` nor `XDG_CONFIG_HOME` is set
- no key of the kind the command uses for the server, or keys for several servers and no
  `--server`
- an error when qory reads the stored key, such as a secret file that grants access to
  the group or others
- for `qory apiary variable set`: a value over 16384 bytes, or not UTF-8
- for `qory apiary enrol`: a key that is there already, a host name of this computer
  that does not fit the name of an access key, or a clock before 1970

Each error's first line starts with the fix.

`qory apiary enrol`:

| First line | What happened |
|---|---|
| `Use a diagnostics code, qecd_..., from Qory Apiary: ...` | The code is no diagnostics code, or does not read. Nothing was sent. |
| `Remove access-key-secret and apiary.json from <dir> to enrol a new diagnostics key for <host>: the directory contains a diagnostics key already.` | The key's directory contains a key. Nothing was sent. |
| `Get a new diagnostics enrolment code from Instance settings > Diagnostics keys in Qory Apiary: <host> refused the code as used, expired or cancelled (unauthorized, 401).` | The code was used, has expired or was cancelled. |
| `Ask an instance admin of <host> to revoke the access key <id>: Qory Apiary enrolled it for ..., not as a diagnostics key, so qory kept nothing.` | Qory Apiary enrolled the key as another kind. The key is active, and qory deleted its secret. |
| `Check that <server> is the Qory Apiary server that issued the code, then run the same command again within 15 minutes: ...` | The response is not signed with the server key whose fingerprint is in the code. qory stored no key. |
| `Check that <server> is reachable, then run the same command again within 15 minutes to retry with the same key: <error>.` | The request did not reach Qory Apiary, or no response came. |
| `Run the same command again to finish the enrolment: Qory Apiary enrolled the key <id>, and <error>.` | A file of the key could not be written after Qory Apiary enrolled it. |

`qory apiary run diagnose`:

| First line | What happened |
|---|---|
| ``Run `qory apiary enrol <server> <code>` first: no diagnostics key in <dir>.`` | No server directory, or no key in it. |
| ``Pass --server <url>: diagnostics keys for several servers are in <dir>: a, b.`` | Keys for more than one server are on this computer. |
| ``Remove access-key-secret and apiary.json from <dir>, then run `qory apiary enrol <server> <code>` again: <host> did not accept the diagnostics key <id> (401).`` | Qory Apiary has no such key, has revoked it, or this computer's clock is more than five minutes off. |
| `Use the run's id, rn_ and 16 characters: this command takes only that id.` | The value is not a run id, and the next line contains it. Nothing was sent. |
| `Check the run id: <host> has no run <run> (not_found).` | Qory Apiary has no run with that id. |
| `Update qory to a release that works with <host>: the request was not accepted: unsupported_contract_version (400).` | Qory Apiary does not serve the contract version that this qory sends. |
| `Check the run with the instance admin of <host>: the request was not accepted: <code> (<status>).` | Qory Apiary refused the request with another signed code. |
| `Check that <server> is the server the diagnostics key in <dir> was enrolled with: ...` | The response does not verify under the pinned key, and qory printed nothing. |
| `Check that <server> is reachable: <error>.` | The request did not reach Qory Apiary, or timed out. |

`qory apiary run list` stops with the lines of `qory apiary run diagnose` for a missing
key, keys for several servers and no `--server`, a request that failed with 401 for the
key, a response that does not verify and a server that is not reachable, and with these:

| First line | What happened |
|---|---|
| `Pass --<flag> as ...` | The value of the flag is outside its rule, and the next line contains it. Nothing was sent. |
| `Add --workspace <org>/<workspace>: a work item's number is unique only in its workspace.` | `--work-item` without `--workspace`. Nothing was sent. |
| `Change or remove a flag to list more runs: no run on <host> matches <flags>.` | No run matches the flags. qory exits 0. |
| `No action needed: <host> has no runs.` | Qory Apiary has no runs. qory exits 0. |
| `Check --<flag> <value>: the request to <host> failed with invalid_request (400) for that value.` | The request failed for the value of that flag, such as a workspace that does not exist on `<host>`, or a `--before` that is the id of no run. |
| `Update qory to a release that works with <host>: the request was not accepted: unsupported_contract_version (400).` | Qory Apiary does not serve the contract version that this qory sends. |
| `Check the run list with the instance admin of <host>: the request was not accepted: <code> (<status>).` | Qory Apiary returned another signed code. |
| `Check the run list with the instance admin of <host>: the response does not follow runs.schema.json, so qory printed nothing.` | The signed response is not a run list of the contract. |

`qory apiary variable` stops with the lines of `qory apiary run diagnose` for keys for
several servers and no `--server`, a response that does not verify and a server that is
not reachable, and with these:

| First line | What happened |
|---|---|
| `Pass one of --org, --workspace and --target: the command works at one scope.` | No scope flag, or more than one. Nothing was sent. |
| `Pass --<flag> as ...` | The scope is outside its rule, and the next line contains it. Nothing was sent. |
| `Pass a name of letters, digits and _ that does not start with a digit, at most 128 characters, such as API_URL.` | The name is outside its rule. Nothing was sent. |
| `Pass one name, such as API_URL: ...` | No name, or more arguments than the name. Nothing was sent. |
| `Log in first: qory apiary login <address>` | `set` or `unset` found no member key. Nothing was sent. |
| `Log in again: qory apiary login <address>` | This computer is logged out in Qory Apiary. Nothing changed. |
| `Check this computer's clock, then try again: your log-in was not accepted.` | This computer's clock is more than 300 seconds off. Nothing changed. |
| `Check that <server> is reachable: <error>.` | The request did not reach Qory Apiary, or its response did not come. When `set` or `unset` sent the request, the next line says that qory cannot tell whether Qory Apiary saved the change. |
| `Check that <server> is reachable, then try again: 502 Bad Gateway.` | Qory Apiary did not answer `set` or `unset`, as while it restarts; the status can also be 503 or 504. The next line says that qory cannot tell whether Qory Apiary saved the change. |
| `Check the address <address>, then log in again: another server answered.` | The response to `set` or `unset` is not signed with the server's key. The next line says that qory cannot tell whether Qory Apiary saved the change. |
| `<host> did not save <NAME> on <scope>: <field> <reason> (not_saved, 422).` | Qory Apiary did not save the change, for the reason it gives, such as a name that a scope above locks. |
| `Ask an owner or admin of <scope> to set <NAME>: your role cannot change variables (forbidden, 403).` | Your role in the scope may not set or unset variables; `unset` says unset. |
| `Check <scope>: it does not exist on <host>, or you are not a member of it (not_found, 404).` | `set` or `unset` found no such scope for you. For `unset`, the scope may also not set the name. |
| `Check <what> with the instance admin of <host>: the request was not accepted: <code> (<status>).` | Qory Apiary refused the request with another signed code. |
| `Check the variables of <scope> with the instance admin of <host>: the response does not follow variables.schema.json, so qory printed nothing.` | The signed response is not a list of the contract. |

qory never prints the key's secret, the enrolment code, the proof, a signature, the
request's headers or a value that `set` sends.
