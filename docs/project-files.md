# The files of a project

A project is a folder with `pipeline.yaml`. It holds workflows; each is a folder of its own. This page is the contract of those files and of the project's tests: every format stated once. The folder of a prompt has a page of its own, [Steps](steps.md), and so do [the line-up](line-ups.md) and [the commands that test and run a project](projects.md).

The examples are of an invented garden: `beds` and the `notes` of a walk go in, a `sheet` of plants and some `advice` come out.

| File | What it is |
|---|---|
| `pipeline.yaml` | The order of the workflows, the work outside the project between them, and the retry of every step that states none |
| `lineup.yaml` | Which model serves which prompt; it can [build on another](line-ups.md#a-line-up-file-that-builds-on-another) |
| `scoring/faults.yaml` | What counts as a fault, for [`score`](scoring.md); may be left out. `scoring/results.md` is the page `score --write` makes |
| `scoring/referee/` | The step that the two [referees](scoring.md#referees) are asked; may be left out. `scoring/rulings.yaml` holds a person's word on what one of them alone finds |
| `README.md` | The front page; the runner draws the [diagram](#the-pages-the-runner-writes) in it |
| `rules/<name>.py` | The fixed rules of one workflow, one function each; its `workflow.yaml` names the file. What several of them import lies beside them |
| `shared/` | Texts that several prompts are given. The name is a habit: the runner reads what a file names, wherever it lies |
| `<group>/records.json` | Every record the workflows in that folder take or give, described once |
| `<workflow>/workflow.yaml` | The steps in order, and what the workflow takes and gives |
| `<workflow>/records.json` | The same as a group's, for this workflow alone, in place of it |
| `<workflow>/<prompt>/` | A step's folder: one call of a model |
| `<workflow>/<layout>.yaml` | A layout |
| `<workflow>/README.md` | The page of the workflow, written by the runner |
| `tests/runs/<run>.json` | [A whole run](#a-whole-run) of a workflow or of a chain, on stored answers |
| `tests/prompts/<prompt>/<form>/<case>/` | [A test case](projects.md#test-cases) of a prompt |
| `tests/open-points/<prompt>/<form>/<case>/` | A test case that waits for a decision. `test` leaves it alone, and `rank` runs it when `--pack tests/open-points/<prompt>` names its folder |

A workflow or a step can also lie in no project, with no `pipeline.yaml` in its folder or one above it. It runs the same.

### A path in a project file

**A file is named by its bare name when it lies in the same folder, and otherwise by its path from the project's top folder, never with `..`.**

| Written in `garden/2-advice/advise/step.yaml` | The file |
|---|---|
| `prompt.md` | `garden/2-advice/advise/prompt.md` |
| `shared/retry.md` | `shared/retry.md` |
| `garden/2-advice/words.md` | `garden/2-advice/words.md`: a folder in the name, so the path is whole |

This holds for every name of a file or a folder in `pipeline.yaml`, `workflow.yaml`, `step.yaml`, a pointer, a line `{{include FILE}}` and `from` of a line-up file. The top folder is that of the project the naming file lies in; in no project it is the folder of the workflow, or of a step in no workflow, and for any other file its own. So a file in the top folder itself can be named only by a file beside it. A path with `..` or `.` in it, or one that starts at `/`, is refused, and the message says what to write in its place.

### A project inside another

A folder of a project that has a `pipeline.yaml` of its own is another project, such as one linked at a version. A command run in it or pointed at it works on that project alone, and one run above it leaves it out: its workflows are not looked for, tested, ranked or written to, and naming one of its workflows in `pipeline.yaml`, or one of its prompts in a `workflow.yaml`, is refused. A pointer and a file under `sealed_with` or `cases_rest_on` may not lead into it either.

What the project around it can use of it: the files a `step.yaml` names under `prompt`, `input`, `answer` and `retry`, by their path; a text that a prompt [takes in](steps.md#text-that-several-prompts-share) by a line `{{include FILE}}`; and its line-up, by [`from`](line-ups.md#a-line-up-file-that-builds-on-another).

## `workflow.yaml`

```yaml
decides: What grows in each bed.
about: The notes of one walk through a garden, bed by bed.
rules: rules/bed_log.py
takes: [beds, notes, logs, last_sheet]
gives: [logs, sheet, last_sheet]
steps:
  - title: Read each bed's unread note
    each: beds
    only_when: the bed has an unread note
    prompt: read-bed
    input: read_bed_input
    writes: readings
  - title: Enter the readings into the logs
    rule: enter_readings
    writes: logs
```

| Key | Meaning | Value |
|---|---|---|
| `decides` | What the workflow settles, in one sentence | text |
| `about` | The few words a reader needs before the steps | text |
| `rules` | The file of its [rules](#a-rule), and of those that the checks of its prompts name; left out when there is none | `rules/NAME.py`, directly in the top folder's `rules/` |
| `takes` | The records it is handed; all must be there, and no other | a list of names from its [`records.json`](#recordsjson) |
| `gives` | The records it hands back | a list of names from the same file |
| `steps` | The work, in the order it is done | a list of steps |

A step has a `title`, exactly one of `rule`, `prompt` and `layout`, and `writes`:

| Key of a step | Meaning | Value |
|---|---|---|
| `title` | What is done, in one sentence | text |
| `rule` | A fixed rule | a function of the file under `rules` |
| `prompt` | A call of a model | the step's folder, [as any file is named](#a-path-in-a-project-file) |
| `layout` | Lists of items printed as text by a [layout file](#a-layout-file) | the file, named the same way |
| `input` | The rule that prepares what the prompt or the layout is given; stands with each of them | a function of the file under `rules` |
| `each` | One call for each item of a list; only with `prompt` | the name of a record that is a list |
| `only_when` | When the call is made, in words; only with `prompt`. The runner does not evaluate it: it allows the input rule to answer "no call" | text |
| `writes` | Where the result goes. It takes the place of the whole record that stood there | a name; with `rule` also a list of names |

## How a workflow runs

1. What is handed in is held to `takes` and to the descriptions of its records. Nothing has a default: a record that is missing, unknown or of another shape stops the run.
2. The steps run from top to bottom. A step reads what its function takes: the records handed in, and what the steps above wrote.
3. **A rule** is called and what it returns is written.
4. **A prompt:** its text is that of the files its step lists, without the [header block](steps.md#header-blocks) that may stand at the top of one between two lines `---`. Its input rule is called, under `each` once for every item of the list as it stood when the step began. Every input is held to the description the step's folder names for its form, before any call is paid for. The calls go out together. Each answer is stored when it arrives and is checked, and sent back when a check asks for it, as often as the step allows. When none is accepted the run stops and nothing is handed back. Without `each` the answer is written; with it, a list of `{"item": …, "answer": …}`, one for each call made, in the order of the list and not of arrival.
5. **A step is skipped when it reads a record that is not there,** because the prompt that would have written it made no call. A record that stood before stays as it was, and a step that reads it runs. In the garden, without an unread note there are no `readings`, and the step that enters them is skipped.
6. **The layout** is filled from what its input rule gives.
7. At the end the records in `gives` leave, and of each only the fields its description names.

The runner refuses a workflow file, before anything runs, in which

- a key is unknown, or a name in `takes` or `gives` is not in `records.json`;
- a step or a check of a prompt names a function that the file under `rules` does not have, or one without a docstring;
- `rules` is missing though a rule is named, or names a file outside the top folder's `rules/`; or the workflow's own folder still holds rules, in a project;
- a step reads a name that is neither taken nor written above it;
- a step that may be skipped writes a name that did not stand before, unless it is a prompt; or `gives` has a name that may not be there at the end;
- a record is named `item`, which is the runner's own word.

A YAML file of a project holds one document: a second one, after a line `---`, is refused.

## A rule

A rule is a function of the file that `workflow.yaml` names under `rules`. All rules of a project lie in its folder `rules/`, one file for each workflow, so that the folders of the prompts hold text and configuration alone. Its parameters are the names of the records it takes, `item` for the item under `each`; its docstring says what it does and is written nowhere else.

```python
def drop_lost_beds(beds, logs):
    """A log leaves with its bed."""
    held = [bed["id"] for bed in beds]
    return {"logs": [log for log in logs if log["bed"] in held]}
```

**How it is run.** The runner calls the function that a yaml file names, in a process of its own for each call; Python 3.11 or later. The file holds the functions and nothing that calls them. The records go in as one JSON object on standard input, only those the function takes; the result comes back as one JSON object on standard output. It has 5 seconds and an empty environment (`HOME` and `PATH` go to `python3` alone, because it can be a launcher that looks for the real one), so the same input always gives the same output, as long as the files it may open stay the same.

**What it may do.** It imports the standard library and the files beside its own in `rules/`, looked for in this order: a file named as a module of the library is never found, and neither is a package installed on the machine. It should open no connection, no clock and no environment, and no file but one with words for a model, which it finds from its own `__file__`. The runner does not fence it in. Anything on standard error, another exit code, a lapsed time or output that is not one JSON object stops the run: nothing is handed back and nothing is repaired. A rule that cannot do its work raises an error; it never guesses.

**What it returns** is one object whose keys are exactly the names under `writes`, also when that is one name: `{"logs": […]}`.

**The files it may open** are those a step lists under [`sealed_with`](steps.md#the-words-a-rule-gives-the-model), so that a changed word needs a new version of the prompt. A rule belongs to a workflow and not to one step, so what counts is where its words go: each prompt that is given words of a file lists that file, also when they reach it by a record that another rule wrote. A file for two prompts is listed by both. A file that no step lists is opened by no rule. The runner checks that a listed file is there and sealed, not that a file a rule opens is listed.

### A rule that prepares a prompt's input

It answers one of two things, and writes nothing itself:

| Answer | Meaning |
|---|---|
| `{"form": "update", "input": {…}}` | Make the call in this form of the prompt, with this input |
| `{}` | No call. Allowed only where the step has `only_when` |

Under `each` it is called with one `item` at a time and answers for that item alone: a bed with nothing unread gets `{}`, one never read `{"form": "new", …}`, one read before `{"form": "update", …}`, all in one step. When every item gets `{}`, the prompt made no call.

### A rule that prepares a layout's input

It returns `{"now": {…}, "before": […]}`:

- `now` holds the lists the layout file names under `reads`.
- `before` holds the statements to compare with, from the layout step of last time, `[]` the first time.

### A rule that a check names

A check of a prompt can name a function too ([how](steps.md#a-check-by-a-rule)). It takes `input` and `answer`, both and no other, and returns `{"faults": […]}`. The check names the function alone: its file is the one under `rules` in the `workflow.yaml` of the folder the step lies in, and a `script` beside it is refused. The step is refused before any call when it lies in no workflow's folder, the file does not load, the function is not there, has no docstring or takes something else. The function stands on the workflow's page, like any other rule.

## `records.json`

One description, under the rules of [the descriptions](steps.md#descriptions) of a step: an object whose properties are the records. A name in a workflow file means the record of that name in the `records.json` of the workflow's own folder, or, where it has none, in that of the folder above it. A name a workflow writes and does not give is not in it.

A record that is taken or given is always there, so `required` names every record. Inside a record a field that `required` names is always there; one that it does not name may be left out, and one whose type allows it may be null ([how](steps.md#descriptions)). Of a record that is handed on, the fields come in the order of `required`, then those that may be left out, by name.

**A pointer** stands in place of a block that another file describes, so that each block has one home: `{"$ref": "FILE#/properties/NAME"}`, with `FILE` named [as in every project file](#a-path-in-a-project-file). It may stand in a `records.json` and in the description of a prompt's input, alone, without a description beside it, and may lead to any file of the project. One that leads to no block or in a circle is refused. The description of an answer takes none, because it is sent to the model whole.

```json
"beds": {"$ref": "afterwards/3-second-look/look/input.json#/properties/beds"}
```

## `pipeline.yaml`

A list, in the order of the work:

```yaml
- retry: {text: shared/retry.md, times: 1}
- private: Walking the garden
- chain: garden
  workflows: [garden/1-bed-log, garden/2-advice]
  gives: [logs, last_sheet, advice]
- workflow: afterwards/3-second-look
  only_when: there is advice
```

| Entry | Keys beside it | Meaning |
|---|---|---|
| `retry` | – | The [retry](steps.md#when-an-answer-is-sent-back) of every step of the project that states none of its own: `text` and `times`, or `{times: 0}` for none. At most one such entry; it is no part of the order. A step that states its own states all of it: nothing is taken over from here |
| `private` | – | Work outside this project, in words. It comes after the entry above it and before the one below |
| `chain` | `workflows`, `gives` | Workflows that run one after another: the name of the chain, their folders by the path from the project's folder, the records it hands back. No workflow has the chain's name as its path |
| `workflow` | `only_when`, in words, or left out | A workflow that runs by itself: its folder, by the path from the project's folder. With `only_when` it comes after the entry above it, when that holds |

Two entries of `chain` or `workflow` with neither `private` between them nor `only_when` at the second are independent: their order means nothing, and the [diagram](#the-pages-the-runner-writes) draws no arrow between them. A workflow in which no model is asked has the last part of its path as its name there, or the whole path where two of the project share that part.

**The join is by name.** In a chain a workflow receives each record it takes from the latest workflow before it that gives a record of that name, otherwise from what the chain was handed. The chain hands back the records under `gives`, each from the latest workflow that gives it. What a chain must be handed follows from this: every record a workflow takes that none before it gives. A name nobody gives stops the run before any model is called. When both workflows describe the record in files of their own, the giver's description must fit the taker's: the same fields, the same types (a whole number is a number too), no word outside the taker's `enum`, and nothing left out or null that the taker needs. The giver may lack a field that the taker allows to be left out. A chain where it does not is refused when it is read.

A `workflow.yaml` in the project that `pipeline.yaml` does not name is a failure of `test`, but for those of a [project inside it](#a-project-inside-another), and neither `test` nor `call` runs it.

## A layout file

A layout prints lists of items as texts, so that every word of a text and every choice of its arrangement can be read and questioned. It also notes against last time which of the items are new, changed or gone.

```yaml
reads:
  beds: [id, name]
  plants: [bed, plant, state, quote]
sets:
  healthy: plants[state=growing]
statements:
  - of: healthy
    name: "{bed}.{plant}"
    changed_by: [quote]
    on_update: {send: sheet, only: "beds[id={bed}]"}
texts:
  sheet:
    - each: beds[]
      as: bed
      line: "{bed.id} {bed.name}"
      blocks:
        - each: plants[bed={bed.id}]
          as: entry
          line: "  {entry.plant} [{mood}] {entry.quote|(no words found)}"
          slots: moods
parts:
  moods:
    mood:
      - when: {state: {equals: growing}, quote: not_empty}
        text: well
      - text: "{entry.state}"
```

| Word | Meaning |
|---|---|
| `reads` | The lists it is given and the fields each item must hold; a missing field stops the run. No field is named `name` or `list`, which every statement is given here |
| `sets` | A named selection, usable as the start of a path. One that leads back to itself is refused |
| `statements` | The items that have a name. For each kind: `of`, the items; `name`, the name an item gets, and items with one name are one statement; `changed_by`, the fields that make it changed when they differ from last time; `on_update`, what a new, changed or gone statement of this kind has sent on an update: the text `send` names, and of the list in the path `only`, the items that path selects and no other; without `only`, that text whole. A text no statement sends is empty |
| `texts` | The texts it writes, each a list of blocks |
| `each`, `as` | One line for every item the path selects, in the order found; `as` names the item for the paths and lines under it (`{bed.id}`) |
| `where` | Keeps the items that pass: a test of a field, or `has_none`, a path that must select nothing |
| `once_per` | Keeps the first item for each value of the fields, taken together |
| `line` | The text of the line; `{name}` is a slot: a field of an item, or one the part named under `slots` defines |
| `blocks` | The blocks under a line, printed after it for the same item |
| `slots` | The name of the part that defines the line's other slots; one that `parts` does not have is refused |
| `parts` | Slots written once and used in several lines; a part sees the names (`as`) of the line that uses it. Each slot is a list of choices: the `text` of the first whose `when` holds; a choice without `when` always holds, so it stands last. A slot that leads back to itself, by its own text or test or through other slots, is refused |
| `{field\|words}` | The words stand in when the field is empty; null is empty |

A test is `{equals: VALUE}`, `empty` or `not_empty`, as in [the checks](steps.md#checks) of a step; on a bare field it reads the item of the nearest `each`. A slot's name is never a field's name. A line break inside a value that fills a slot, with the spaces around it, becomes one space.

**The step writes** one object of six names: `texts` (each text whole), `update_texts` (each cut to what is new, changed or gone), `statements`, and the lists of names `new`, `changed` and `gone`. An item of `statements` carries every field `now` gave it, and also its `name` and the `list` it came from. Hand them back and give them in as `before` the next time.

## The tests

The tests of a project lie in `tests/`, in its own folder; a [project inside it](#a-project-inside-another) has its own.

| What is tested | How | Where |
|---|---|---|
| The files of the project and how the steps work together | `cheapshot test` | `tests/runs/` |
| The two answers written by hand beside a test case of a prompt | `cheapshot test` | `tests/prompts/` |
| The answers of a model | [`cheapshot rank`](projects.md#rank-the-models) | `tests/prompts/` |
| A rule by itself | a test framework for Python; the runner takes no part | where that framework finds it, such as `tests/rules/` |

A name under `tests/prompts/` that is no prompt of the project fails `test`, and so do two prompts of one name, because their cases would lie in one folder. `referee` there is the prompt of the [referees](scoring.md#referees). Other folders in `tests/` are not looked at. A workflow in no project has `tests/` in its own folder.

### A whole run

A whole run is one file directly in `tests/runs/`, of the same form for a workflow and for a chain. Each workflow and each chain has one or more, or `test` fails:

```json
{
 "what": "The sheet has changed.",
 "of": "garden/2-advice",
 "given": {"sheet": {"...": "..."}, "advice": ""},
 "answers": [{"prompt": "advise", "form": "only", "answer": {"advice": "Water the leeks."}}],
 "handed_back": {"advice": "Water the leeks."},
 "second_run": {"sheet.new": []}
}
```

| Key | What it holds |
|---|---|
| `what` | What the run shows |
| `of` | What is run: a workflow by its path, as `pipeline.yaml` names it, or a chain by its name; a workflow in no project by the name of its folder |
| `carried_from` | The run it goes on from, by the name of its file without `.json`; may be left out |
| `given` | The records handed in. With `carried_from`, they are laid over what that run handed back, as far as it is taken |
| `answers` | Every call in order, as the model is taken to have answered: `prompt`, `form`, `item` under `each`, `answer`; `[]` when none is made |
| `handed_back` | The records that must come out |
| `second_run` | The settings of a second run; may be left out |

A call that is not listed, or a listed one that is not made, fails the run. The runner does its own work on a stored answer as on a live one. What a layout prints is a record like any other, so a run in which no call is made can test a layout alone.

**The second run** proves that nothing new means no call. A run with `second_run` is run once more on what it was given, with what it handed back laid over it and then the settings of `second_run`:

```json
"second_run": {"notes[].unread": false}
```

A setting is a path and the value set there; `[]` is every item of a list. No call may be made, and the same records must come back, but for what a layout wrote: there `new`, `changed` and `gone` are empty, and so is every text of `update_texts`.

## The pages the runner writes

`README.md` in each workflow's folder, from `workflow.yaml` and the sentences of the rules; and the diagram on the project's front page, between the lines `<!-- diagram: start -->` and `<!-- diagram: end -->`, from `pipeline.yaml` and the workflow files. The diagram has a box for each `private` entry and for each step that a model does, one under the other: the name of the prompt, and under it the step's title. It leaves out the workflows and chains, the fixed rules and layouts, and how often or when a call is made: `pipeline.yaml` and the workflows' pages say that. A workflow in which no model is asked is one box, with its name and "no work of a model". Neither the pages nor the diagram are edited by hand: `cheapshot test --write` writes them, and `cheapshot test` fails when one is not what it would write.
