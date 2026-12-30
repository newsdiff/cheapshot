# cheapshot

[![CI](https://github.com/newsdiff/cheapshot/actions/workflows/ci.yml/badge.svg)](https://github.com/newsdiff/cheapshot/actions/workflows/ci.yml)

cheapshot is a command-line program that sends prompts to language models and tests how well they answer. It reaches OpenAI, Anthropic, any server that speaks the OpenAI format, and the `claude` and `agy` commands on your machine.

You can use it in two ways:

- **Send prompts over pipes.** Three commands prepare requests, send them, and extract the answers. They read standard input and write standard output, so you can combine them with other programs and pass the answers of one model to the next.
- **Test a project of prompts.** A project is a folder that holds prompts, the steps around them, and test cases. You choose which model serves each prompt in a file called a *line-up*, run the same test cases on several line-ups, and compare the results.

cheapshot has no built-in prompts or prices, and it doesn't choose a model for you.

## Install

cheapshot runs on macOS and Linux, on amd64 and arm64. Choose one of the following ways:

- **Install script.** The script downloads the latest release for your system, checks it against the checksums of that release, and installs it to `/usr/local/bin`:

  ```bash
  curl -fsSL https://raw.githubusercontent.com/newsdiff/cheapshot/main/install.sh | sh
  ```

  To install to another folder, set `CHEAPSHOT_INSTALL_DIR` for `sh`. The script uses `sudo` only if you can't write to the folder, and says so first.

- **Manual download.** To install without the script, download the archive for your system from the [releases page](https://github.com/newsdiff/cheapshot/releases), unpack it, and move `cheapshot` to a folder on your path.

- **Go.** Build the program from its source:

  ```bash
  go install github.com/newsdiff/cheapshot/cmd/cheapshot@latest
  ```

To test a project that has [rules](docs/project-files.md#a-rule), you also need Python 3.11 or later as `python3`.

## Send a first prompt

This example needs an OpenAI API key:

```bash
export OPENAI_API_KEY=...

echo "What is the capital of France?" \
  | cheapshot prepare -p openai -m gpt-4.1-nano \
  | cheapshot run -p openai --mode direct -i - \
  | cheapshot extract
```

`prepare` turns each line of input into a request, `run` sends the requests, and `extract` prints the text of each answer. To see a request before you send it, run `prepare` alone:

```bash
echo "What is the capital of France?" | cheapshot prepare -p openai -m gpt-4.1-nano
```

```json
{"body":{"messages":[{"content":"What is the capital of France?","role":"user"}],"model":"gpt-4.1-nano"},"custom_id":"line-1","method":"POST","url":"/v1/chat/completions"}
```

To send the same prompt to another model, change `-p` and `-m`. Any provider that you describe in the [config file](docs/providers.md#the-config-file), such as a model server of your own, works the same way.

Without `--mode direct`, `run` uses the provider's batch API, which can take much longer to answer. For the difference, and for examples with several models, see [Send prompts over pipes](docs/pipes.md).

## Test a first project

The [newsdiff.io prompts](https://github.com/newsdiff/prompts) are a public project that runs on cheapshot. Six prompts compare how news outlets report the same event, and each prompt has its own test cases. Clone the project and run its free test, which calls no model:

```bash
git clone --recurse-submodules https://github.com/newsdiff/prompts.git
cd prompts
cheapshot test
```

The command checks the project's files, runs its workflows on stored answers, and prints how many checks of each kind passed:

```text
workflow files: 6 of 6
whole runs: 15 of 15
second runs: 9 of 9
written pages: 6 of 6
test cases: 102 of 102
line-up file: 1 of 1
table of faults: 1 of 1
referee: 1 of 1
```

The next step is to test the prompts on models. The project's `lineup.yaml` defines its line-ups. The following commands run all test cases on two of them and then score the answers. They need the `claude` command, signed in, and a model server of your own, [set up for the project](https://github.com/newsdiff/prompts/blob/main/docs/running.md#prepare-a-line-up):

```bash
mkdir -p ~/calls
cheapshot rank --use claude --store ~/answers --calls ~/calls/claude.jsonl
cheapshot rank --use local --store ~/answers --calls ~/calls/local.jsonl
cheapshot score ~/calls/claude.jsonl ~/calls/local.jsonl
```

`rank` prints a line for each test case, which says whether the answer passed. `score` prints a score for each prompt and line-up. Every answer is kept in the folder that `--store` names, so the same request isn't sent twice.

## Commands

| Command | What it does | Documentation |
|---|---|---|
| `prepare` | Turns text or JSON lines into requests | [Prepare requests](docs/pipes.md#prepare-requests) |
| `run` | Sends the requests and collects the answers | [Run requests](docs/pipes.md#run-requests) |
| `extract` | Prints the text or the fields of the answers | [Extract answers](docs/pipes.md#extract-answers) |
| `submit`, `status`, `results`, `list`, `cancel`, `recover` | Manage batches one step at a time | [Manage batches](docs/pipes.md#manage-batches) |
| `call` | Sends a request, a step, or a workflow to the model that a line-up names | [Line-ups](docs/line-ups.md) |
| `test` | Tests a project without calling a model | [Test a project](docs/projects.md#test-a-project) |
| `rank` | Runs the test cases of prompts on models | [Rank the models](docs/projects.md#rank-the-models) |
| `score` | Compares line-ups by the faults in their answers | [Score the line-ups](docs/scoring.md) |
| `seal` | Ties the text of a prompt to its version | [Seal a version](docs/steps.md#seal-a-version) |

For the flags of a command, run it with `--help` or see [Commands and flags](docs/commands.md).

## Documentation

- [Send prompts over pipes](docs/pipes.md): requests, answers, batches, and worked examples
- [Providers and keys](docs/providers.md): API keys, the config file, and your own model server
- [Line-ups](docs/line-ups.md): which model serves which prompt, and the commands that use your own sign-in
- [Steps](docs/steps.md): the folder of one prompt, with its checks, stored answers, and versions
- [Test and run a project](docs/projects.md): the free test, workflows, test cases, and the record of each call
- [Score the line-ups](docs/scoring.md): faults, scores, and referees
- [The files of a project](docs/project-files.md): the format of every file
- [Commands and flags](docs/commands.md): all flags and exit codes

The folder [`examples/`](examples) contains a step with test cases, a line-up file, and shell scripts that chain prompts and compare providers.

## License

cheapshot is available under the [MIT license](LICENSE).
