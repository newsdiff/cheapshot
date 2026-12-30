# Test and run a project

A *project* is a folder with a file `pipeline.yaml`. It contains prompts and the steps around them. This page describes how to test a project without a model, how to run its workflows, and how to run its test cases on models. For the format of its files, see [The files of a project](project-files.md). The [newsdiff.io prompts](https://github.com/newsdiff/prompts) are a complete example.

A *workflow* is a folder with several steps, listed in `workflow.yaml`. A step is a prompt, a fixed rule written in Python, or a layout that prints lists as text. The steps hand named records on to each other. A *chain* joins several workflows.

You can run the commands from any folder inside the project. In the examples, `group/1-first` is a workflow and `whole` is a chain:

```bash
cheapshot test
cheapshot test group/1-first
cheapshot call --workflow group/1-first --store ~/answers -i in.json -o out.json
cheapshot call --chain whole --use second --store ~/answers -i in.json -o out.json
```

## Test a project

`cheapshot test` calls no model. With the folder of a workflow, it tests that workflow alone and leaves out `lineup.yaml`. It does the following:

- Checks `pipeline.yaml` and every workflow that it names against the [format of the files](project-files.md).
- Runs every [whole run](project-files.md#a-whole-run) on the answers stored in it.
- Loads every [test case](#test-cases).
- Checks the answers that a person wrote beside a test case. `right-answer.json` must pass every check of the step, also those marked `record`, and the key of the case. `wrong-answer.json` must fail the key.
- Loads `lineup.yaml`.
- Checks the [table of faults](scoring.md#the-table-of-faults), if there is one. The `kind` of each test case must be in the table as one that a key can find and that is charged to the prompt of the case.
- Checks the prompt of the [referees](scoring.md#referees), if there is one, with its test cases. It must be [sealed](steps.md#seal-a-version).
- Compares the [pages that cheapshot writes](project-files.md#the-pages-the-runner-writes) with what it would write now. To write them, use `cheapshot test --write`.

The command names each failure, ends with a line `N of N` for each kind of check, and exits with a non-zero code if anything failed.

A line that begins with `NOTICE` is not a failure. It appears if a file has changed that [test cases rest on](steps.md#what-the-test-cases-rest-on), or if a ranking page is out of date: it has no figures for the present version of its prompt, its figures are for other test cases than those in the folder, or the page of the project and the page of the prompt show different figures. A page can be out of date while you measure, so this isn't a failure.

For how the tests of a project are laid out, and for tests of a rule by itself, see [The tests](project-files.md#the-tests).

## Run a workflow

`call --workflow` runs one workflow, and `call --chain` runs a chain. In a project, `--workflow` takes a folder that `pipeline.yaml` names.

- `-i` is one JSON object with the records that the workflow takes. `-o` names the file for the records that it gives.
- Both `-o` and `--store` are required. `--profile`, `--form`, and `--draw` are refused.
- Each prompt is asked as with [`call --step`](steps.md#run-a-step), on the profile that the default line-up or `--use` gives it.
- The calls of one step are sent at the same time, up to the limit in `--concurrency`.

Whatever can be refused is refused before the first call: a file with a wrong format, a record that nobody gives or that doesn't fit its description, a profile, or a store or an output file that can't be used.

If a prompt gets no accepted answer, the run stops, and `out.json` isn't written. The answers so far are in the store, and the next run asks only for what is missing. A call whose stored answers were all refused counts as missing, and is asked again as its next draw.

A run writes two more files next to `out.json`:

- `out.calls.jsonl` gets [a line for each call](#the-line-of-each-call) as soon as the call ends, so it is there also after a run that stopped.
- `out.run.json` describes the run, as follows.

### The record of a run

`out.run.json` contains the version of cheapshot, the line-up, the fingerprints of the workflow's files, and what each step did: `ran`, `made no call`, or `skipped`. A step with a prompt also has the following:

- The name and the version of the prompt, whether the version is [sealed](steps.md#seal-a-version), and the fingerprint of each form, also if the prompt wasn't asked.
- The profile, with its model, maker, call, and settings. If the forms were asked on different profiles, these stand on each call.
- For each call, its form, the draw whose answer was accepted, the number of tries in that draw, the faults recorded, and in `answers` what every answer used.

The following step was accepted at the second answer:

```json
{"title": "Read each note", "did": "ran",
 "prompt": {"name": "read-note", "version": 2, "sealed": true, "fingerprints": {"new": "5c1f...", "update": "a07e..."}}, "profile": "small", "model": "model-asked-for", "maker": "acme", "call": "claude-command", "settings": {"effort": "low"}, "calls": [
  {"form": "new", "draw": 1, "tries": 2, "recorded_faults": [], "answers": [
    {"draw": 1, "reported_model": "...", "usage": {"input_tokens": 30, "output_tokens": 7}, "cost_usd": 0.01, "command_version": "...", "latency_ms": 5210, "from_store": true},
    {"draw": 1, "reported_model": "...", "usage": {"input_tokens": 40, "output_tokens": 7}, "cost_usd": 0.02, "command_version": "...", "latency_ms": 6034, "from_store": false}]}]}
```

The last answer is the accepted one. The ones before it were sent back, or belong to an earlier draw whose answers were all refused. `from_store: true` marks an answer that this run didn't ask for, with the cost and the time of the original call. A reported model, a usage, a cost, or a version that wasn't reported is left out and never 0. The texts of the answers are in the store.

## Test cases

A test case holds an input for a prompt and says what a right answer contains. It is a folder with the input and `case.yaml`. In a project, the cases of a prompt are in `tests/prompts/PROMPT/FORM/CASE/`. Without a project, the same folders are in the folder of the workflow, or of a step that belongs to no workflow.

```yaml
case: line-not-named
step: delivery-note
form: new
data: invented
language: en
input: input.json
fault: The note does not name the table at all.
kind: thing-not-named
expect:
  - name: the chairs are damaged
    count: lines[order_line=o1, state=damaged]
    is: 1
```

| Key | Meaning |
|---|---|
| `case`, `form`, `step` | The names of the case's folders and of the step |
| `data` | `invented` or `real` |
| `language` | The language of the input |
| `input` | The file with the input |
| `fault` | What the case tests, for a reader |
| `kind` | The fault that a wrong answer shows, by its name in the [table of faults](scoring.md#the-table-of-faults). Without such a table, you can leave it out |
| `expect` | The *key*: [checks](steps.md#checks) as in `step.yaml`, without `on_fail` and `form` |

A case passes if every row of its key holds for the answer that the step kept. A draw without a kept answer fails the case. A recorded fault fails nothing.

A real case can lack `fault` and `expect`. Only the checks of the step then judge it. Its output lines contain `"no_key":true` instead of `passed` and `failed_rows`, and `--write` and `--ranking` are refused, because a ranking page counts the cases that passed.

## Rank the models

`rank` runs test cases on models and scores each answer by the key of its case. Without `--use` or `--profile`, it runs every profile that the line-ups give to the prompts:

```bash
cheapshot rank --store ~/answers --draws 3 --write                      # every prompt of the project
cheapshot rank group --store ~/answers --draws 3 --write                # the prompts in one folder
cheapshot rank --use second --store ~/answers                           # one line-up
cheapshot rank --profile new-model --store ~/answers --draws 3 --write  # one profile, in a line-up or not
```

With the folder of one prompt, you can run a part of its cases, for example while you try a wording:

```bash
cheapshot rank group/workflow/prompt --form new --case CASE --use NAME --store ~/answers
```

You can also rank a step that is in no project. `--ranking` names the file for its page:

```bash
cheapshot rank examples/delivery-note --lineup examples/lineup.yaml --store ~/answers --draws 3 --ranking ranking.md
```

`rank` prints a line for each case, profile, and draw. The line of a draw that failed also has the text of its answers:

```json
{"step":"delivery-note","case":"line-not-named","form":"new","profile":"careful","model":"...","draw":1,"sealed":true,"passed":false,
 "failed_rows":["the chairs are damaged"],"recorded_faults":[],"answers":[{"text":"{\"lines\":[...]}","reported_model":"...","usage":{...},"cost_usd":0.008,"latency_ms":11331}]}
```

- **Draws:** `--draws` says how often each case is asked. Each draw runs the step with its checks, its retry, and the store. A second run, or a run after a change to a key, makes no call.
- **Order:** the profiles are asked at the same time, each with its own `concurrency`. A profile that two line-ups share is asked once. The output lines come at the end, in a fixed order.
- **Other cases:** `--pack DIR` reads the cases from `DIR/FORM/CASE/`. Use it for `tests/open-points/PROMPT`, the cases that wait for a decision, which no other command runs.
- **Record of the calls:** `--calls FILE` writes [a line for each draw](#the-line-of-each-call), with the input, the answer, and why an answer was sent back. The folder of the file must exist.
- **Drafts:** a prompt that isn't as it was [sealed](steps.md#seal-a-version) is run and scored like any other. Its lines contain `"sealed":false`, and `--write` and `--ranking` are refused until you seal it under a new version. The stored answers stay valid after that, because they are found by the text.
- **Failures:** if a call or a rule fails, the exit code isn't zero and no page is written. The next run asks only for the missing answers.

### Ranking pages

`--write` writes a page `ranking.md` into the folder of each prompt that was run, with a table for each form, and one into the folder of the project, with a row for each prompt and form and a column for each profile. The page of the project, or the single page of `--ranking`, explains how to read it. For an example, see [`examples/delivery-note/ranking.md`](../examples/delivery-note/ranking.md).

A page has a row for each profile whose answers are all in the store, with the line-ups that give it to the form. A profile of a line-up without all its answers is shown as `not yet run`. The page lists each case that a profile failed in any draw, with the draws that passed: `0 of 3` always fails, and `2 of 3` varies. No page shows a cost.

What a command doesn't run is read from the store, without a call. Once all answers of a line-up are stored, `rank --use NAME --write` writes the pages again.

### Real test cases

If one of the cases is real, the rules for real data apply:

- A profile that can't get [restricted input](line-ups.md#restricted-input) is left out. If you name it with `--use` or `--profile`, the command is refused.
- The output lines contain no word of an input or an answer. They name the checks that found a fault and count what they found, and for a failed call or rule, they say only what kind of failure it was. `test` quotes nothing either. To see the words, run the case with `call --step`.
- `--write` and `--ranking` refuse a page inside a Git work tree, also one that a link leads to, and so does `--store`.

## The line of each call

`rank --calls FILE` and every run of a workflow or a chain write a line for each draw of a step, including its retries, as soon as it ends. The line contains everything that a later reader needs, such as [`score`](scoring.md). The following example is invented and formatted for reading:

```json
{"step": "delivery-note", "form": "new", "case": "line-not-named", "kind": "thing-not-named",
 "profile": "careful", "model": "model-asked-for", "maker": "acme", "call": "claude-command", "settings": {"effort": "low"}, "lineup": ["claude"],
 "draw": 1, "version": 1, "prompt": "5c1f...", "data": "invented", "cheapshot_version": "0.4.0", "command_version": "...", "from_store": false,
 "input": {"order": [{"id": "o1", "goods": "6 chairs"}], "note": "One of the chairs has a cracked leg."},
 "answer": {"lines": [{"order_line": "o1", "state": "damaged", "remark": "", "first_words": "One of", "last_words": "cracked leg"}]},
 "sent_back": [["every line of the order is answered"]], "recorded_faults": [], "failed_rows": ["the remark names the leg"]}
```

| Key | Contents |
|---|---|
| `case`, `failed_rows` | Only for `rank`: the test case, and the rows of its key that don't hold, `[]` if all do. A case without a key and a call that failed have no `failed_rows` |
| `kind` | The fault that a failed row stands for, as the case names it |
| `lineup` | The line-up of the run. For `rank` without `--use`, every line-up that gives the prompt this profile. It is left out if none does |
| `version`, `prompt` | The version of the step and the fingerprint of the form, as in `sealed.yaml` |
| `data` | `real` or `invented` |
| `cheapshot_version` | The version of cheapshot that wrote the line, which also words some of `sent_back`. Older lines have none, and no command compares it |
| `input`, `answer` | What the step was given, and the answer that was kept, with the passages that [a check writes into it](steps.md#keep-the-passage-a-check-found). There is no `answer` if none was kept |
| `sent_back` | For each answer that was sent back, in order, what the model was told |
| `recorded_faults` | As in the [output line](steps.md#when-an-answer-is-sent-back), for an answer that was kept |
| `error` | Why no answer was kept: a call failed or ran out of time, a rule failed, or the last answer was refused, with its faults |
| `missing` | Next to `error`, why the answer is missing. `refused`: the last answer was refused too, also if one was cut off. `late`: the call was started and had no answer in time. `unserved`: [no call is served](line-ups.md#when-no-call-is-served), which is not the model's fault. Without `missing`, the error says nothing about the model: a command or service failed, a rule, the store, or a stop |
| `trace` | Next to `missing: late` for a command, the folder in the store with [what it had written](steps.md#keep-every-answer) |
| `from_store` | `true` if every answer of the line came from the store |
| `usage`, `cost_usd` | The sum over every try of the line, as far as it was reported: `input_tokens` (all input, including cached), `output_tokens` (all output, including thinking), and if they aren't zero, `cache_read_tokens`, `cache_write_tokens`, and `thinking_tokens` |
| `maker`, `call`, `command_version` | For an answer from the store, the values stored with it, if there are any |

- An answer from the store has a line like any other, so a second run writes the whole file again without a call. The answer is judged again, so `sent_back`, `recorded_faults`, and `failed_rows` show what the checks and the key say now.
- Each run writes the file anew. A run that stops leaves the lines of the calls that ended.
- On real data, the lines contain every word of it. A file inside a Git work tree is then refused, also one that a link leads to. For `rank`, one real case among those that are run is enough.
