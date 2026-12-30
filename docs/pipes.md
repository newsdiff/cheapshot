# Send prompts over pipes

Three commands take a prompt to its answer. `prepare` writes the requests, `run` sends them, and `extract` reads the answers. This page describes each command, the commands that manage batches, and three worked examples.

`prepare` decides everything in the body of a request: the model, the messages, and the parameters. `run` decides only how the request is delivered: the address, the key, the mode, and the number of requests at a time. It never changes the body, so to use another model, you run `prepare` again.

You can pipe the commands into each other or keep the results in a file with `-o`, for example when several later commands read them:

```bash
echo "What is 2+2?" \
  | cheapshot prepare -p openai -m gpt-4.1-nano \
  | cheapshot run -p openai -i - -o answers.jsonl

cheapshot extract -i answers.jsonl
cheapshot extract -i answers.jsonl --meta
```

## Prepare requests

`prepare` reads text or JSON lines and writes one request for each line that isn't blank. `-p` names a provider from the [config file](providers.md#the-config-file) or one of the formats `openai` and `anthropic`. `-m` names the model, and you can leave it out if the provider has one. `-s` sets the system prompt.

If any line fails, `prepare` writes nothing, so `run` never receives a part of your input.

### What is sent

| Input line | Without a template, the prompt is |
|---|---|
| Text | The line |
| Path of a file, with `--file-input` | The content of the file |
| JSON object | The field `Content`, otherwise `text`, otherwise its only field. A line with several other fields, or with nothing but an `id`, is an error |

With a template, you decide where the input goes. A placeholder is the name of a field in the form `{{.name}}`:

```bash
echo '{"city":"Lyon","year":1900}' \
  | cheapshot prepare -p openai -m gpt-4.1-nano -t 'How many people lived in {{.city}} in {{.year}}?'
```

- The fields of a JSON line go by their names. A text line has `{{.text}}` and `{{.Content}}`, and a file has `{{.Name}}`, `{{.Path}}`, and `{{.Content}}`.
- A string is inserted exactly as it is. A list, object, number, boolean, or null is inserted as compact JSON.
- A placeholder that names no field of the line, or a `{{` that is never closed, is an error.
- In `-t`, a `\n` becomes a line break. In a file given with `--template-file`, it stays as it is.

### Identifiers

Every request has an `id`, which comes back with its answer as `custom_id`. A JSON line keeps its own `id`, which can't be null or empty. For other input, line N gets `line-N`, and blank lines aren't counted. For a file, the `id` is its path. In a path or an `id`, each `/`, `\`, space, and `.` becomes `-`, and only the last 64 bytes are kept. Identifiers have to be unique, which `run` checks.

### JSON answers

`--json-schema FILE` asks the model for an answer that follows a JSON Schema. `--json` asks for JSON of any shape. For extra parameters of a request, see [Extra fields in a request](providers.md#extra-fields-in-a-request).

### Answer length

cheapshot never assumes a limit on the length of an answer. You can set one with `--max-tokens`, which goes before the provider's `max_tokens`. The `openai` format works without a limit. The `anthropic` format requires one, and `prepare` fails if neither the flag, the provider, the extra fields, nor the line sets it. The value must be a whole number above zero: `"100"` in quotes, `0`, and `0.5` are errors. In the `openai` format, `"max_tokens": null` in a line removes the limit for that line.

## Run requests

`run` sends requests in one of two modes:

| Mode | Flag | How it works |
|---|---|---|
| Batch, the default | `--mode batch` | Uploads the requests to the provider's batch API, asks for the state every 15 seconds, and downloads the results. Only the providers named `openai` and `anthropic` have it |
| Direct | `--mode direct` | Sends the requests to the chat API, 10 at a time unless you set another number. Works with every provider |

The provider sets the price of batch requests and the time that a batch can take: [OpenAI](https://developers.openai.com/api/docs/guides/batch), [Anthropic](https://platform.claude.com/docs/en/build-with-claude/batch-processing). Batch mode uses the `api_key_env`, `base_url`, and `timeout` of the provider. A provider of any other name needs `mode: direct` in the config file or `--mode direct`.

**Match answers by identifier, not by order.** Direct mode writes each answer when it arrives, and batch results come back in any order. Both modes refuse input in which a request has no `custom_id` or no body, or in which an identifier is repeated.

**Time limit.** Each HTTP request has 5 minutes, unless you set `--timeout` or the provider's `timeout`. In batch mode, the limit applies to each upload, check, and download, not to the whole batch. A request that reaches the limit isn't sent again, because the first one might still be answered and charged. After a refusal for load (status 429 or 5xx) or a broken connection, cheapshot tries up to three times in total. Large models that think before they answer can need a longer limit, such as `--timeout 30m`. The progress display shows how long ago the last answer arrived.

### The output file

With `-o out.jsonl`, `run` and `results` write to `out.jsonl.partial` and rename it to `out.jsonl` at the end, also when some requests failed. `run` then prints a summary as JSON to standard output.

The file keeps the name `out.jsonl.partial` in these cases:

- A direct run stopped before every request had its line.
- A download broke off.
- No request succeeded and `out.jsonl` already exists. In this way, error lines never replace earlier answers.

`extract` reads a `.partial` file like any other. A command that finds one when it starts refuses to run, so move or delete the file first. An empty `.partial` file is removed.

### Failures and interruptions

- `run` and `results` exit with a non-zero code if any request didn't succeed or has no result line. They write the output first. A second answer to the same request counts as a failure.
- If standard output can't be written, for example because the disk is full or the pipe is closed, `run` names a temporary file with the answers that weren't written. In direct mode, a write error also stops new requests, and the answers to those already sent go to that file.
- If you press Ctrl+C during a batch run, the batch continues at the provider. `run` prints the `cheapshot results` command that downloads it later.

## Extract answers

`extract` reads results in either provider's format and prints one line for each answer:

| Flags | Output |
|---|---|
| none | `Paris` |
| `--with-id` | `{"id":"line-1","text":"Paris"}` |
| `--meta` | `{"finish_reason":"stop","input_tokens":15,"model":"gpt-4.1-nano","output_tokens":3,"text":"Paris"}`, and `latency_ms` for direct mode |
| `--tag NAME` | `{"tag":"NAME","text":"Paris"}`, to tell providers apart |
| `--json` | Reads the answer as JSON and writes its fields next to `id` and `text`: `{"fen":"...","id":"line-1","text":"{...}","theme":"..."}` |
| `--field NAME` | The value of one field of an answer in JSON |
| `--strip-thinking` | The answer without `<think>...</think>` blocks |

You can combine the flags. To always get the output of `--meta`, set `extract_meta: true` in the [config file](providers.md#the-config-file).

An empty or null answer counts as no answer. So does one that isn't JSON with `--json`, or that lacks the field with `--field`. `extract` writes the answers it finds, names each line without one on standard error, and then exits with a non-zero code. Input without a single line is an error.

## Manage batches

`run` submits a batch, waits, and downloads the results. You can also take these steps one at a time:

| Command | What it does |
|---|---|
| `submit` | Uploads a file of requests as a batch and returns its identifier |
| `status` | Shows the state of a batch. `--watch` repeats the check until the batch ends |
| `results` | Downloads the results of a batch that has ended |
| `list` | Shows the batches that were submitted from this machine |
| `cancel` | Cancels a batch |
| `recover` | Checks every batch that wasn't downloaded or canceled |

cheapshot records each batch in a local database, `~/.cheapshot/cheapshot.db`. A batch continues at the provider when your process ends, so after a crash, run `cheapshot recover`.

If the provider accepted a batch but the database couldn't record it, `submit` and `run` exit with a non-zero code and print the identifier and the `results` command for it. `results` writes the lines of such a batch but also exits with a non-zero code, because it can't tell whether every request has its answer.

## Examples

The examples need the providers that they name.

### Chain prompts by JSON fields

The first command asks for chess puzzles as JSON. In the second, `extract --json` writes each field of an answer as a field of its line, and the template of the next `prepare` uses those names:

```bash
seq 10 | cheapshot prepare -p openai -m gpt-4.1-nano \
    -s "Create a chess puzzle. Respond in JSON." \
    -t "Create chess puzzle #{{.text}}" \
    --json-schema examples/schemas/chess-puzzle.json \
  | cheapshot run -p openai -i - -o puzzles.jsonl

cheapshot extract -i puzzles.jsonl --json \
  | cheapshot prepare -p openai -m gpt-4.1-nano \
    -s "Rate this chess puzzle 1-10 for creativity. Respond in JSON." \
    -t 'FEN: {{.fen}}\nTheme: {{.theme}}\nSolution: {{.solution}}' \
    --json-schema examples/schemas/chess-rating.json \
  | cheapshot run -p openai -i - -o ratings.jsonl
```

### Translate, then review

One model translates and another reviews. `jq` puts each original next to its translation by the identifier:

```bash
cat articles.txt \
  | cheapshot prepare -p openai -m gpt-4.1-nano \
    -s "Translate this German text to English." \
  | cheapshot run -p openai -i - -o draft.jsonl

cheapshot extract --with-id -i draft.jsonl \
  | jq -c --rawfile src articles.txt '($src | split("\n") | map(select(test("\\S")))) as $lines
      | {id, original: $lines[(.id | ltrimstr("line-") | tonumber) - 1], draft: .text}' \
  | cheapshot prepare -p openai -m gpt-4.1 \
    -s "Review this translation. Fix errors." \
    -t 'Original: {{.original}}\nDraft: {{.draft}}' \
  | cheapshot run -p openai -i - -o final.jsonl

cheapshot extract -i final.jsonl
```

### Compare providers

The same prompts go to three providers from the config file. `--tag` marks which provider an answer is from, and a further model compares the answers to each prompt:

```bash
for PROV in openai deepseek my-server; do
  cheapshot prepare -p "$PROV" -s "Translate to English" < prompts.txt \
    | cheapshot run -p "$PROV" -i - -o "results-${PROV}.jsonl"
done

for PROV in openai deepseek my-server; do
  cheapshot extract --with-id --meta --tag "$PROV" -i "results-${PROV}.jsonl"
done > all-results.jsonl

jq -cs 'group_by(.id)[] | {id: .[0].id, answers: map({tag, text})}' all-results.jsonl \
  | cheapshot prepare -p openai -m gpt-4.1 \
    -s "Compare translations by quality. Rank by accuracy and fluency." \
    -t '{{.answers}}' \
  | cheapshot run -p openai -i - \
  | cheapshot extract
```
