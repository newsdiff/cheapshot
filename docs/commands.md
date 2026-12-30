# Commands and flags

This page lists the flags and the exit codes of every command. For what a command does, follow its link. Every command also has `--help`, and `cheapshot --version` prints the version, which is `dev` for a program that isn't a release.

| Command | Flags |
|---|---|
| [`prepare`](pipes.md#prepare-requests) | `-p`, `-m`, `-i FILE`; `-s TEXT` or `--system-file FILE`; `-t TEXT` or `--template-file FILE`; `--file-input`; `--json` or `--json-schema FILE`; `--max-tokens`, `--temperature`, `--extra-body KEY=JSON` |
| [`run`](pipes.md#run-requests) | `-p`, `-i`, `-o`, `--mode`, `--timeout`; in direct mode `-c`; in batch mode `--poll-interval`, and for the `openai` format `--endpoint` and `--completion-window` |
| [`extract`](pipes.md#extract-answers) | `-i`, `--with-id`, `--json`, `--field NAME`, `--meta`, `--tag NAME`, `--strip-thinking` |
| [`submit`](pipes.md#manage-batches) | `-p`, `-i`, `--endpoint`, `--completion-window` |
| [`status`](pipes.md#manage-batches) | `-p`, `-b BATCH_ID`, `-w` |
| [`results`](pipes.md#manage-batches) | `-p`, `-b BATCH_ID`, `-o` |
| [`list`](pipes.md#manage-batches) | `-p`, `--json` |
| [`cancel`](pipes.md#manage-batches) | `-p`, `-b BATCH_ID` |
| [`recover`](pipes.md#manage-batches) | `-p` |
| [`call`](line-ups.md) | `--lineup`, `--use`, `-i`, `-o`, `-c`, `--timeout`; one of `--tier`, `--profile`, `--step`, `--workflow`, and `--chain`, or `--step` together with `--profile`; `--store`, `--data`; with `--step`, `--form` and `--draw` |
| [`test`](projects.md#test-a-project) | `--write` |
| [`rank`](projects.md#rank-the-models) | `--store`, `--calls`, `--lineup`, `--use` or `--profile`, `--draws`, `--write`, `-c`, `--timeout`; with the folder of one prompt, `--pack`, `--form`, `--case`, and `--ranking` |
| [`score`](scoring.md) | `--faults`, `--write` or `--page`, `--lineup`, `--store`, `--ask`, `-c`, `--timeout`, `--prove` |
| [`seal`](steps.md#seal-a-version) | none |

The short flags stand for the following: `-p` is `--provider`, `-m` is `--model`, `-i` is `--input`, `-o` is `--output`, `-s` is `--system`, `-t` is `--template`, `-c` is `--concurrency`, `-b` is `--batch`, and `-w` is `--watch`. The values of `--max-tokens`, `--concurrency`, `--timeout`, and `--poll-interval` must be above zero.

## Output

Results go to standard output, and progress and errors go to standard error.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The command did what you asked. A test case that a model fails under `rank` is a result, and the code is still 0 |
| 1 | Something was refused or failed. If only some of the requests failed, the answers to the others are still written |
| 69 | Only for `call`: [no call is served](line-ups.md#when-no-call-is-served) |

`status` exits with a non-zero code when the batch has ended and any of its requests didn't succeed, or when you interrupt `--watch`. `recover` does so when it couldn't check one of the batches.

In a script, use `set -o pipefail`, so that a failure inside a pipe stops the script.
