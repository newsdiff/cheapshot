# Line-ups

A *line-up* specifies which model serves which prompt. This page describes the line-up file, the command `call`, which sends a request to the model that a line-up names, and the ways to reach a model, including the `claude` and `agy` commands with your own sign-in.

A prompt or a script never names a model. It names a *tier*, which is the kind of work: `extraction` or `judgement`. The line-up gives each tier a *profile*, which is one way to reach one model. To use other models, you change the line-up file or choose another line-up with `--use`.

## Send a request

`call` reads JSON lines and writes one line for each, in the same form for every model. Every input line has an `id`, a `prompt`, which becomes the system prompt, and an `input`. Any other field is an error.

```bash
echo '{"id":"a","prompt":"Translate to French.","input":"Good morning"}' \
  | cheapshot call --lineup lineup.yaml --tier judgement
```

```json
{"id":"a","model":"claude-haiku-4-5-20251001","text":"Bonjour","reported_model":"...","usage":{"input_tokens":9,"output_tokens":2},"cost_usd":0.002,"command_version":"..."}
```

| Field of the output | Meaning |
|---|---|
| `model` | The model that was asked for |
| `text` | The answer |
| `reported_model`, `usage` | What the service or the command reports, if it does. `input_tokens` includes cached input |
| `cost_usd` | The cost as the `claude` command estimates it, which isn't a bill. No other way to reach a model reports it |
| `command_version` | The version of the command. It is read once in a run |
| `error` | Why a request failed |

Use `--profile` instead of `--tier` to name a profile directly. In a [project](projects.md), you can leave out `--lineup`: `call` uses `lineup.yaml` in the project's folder. `call` can also run [a step](steps.md) and [a workflow](projects.md#run-a-workflow).

## The line-up file

```yaml
default: claude
lineups:
  claude: {extraction: careful, judgement: careful}
  hosted: {extraction: hosted, judgement: hosted}
  local:  {extraction: local, judgement: local}
  mixed:  {extraction: local, judgement: careful, delivery-note: hosted}
profiles:
  careful: {maker: anthropic, model: claude-haiku-4-5-20251001, call: claude-command}
  hosted:  {maker: openai, model: gpt-4.1-nano, call: openai-service, connection: openai}
  local:   {maker: meta, model: "llama3:8b-instruct", call: openai-compatible, connection: my-server, settings: {temperature: 0}}
```

| Key | Meaning |
|---|---|
| `default` | The line-up that is used without `--use` |
| `lineups` | The line-ups by name. Each one gives both tiers a profile, and can give one to a single prompt or form, [described below](#a-model-for-one-prompt) |
| `profiles` | The profiles by name |
| `makers` | The country of each maker, for the rule on [restricted input](#restricted-input): `acme: {country: xx}` |
| `raw_articles` | Which profiles may not get [restricted input](#restricted-input) |
| `referees` | The two profiles that [read the answers of the others](scoring.md#referees). They aren't a line-up, and must be two different models |
| `from` | [Another line-up file](#a-line-up-file-that-builds-on-another) that this one builds on |

| Key of a profile | Meaning |
|---|---|
| `model` | The name of the model |
| `maker` | Who made the model. A [ranking page](projects.md#rank-the-models) needs it |
| `call` | [How the model is reached](#ways-to-reach-a-model) |
| `connection` | The provider in the [config file](providers.md#the-config-file) with the address, the key, `concurrency`, `timeout`, and `max_tokens`. Its `model`, `mode`, and `format` aren't used |
| `settings` | [What changes the answers of the model](#settings) |
| `runs` | Where the model runs: `maker`, `hosted`, or `own`, see [Restricted input](#restricted-input) |
| `rates` | Prices in USD for one million tokens, for the [cost comparison](scoring.md#costs-and-tokens): `input` and `output`, and optionally `cache_read`, `cache_write`, and `thinking`. A cached rate that isn't set takes the value of `input`, and `thinking` that of `output` |

The line-up file holds no address and no key, so you can publish it. Before cheapshot sends anything, it refuses an unknown key, tier, profile, way to call, or connection, a line-up without one of the two tiers, a `default` that names no line-up, and a missing API key.

### Ways to reach a model

| `call` | Reaches the model through | `connection` |
|---|---|---|
| `openai-service` | `/v1/chat/completions` | Required, with a key |
| `openai-compatible` | `/v1/chat/completions` | Required |
| `anthropic-service` | `/v1/messages` | Required, with a key and `max_tokens` |
| `claude-command` | The `claude` command on your machine | None |
| `agy-command` | The `agy` command on your machine, on macOS or on Linux 6.2 or later | None |

For the two commands, see [Commands with your own sign-in](#commands-with-your-own-sign-in).

`max_tokens` of a connection only ends an answer that doesn't stop by itself. `--concurrency` and `--timeout` go before the values in the config file. Without either, the defaults of [`run` in direct mode](pipes.md#run-requests) apply.

### Settings

`settings` change what a model answers. For a service, they are fields of every request, such as a temperature or whether the model thinks. For a command, they are its flags without the dashes: `effort: high` becomes `--effort high`, and `true` stands for a flag without a value.

The settings are part of what a [stored answer](steps.md#keep-every-answer) is found by, and a [ranking page](projects.md#rank-the-models) shows them.

cheapshot refuses settings that it controls itself. For a service, these are `model`, `messages`, `system`, `response_format`, `max_tokens`, and `format` inside `output_config`. For a command, they are the flags for the model, the prompt, the form of the answer, the output format, the time limit, and those that keep out tools, settings, and sessions, together with any flag that would undo one of them. It also refuses a connection with `extra_body`, which only `prepare` reads. Write those fields as `settings`.

### A model for one prompt

A line-up can give a profile to one prompt by its name, which is the name of its [folder](steps.md). It can also give one to a single form of a prompt, as `PROMPT.FORM`. The more specific entry goes first: the form, then the prompt, then the tier of the prompt.

```yaml
lineups:
  main: {extraction: small, judgement: small, delivery-note.new: careful}
```

In a project, a name that isn't a prompt of the project or one of its forms is refused, and so is a name that is both.

### A line-up file that builds on another

`from` names another line-up file, [as any project file is named](project-files.md#a-path-in-a-project-file). Everything in that file applies as if it stood here, and this file adds to it:

```yaml
from: public/lineup.yaml
lineups:
  claude: {private-review: careful-long}                         # adds a prompt to a line-up of the other file
  trial:  {extraction: careful-long, judgement: careful-long}    # adds a line-up
profiles:
  careful-long: {maker: anthropic, model: claude-haiku-4-5-20251001, call: claude-command, settings: {effort: high}}
```

- You can't repeat what the other file says, even in the same words. A profile, a maker, a tier, a prompt, or a form of a line-up, `default`, `referees`, or `raw_articles` that stands in both files is refused. You can add a form of a prompt that the other file names as a whole, and `raw_articles` or `referees` if the other file has none.
- The other file must be complete by itself, and can't have a `from`.
- If the other file belongs to another project, the prompts that it names are the prompts of that project. A prompt of the same name in this project is refused.

## Commands with your own sign-in

`claude-command` and `agy-command` start a program on your machine that is signed in to your account. Each request counts against the usage limits of that account, as it does when you use the program by hand. Each request is a process of its own, and is never repeated after a failure.

- The command gets only `HOME`, `USER`, and `PATH` from your environment, never an API key. It starts in an empty folder of its own.
- `concurrency` and `timeout` come from the [config file](providers.md#the-config-file), under the names `claude-command` and `agy-command`. A line-up also works on a machine without a config file.
- `claude` runs without tools, settings files, and sessions.
- `agy` runs without its own prompt, skills, and tools. It has no flag for a system prompt, so it gets the prompt as an agent of its own, in which each top-level heading becomes a pair of tags with its name. It adds the local time and the name of the model to the input. The input travels as an argument, so the system's limit on the length of an argument applies.

### How `agy` is isolated

`agy` keeps every conversation and has file tools. Each call therefore gets a home folder of its own, which is deleted when the call ends, and runs in a sandbox. In your home and temporary folders, it can read and write only the folder of the call and the file with its sign-in. It can't reach your settings, plugins, and earlier conversations. If a call runs out of time, [some of its folder is kept in the store](steps.md#keep-every-answer).

`agy login` creates the file with the sign-in, under one of two names. Without the file, a call is refused.

| System | Sandbox |
|---|---|
| macOS | `sandbox-exec` |
| Linux | Landlock, which is part of the kernel and needs no installation or privilege. It requires Linux 6.2 or later (`uname -r`) with Landlock turned on, as in Ubuntu 24.04. Landlock can't prevent changes to the mode, times, or extended attributes of a file, so `agy` could change those in your home folder, but it can't read or write a file there |

Where the sandbox isn't available, `agy-command` is refused with a message that says what is missing.

### When no call is served

If the sign-in is missing or not accepted, or if the allowance is used up, the error contains "no call is served now" and the reason. cheapshot makes no further call to that profile, and `call` exits with [code 69](commands.md#exit-codes) instead of 1, so a script can stop there. A temporary limit on the rate, or any other failure, affects only the request it occurs in.

## Restricted input

Some input can't be given to every model, such as the full text of articles. A step says that it has such input with `reads_raw_articles: true`, and the line-up says which profiles can't get it:

```yaml
profiles:
  hosted: {maker: acme, runs: hosted, model: some-model, call: openai-compatible, connection: my-server}
makers:
  acme: {country: xx}
raw_articles:
  refuse:
    - {maker_country: xx, runs: [maker, hosted]}
```

`runs` is where the model runs: `maker` is the service of its maker, `hosted` is a server of a third party, and `own` is a server of yours.

On real data, a profile that a rule matches is refused before any request. If the line-up has no rule, every profile is refused, and so is a profile without a maker, a country, or `runs`. The restriction applies to the profile that the form of the prompt gets. With `--data invented`, nothing is restricted.

## Output and interruptions

`-o`, the `.partial` file, and the exit code work as in the [direct mode of `run`](pipes.md#the-output-file).

After Ctrl+C or a SIGTERM, cheapshot makes no new call and waits for those already sent, because they are charged. A second signal ends them too. The same applies to `rank`.
