## qory setup skill

Give your agents the skill to read runs on Qory Apiary and set variables

### Synopsis

Write the Qory Apiary skill into each runtime's skill folder in your home folder, such
as ~/.claude/skills and ~/.agents/skills. With the skill, an agent reads runs on Qory
Apiary and sets the variables and secrets that a run waits for.

The skill is qory-apiary/SKILL.md in each folder. Each run of qory setup skill writes it
again from this qory, and leaves every other skill as it is.

More: https://github.com/qoryai/qory/blob/main/docs/apiary.md

```
qory setup skill [flags]
```

### Options

```
  -h, --help   help for skill
```

### Options inherited from parent commands

```
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory setup](qory_setup.md)	 - Set up a repository, this machine, your shell, or your agents' skills

