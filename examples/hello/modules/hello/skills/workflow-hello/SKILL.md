---
name: workflow-hello
description: What a run of the workflow hello does. Only for a run; to greet a person at a terminal, use the greet skill.
---

1. Greet the person with the greet skill, without its "Next" section, which is for a person
   at a terminal.
2. Write the line `Composed from:` and under it one line per module, taken from the
   instructions you were started with. Do not read anything else for the list, and do not
   explain where it comes from.
3. The prompt that started you has the path of a file named `inputs.json` after the name of
   this skill. Read that file and no other. If it has an `instruction` object whose `text`
   is not empty, write the line `You asked:` and the text, then answer it in a few lines of
   text. Read and run nothing more to answer it.
4. Stop.
