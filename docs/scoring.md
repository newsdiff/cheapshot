# Score the line-ups

`score` compares line-ups by the faults in their answers. It reads the [lines of calls](projects.md#the-line-of-each-call) that `rank --calls` and the runs of workflows write, and gives each line-up a score for each prompt, with a winner. It calls no model, unless you ask for [referees](#referees).

```bash
mkdir -p ~/calls
cheapshot rank --use first --store ~/answers --draws 3 --calls ~/calls/first.jsonl
cheapshot rank --use second --store ~/answers --draws 3 --calls ~/calls/second.jsonl
cheapshot score ~/calls/first.jsonl ~/calls/second.jsonl --write
```

`score` prints a page with the results. `--write` also writes it to `scoring/results.md`, and `--page FILE` writes it to another file. The page names line-ups and kinds of fault, never a model, and quotes no answer.

## The table of faults

The file `scoring/faults.yaml` in the project defines what counts as a fault and how much. cheapshot itself knows no kind of fault and no prompt by name.

```yaml
weights: {heavy: 10, medium: 3, light: 1}
kinds:
  dry-bed-passed-over:
    class: heavy
    charged_to: [advise]
    found_by: [key]
    what: A dry bed is passed over.
  no-answer-kept:
    class: medium
    charged_to: all
    found_by: [runner]
    shown_by:
      count: call
      where: {missing: {in: [refused, late]}}
    what: The model was asked and no answer could be kept.
  advice-struck:
    class: medium
    charged_to: [advise]
    found_by: [review]
    shown_by:
      step: second-look
      count: remarks[]
      where: {action: {equals: strike}}
    what: The second look strikes a piece of advice.
```

| Key of a kind | Meaning |
|---|---|
| `class` | `heavy`, `medium`, or `light`, or `none` for a kind without weight |
| `charged_to` | A list of the prompts that can make the fault, `all`, or `nobody`, which goes with the class `none` |
| `found_by` | A list of `runner`, `key`, `review`, and `referee`, described in the next table |
| `shown_by` | For `runner` and `review`, how the fault is found. `count` and `where` work as in a [check](steps.md#checks), on objects of what was answered, never of the input |
| `what` | The fault in words |
| `listed` | `true` names a fault on the page that is charged to nobody. Otherwise it is left out |
| `form` | `missed`, for a kind with `referee` that no referee is asked for |
| `moves_charge` | `true` for a fault that a referee finds in a [review](#what-counts) |

| Found by | What is a fault |
|---|---|
| `runner` | What `shown_by`, without `step`, counts on the line of a call. It reads `sent_back`, `recorded_faults`, `error`, and `missing`, under the name `call`. A kind without `shown_by` isn't counted: `test` and `score` print a `NOTICE`, and no page is written |
| `key` | A test case whose answer fails a row of its key. It is one fault, of the `kind` that the case names |
| `review` | Each item that `shown_by` counts in the answer of the prompt in `step`. It is charged to the one prompt that the kind names. Reviews count only in whole runs, because on a test case the reviewer was given an invented answer |
| `referee` | What both [referees](#referees) find in an answer |

## How the score is counted

**The score** is 100 − 100 × weighted faults ÷ answers owed. It can be below 0. An answer is owed for each case in each draw, and in a whole run for each input that a prompt was given. Only faults count, not how much an answer reports.

**The winner** has the higher score, and keeps the lead when the other line-up is forgiven its one gravest fault. Otherwise the row says `level`, and who is ahead by how much.

**One item of an answer counts once,** at its gravest fault. A fault that names no item, such as a failed key or an answer that was sent back, belongs to the whole answer, which counts as one item too.

**The prompt's own fault** is a fault that every line-up makes on the same case in more than half of its draws. It is listed under the prompt and charged to no line-up. Two models are needed to show one: where line-ups share a model, its faults are its own.

### What is left out

The following is left out for every line-up, and named on the page:

- A case that one line-up wasn't asked in every draw, was given another input for, or has no answer to for a reason other than the model.
- A whole run that one line-up lacks or didn't finish. That line-up can't win in whole runs. A run that ended between two calls looks finished, so hand in only the lines of finished runs.

### Versions, forms, and settings

- Two versions of a prompt, or a draft next to the text it changes, get a column each. Give the lines of each in a file of its own.
- If a line-up answered the forms of a prompt with different models or settings, the prompt gets a row for each form, for every line-up, because a single score would belong to no model. In whole runs, it keeps one row, because a review names the prompt and not the form.
- Of two lines for the same draw, the last one counts.
- A line whose profile no line-up gives to the prompt is refused. So is a line-up that answered one form of a prompt with two models or settings.

### Whole runs

Lines without a test case belong to whole runs, which get a table of their own. `NAME=FILE` says which run a file is of. Without it, the name is that of the file. All files of one run have one name, also those of another line-up on the same material:

```bash
cheapshot score walk-1=../runs/first/out.calls.jsonl walk-1=../runs/second/out.calls.jsonl
```

### Costs and tokens

The page also shows the following:

- The tokens for each answer, if the lines report them: input, cached input, output, and thinking.
- What the calls of each line-up would cost at the prices of an API, including retries, and how many times the cheapest line-up that is. A cost is shown only if every answer that is owed has one, from its `cost_usd` or from the [`rates`](line-ups.md#the-line-up-file) of its profile in `lineup.yaml`.

If the maker reports a `cost_usd`, that is the cost of the call. The `rates` are used only if none is reported.

## The file of faults

`score` writes a line for each fault to the file that `--faults` names, or to `faults.jsonl` next to the first input file. Each run writes the file anew.

| Key | Contents |
|---|---|
| `charged_to`, `profile`, `lineup`, `version`, `prompt` | Whose fault it is. `profile` is `""` for what a review charges to a prompt that two profiles answered in the run |
| `run` or `case`, `step`, `form`, `draw` | Where the fault shows. `step` is the prompt whose call shows it, which for a review is the reviewer |
| `item`, `evidence` | The part of that call's answer, `""` for the whole answer, and what shows the fault |
| `kind`, `class`, `source` | The kind of fault, its class, and who found it |
| `rule`, `about` | For a fault that a referee finds, the instruction that is broken, in its own words, and the names it is about. Otherwise empty |
| `finding` | The name of what only one referee finds, for a [ruling](#rulings). Otherwise left out |
| `state` | `counts`; `covered`, if the item already counts for a fault at least as grave; `prompt's own`; `not ours`, if it is charged to nobody or to an answer that isn't among the lines; `undecided`, if only one referee finds it; `ruled out`, if a person says that it is no fault; `moved`, if the review that charged it was wrong |

If a line has real data, nothing is written inside a Git work tree.

## Referees

Two models can read each answer and name its faults. This needs two things: [`referees`](line-ups.md#the-line-up-file) in the line-up file, and the prompt that they are asked, a [step](steps.md) in the folder `scoring/referee`, outside every workflow. Without them, `score` works as described above.

```bash
cheapshot score --prove --store ~/answers --ask                                      # 1. do the referees judge correctly?
cheapshot score ~/calls/first.jsonl ~/calls/second.jsonl --store ~/answers --ask     # 2. what do they find?
cheapshot score ~/calls/first.jsonl ~/calls/second.jsonl --store ~/answers --write   # 3. write the page
```

No model is called without `--ask`. Every reading is kept in `--store`, is found [as any answer is](steps.md#keep-every-answer), and is never asked for twice. If one is missing, the row says `not judged yet: N`, and the prompt has no winner. The exit code isn't zero if a referee that was asked left one out.

A profile that serves a line-up in the files, or that has the same model as one, can't be a referee for them. Neither can one that may not read real data if a line has some.

### What a referee gets and answers

| Field of the input | Contents |
|---|---|
| `instructions` | The text that the judged step was given |
| `input` | The input of that step |
| `items` | Its answer in parts, each as `{item, content}`. An item is an entry of a list, such as `differences[2]`, or what stands beside the lists, such as `summary`. An empty list gives none |
| `kinds` | The faults to look for, each as `{name, class, what}`: those in the table that a referee finds and that are charged to this prompt |

A referee isn't told the profile, the line-up, the draw, or the case. If two line-ups gave the same answer, it is read once, and the order of the calls reveals nothing.

It answers with `{"faults": [{"item", "kind", "rule": {"first_words", "last_words"}, "about": [names], "reason"}]}`. An empty list is a complete answer, and `item` is `""` for something that was left out.

The `input.json` and `output.json` of the step must describe exactly this. For a value of any shape, use `"type": ["object", "array", "string", "number", "boolean", "null"]`, which only the description of an input can have. The step has one form and `reads_raw_articles: true`, and its checks send back anything that wasn't given:

```yaml
checks:
  - {name: every item is one that was given or empty, on_fail: retry, each: "faults[].item", must: {in: ["", "input.items[].item"]}}
  - {name: every kind is one that was given, on_fail: retry, each: "faults[].kind", must: {in: "input.kinds[].name"}}
  - name: the rule quoted stands in the instructions
    on_fail: retry
    each: faults[]
    must: {find_quote: {first_words: rule.first_words, last_words: rule.last_words, in: input.instructions}}
  - {name: every name stands in the input, on_fail: retry, each: "faults[].about[]", must: {stands_in: input.input}}
```

### What counts

| The referees name | Result |
|---|---|
| One item under one kind | One fault |
| One item under different kinds | One fault, of the lighter kind. If the key of the case failed and one of them names its kind, the fault is of that kind |
| Something left out (`item: ""`) | One fault, if the kind is the same and one name in `about` is the same |
| Something that only one of them names | `undecided`: it counts for nobody and is listed on the page |
| The kind of a key that failed on this answer | One fault together with the key's, even if only one referee names it |
| In a whole run, a kind with `moves_charge: true` on an item of a review | The review is charged. The faults that it charged to another prompt for that item are taken back (`moved`) |

In whole runs, the referees read only the answers of the reviewing prompts, which are those that a `shown_by` names as `step`. Each review that charges a prompt needs a kind with `moves_charge: true`.

### Rulings

A person decides what is undecided, in `scoring/rulings.yaml`. If a line has real data, the file is `rulings.yaml` next to the page, or next to the file of faults if there is no page.

```yaml
- finding: 3f9a01c2b7de
  is_fault: true
  why: The sheet says it in its second line.
```

`finding` is the name on the page and in the file of faults, `is_fault` is `true` or `false`, and you can leave out `why`.

### The proof

`score --prove` tests the referees themselves and reads no lines of calls. Each referee reads the `right-answer.json` and the `wrong-answer.json` of every test case, or with `--prove DIR` of those under that folder. In the wrong answer, it must name the `kind` of the case. In the right answer, it must find nothing heavy or medium.

The command prints how many of each a referee got right and which cases it missed. It exits with a non-zero code while a case is missed or not judged yet. No page is written until the proof holds for every test case of the project. The result isn't saved: it is counted again from the store each time, and a referee, a prompt, a kind, or a case that changed is a question without an answer.
