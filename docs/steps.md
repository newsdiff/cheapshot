# Steps

A *step* is a folder that holds one prompt: its text, a description of its input and its answer, and the checks that an answer has to pass. This page describes how to run a step, the file `step.yaml`, and how answers and versions are kept.

## Run a step

`call --step` runs a step on the profile that the [line-up](line-ups.md) gives it, or on the one that `--profile` names. The folder [`examples/delivery-note`](../examples/delivery-note) is a complete step:

```bash
cheapshot call --step examples/delivery-note --lineup examples/lineup.yaml -i examples/delivery-note/input.jsonl
```

Each input line has an `id` and an `input`, and each output line has the answer in `text`:

```json
{"id":"n1","input":{"order":[{"id":"o1","goods":"12 oak shelves"}],"note":"..."}}
```

```json
{"id":"n1","model":"...","draw":1,"sealed":true,"text":"{\"lines\":[...]}","usage":{...},"recorded_faults":[]}
```

A step can have several *forms*, which are variants of its prompt. If it has more than one, choose one with `--form`.

## `step.yaml`

```yaml
step: delivery-note
tier: extraction
version: 1
forms:
  new:
    prompt: [prompt.md, new.md]
    input: input.new.json
answer: output.json
retry: {text: retry.md, times: 1}
checks:
  - name: every line of the order is answered
    on_fail: retry
    each: input.order[].id
    must: {in: "lines[].order_line"}
```

| Key | Meaning |
|---|---|
| `step` | The name of the step, which is the name of its folder |
| `tier` | `extraction` or `judgement`, see [Line-ups](line-ups.md) |
| `version` | The version of the prompt, see [Seal a version](#seal-a-version) |
| `forms` | The forms by name. `prompt` lists the files of the text, which are joined with a blank line and sent first. `input` is the [description](#descriptions) of the input, which follows as compact JSON |
| `answer` | The description of the answer |
| `retry` | The text that goes with an answer that is sent back, and how often that can happen. With `{times: 0}`, no answer is sent back, and a text is refused. A project can [state the retry once](project-files.md#pipelineyaml) for all its steps |
| `checks` | The [checks](#checks) that an answer has to pass |
| `reads_raw_articles` | `true` for [restricted input](line-ups.md#restricted-input) |
| `sealed_with` | Files with [words that a rule gives the model](#the-words-a-rule-gives-the-model) |
| `cases_rest_on` | Files that [the test cases rest on](#what-the-test-cases-rest-on) |

Any other key is refused. Files are named [as in every file of a project](project-files.md#a-path-in-a-project-file). A fault in the folder is reported before any call is made.

### Text that several prompts share

Put the text in a file of its own, and take it in with a line of this form in a file under `prompt` or `retry`:

```text
{{include shared/how-to-read-a-label.md}}
```

The line is replaced by the text of that file, without the line breaks at its end. The model, the fingerprint, the [seal](#seal-a-version), and a [referee](scoring.md#referees) all get the text as if it stood there, so a change to the shared file changes every prompt that takes it in.

A file that isn't there is refused. So is an included file that contains such a line itself, and `{{include` anywhere but in a line of exactly this form.

### Header blocks

A header at the top of a prompt file isn't sent to the model. A file under `prompt` or `retry`, or an included file, has a header if its first line is `---` and the next line starts with a key, such as `name:`. Everything up to the next line `---` is then left out, with the empty lines after it. The header must be YAML. One that isn't, or that has no closing line, is refused. A header is under no [seal](#seal-a-version), so you can change it without a new version.

If a file starts with a horizontal rule, leave an empty line after the rule. The file is then sent whole.

## Descriptions

The input and the answer are described in a part of JSON Schema that the strict mode of every maker accepts: `type`, `properties`, `required`, `additionalProperties`, `items`, `enum` for strings, and `description`. No object can allow a property that isn't described.

- **In the answer,** every object requires all its properties, and nothing can be null.
- **In the input,** and in a [`records.json`](project-files.md#recordsjson), a key can be missing if `required` doesn't list it, and can be null if its type allows it: `"note": {"type": ["string", "null"]}`. If it has an `enum`, list `null` there too. Always write `required`, as `[]` if every key can be missing.
- **A pointer** takes the place of a block that [another file describes](project-files.md#recordsjson). The input can have pointers, and the answer can't.

An input that doesn't fit its description gives a line with an `error`, and no call is made for it.

The model is held to the description of the answer by the service (`response_format` or `output_config.format`) or by the command (`--json-schema`). cheapshot checks every answer again, because some servers that speak the OpenAI format don't know `json_schema`.

## When an answer is sent back

An answer is sent back if it is cut off, refused, not JSON, or of another shape, or if it fails a check with `on_fail: retry`. The model gets the same prompt followed by the retry text, and the input with two more fields: `faults_in_last_answer` and `last_answer`. If the answer still fails after the number of retries in `times`, the line has an `error`.

| Field of the output line | Meaning |
|---|---|
| `recorded_faults` | The checks with `on_fail: record` that failed on the answer that was kept: `{"check": name, "items": number}`. A [check by a rule](#a-check-by-a-rule) adds its `sentences` |
| `tries` | Every answer that wasn't accepted, with its `faults` and `usage` |

## Checks

A check has a `name`, an `on_fail`, and one of two conditions. `on_fail` is `retry`, which sends the answer back, or `record`, which keeps the answer and notes the fault.

| Condition | The check passes if |
|---|---|
| `each: PATH` (or a list of paths) with `must: TESTS` | Every value that the path finds passes the tests, or it finds none |
| `count: PATH` with `is: N` or `is: {min:, max:}` | The path finds that many values. `where: TESTS` counts only those that pass the tests, and `per: FIELD` (or a list) counts separately for each value of the field |

`form: NAME` limits a check to one form.

### Paths

A path reads the answer, or the input if it starts with `input.`.

| Path | Finds |
|---|---|
| `lines[].state` | The `state` of every line |
| `lines[state=short, remark=empty]` | The lines that match. `{field}` inside the brackets is a field of the item that is being checked |
| `item.parts`, in `must` and `where` | A field of the item that is being checked or counted, as in `each: lines[]`, `must: {main_part: {in: item.parts}}` |

- In a list after `in`, a text is a path if its first part is `input` or a top-level key of the answer, or if it starts with `item.`. Any other text is a value. For this reason, no top-level key of an answer can be named `item`.
- A path into the input that no form of the check has is refused. In the key of a test case, so is one that the form of the case doesn't have.
- No path finds what an input leaves out or a null. `count: input.note` is 1 if there is a note, and 0 if not. As a field of an item, it is empty, equals nothing, and contains no text.

### Tests

| Test | Passes if the value |
|---|---|
| `equals: V` | Is V. Capital letters count |
| `in: [V, ...]`, `in: PATH`, `in: [PATH, ...]` | Is one of them |
| `contains: T`, `contains_any: [T, ...]`, `lacks: T` or a list | Contains the text, one of the texts, or none of them. Capital letters don't count. In a list, a whole item has to match |
| `stands_in: PATH`, `stands_in: [PATH, ...]` | Is a text whose words stand together, whole and in this order, in a text or number at any depth of what the paths find. Words are compared as in `find_quote` |
| `empty`, `not_empty` | Is, or isn't, one of these: a list without items, a text that is empty or only spaces, null, or missing |

You can combine tests:

- `{state: {equals: short}, remark: not_empty}` tests the fields of an object, and all tests have to pass.
- `one_of: [TESTS, ...]` passes if exactly one of the tests passes.
- `{count: 'item.parts[]', is: {min: 2}}` counts inside the item, with `where` and `per` as in a check. In that `where`, `item` is the part.

### Find a quotation

`find_quote: {first_words: FIELD, last_words: FIELD, in: PATH}` passes if the first text that contains the first words also contains the last words, after them or starting at a word inside them.

- Case, punctuation, line breaks, stress marks, and soft hyphens don't count. Any other accent or vowel mark is part of its letter. A text that writes it as a character of its own (`и` and a breve for `й`) differs from one that writes the letter as one character.
- Words have to be whole. `armed` isn't found in `unarmed`, and neither the first nor the last words can begin or end at a hyphen inside a word, so `president` isn't found in `vice-president`. The whole compound is found, also with a space instead of the hyphen.

### Keep the passage a check found

If `find_quote` is the only test in `must`, the check can also write the passage that it found into the answer:

```yaml
  - name: the words quoted are in the note
    on_fail: record
    each: lines[]
    must:
      find_quote: {first_words: first_words, last_words: last_words, in: input.note}
    write_into: quote
```

The passage goes from the first words to the last, in the characters of the text. It is written into the field `quote` of each item that is checked, or `""` if it wasn't found.

The model never writes this field, so `output.json` can't contain it. The field is in the `text` of the output line, whose keys are then in alphabetical order. The store keeps the answer as the model gave it.

### A check by a rule

For a check that these conditions can't express, write a function in Python. It belongs to the rules of the [workflow](project-files.md#a-rule) that the step is part of, in the file that `workflow.yaml` names under `rules`. The check names only the function:

```yaml
  - name: the remarks follow the writing rules
    on_fail: retry
    rule: remarks_are_plain
```

```python
def remarks_are_plain(input, answer):
    """A remark is a plain sentence."""
    return {"faults": [f"no full stop: {line['remark']}" for line in answer["lines"] if not line["remark"].endswith(".")]}
```

The function takes the `input` of the step and the `answer` of the model, and returns `{"faults": ["a sentence", ...]}`, with an empty list if the check passes. Each sentence is sent back to the model as the name of a failed check is, or recorded under `sentences`.

The function runs like [any other rule](project-files.md#a-rule). If it fails, the run stops: no new call is made, and the line contains the answer and an `error`. The step is refused before any call if it isn't in the folder of a workflow, if the file doesn't load, or if the function isn't there, has no docstring, or takes other arguments.

## Keep every answer

With `--store DIR`, `call` writes each answer to a file of its own as soon as it arrives, before the next call. It never asks again for an answer that is there. A second run judges the stored answers by the checks as they are now and marks them `"from_store": true`, so you can try a changed check without a call.

```bash
cheapshot call --step examples/delivery-note --lineup examples/lineup.yaml -i in.jsonl --store ~/answers --data invented
```

The file of an answer is `delivery-note/new/PROMPT/INPUT/careful.SETTINGS.1.json`: the step, the form, the fingerprints of the prompt and of the input, the profile with the start of a fingerprint of its model and settings, and the draw.

- **What an answer is found by:** the step, the form, the texts, the description of the answer, the input, the profile, its model, its `settings`, and the draw. To ask the same input again and keep both answers, use `--draw 2`.
- **What isn't part of it:** the way the profile is called, and what its connection says. If you change `call` or `connection`, give the profile a new name. An answer that was cut off at `max_tokens` is an exception: it is requested again once the limit is higher or gone. The earlier file stays, and the new one is stored next to it as `….above-LIMIT.json`. An answer that was stored without its limit, as those of a command always are, isn't requested again.
- **What the file contains:** the answer as the model gave it, `reported_model`, `usage`, `cost_usd`, `command_version`, `arrived_at`, `latency_ms`, the `maker` and `call` of the profile, and what the answer is found by. `fault` says that it was cut off or refused. An answer that was sent back and the one after it are two files.
- **Failures:** a call that failed leaves no answer, and the next run repeats it. If the store can't take an answer, it is written to a file in the temporary folder, which the error names, and no new call is made.
- **Later runs** never change or delete a stored answer. If two runs ask for the same answer at the same time, both are charged, and both continue with the one that was stored first.

If a command reaches its time limit, the store keeps what it had written until then, in a folder next to the place of its answer: `….1.late-1`, then `….1.late-2`. The folder contains `stdout` and `stderr`, and for `agy` also its `log` and its `conversations`, which hold the model's thinking so far. These files can contain the input. The `error` names the folder and says how long before the limit the command last wrote. `claude` writes only whole messages, so a long silence doesn't mean that the model stood still. A file that exceeds [`late_trace_mb`](providers.md#the-config-file) for the call is left out and named. Without `--store`, nothing is kept, and the `error` says so.

`--data` says what the input is: `real`, which is the default, or `invented`. On real data, a store or an output file inside a Git work tree is refused.

## Seal a version

A seal ties the text of a prompt to its version. `cheapshot seal DIR` writes a fingerprint of each form, with the `version` from `step.yaml`, to `sealed.yaml` in the same folder. Don't edit that file.

The fingerprint covers what the model is given:

- The text of the form
- The description of the answer
- The retry text and the names of the checks with `on_fail: retry`, unless `times` is 0. A check by a rule is left out, because it sends its sentences and not its name
- The [words that a rule gives the model](#the-words-a-rule-gives-the-model)

`call` and `test` then refuse the step if one of these or the version isn't the one that was sealed. A changed prompt is a *draft*, which [`rank`](projects.md#rank-the-models) still runs, so you can measure a change first. To keep the change, raise `version` and seal again. `seal` refuses a change under the same version, and the version can't go down.

A step without `sealed.yaml` runs, and its output lines say `"sealed": false`.

### The words a rule gives the model

A [rule](project-files.md#a-rule) can put sentences before the model, in the input that it prepares or in what is sent back with a faulty answer. Keep these sentences in a file that people can read, and name the file in the step:

```yaml
sealed_with: [words.md, shared/measures.md]
```

The fingerprint of every form covers these files whole, so a changed word needs a new version. cheapshot can't see what a rule opens. Words in a file that isn't named here, or in the rule itself, are under no seal.

Words can also reach the model through a record: a layout prints a sheet with words of its own, and a later prompt is given the sheet. Name such a file under `sealed_with` in every prompt that is given those words, not under `cases_rest_on`.

### What the test cases rest on

A test case holds an input as other files of the project make it, such as the rules that prepare it. Name the files that contain no words for the model:

```yaml
cases_rest_on: [rules/first.py]
```

`seal` records the fingerprint of each file. If one has changed since, `test` prints a line `NOTICE` with the file and the prompt, and nothing fails: the prompt is the same, but its cases might be out of date. Look at the cases, and then seal again under the same version.
