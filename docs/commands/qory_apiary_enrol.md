## qory apiary enrol

Enrol a diagnostics or member key with a code from Qory Apiary

### Synopsis

Make a key on this computer and enrol it with the Qory Apiary server at <server>.
<code> is one of these codes, valid for 15 minutes, which works once:

  qecd_...   a diagnostics key, which lists runs and reads their diagnostics; an
             instance admin issues the code under Instance settings > Diagnostics keys
  qecm_...   a member key, which acts as you and sets and unsets variables and
             secrets; you make the code on your account page, under Keys for qory

qory makes a diagnostics key in ~/.config/qory/apiary/<host>, and a member key in
~/.config/qory/apiary/<host>/member. It sends Qory Apiary the public key, with a proof
that this computer has the secret. The response must be signed with the server key
whose fingerprint is in the code. qory then writes access-key-secret, apiary.json with
the server, the key id and that server key, and instance-id, which the other qory
apiary commands read. forager.yaml and its directory stay as they are.

If the key's directory has a key of that kind already, enrol stops: remove its
access-key-secret and apiary.json first.

If the command stops after Qory Apiary enrolled the key, run the same command again: qory
finishes the enrolment from the response it kept in enrolment-answer, without sending
the code again. If no response came, the same command within the code's 15 minutes
retries with the same key.

--verbose adds nothing here.

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

```
qory apiary enrol <server> <code> [flags]
```

### Examples

```
  qory apiary enrol https://apiary.example qecd_F1XT-0RE0-0000-0000-0000-0000-00.uoES-kuj1vk0sq0qoGlmAg
  qory apiary enrol https://apiary.example qecm_F1XT-0RE0-0000-0000-0000-0000-00.uoES-kuj1vk0sq0qoGlmAg
```

### Options

```
  -h, --help   help for enrol
```

### Options inherited from parent commands

```
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory apiary](qory_apiary.md)	 - Debug runs and set variables on a Qory Apiary server

