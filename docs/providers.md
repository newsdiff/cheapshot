# Providers and keys

A *provider* is an address that cheapshot sends requests to, with its key and its limits. This page describes how to set up OpenAI, Anthropic, other services, and a model server of your own.

## API keys

For OpenAI and Anthropic, set the key in the environment, and use the provider names `openai` and `anthropic`. You need no config file:

```bash
export OPENAI_API_KEY=...
export ANTHROPIC_API_KEY=...
```

cheapshot reads keys only from the environment. It never writes one to a file or a log.

## The config file

To use other providers, or to set defaults, create `~/.cheapshot/config.yaml`:

```yaml
providers:
  openai:
    model: gpt-4.1-nano
    mode: batch
  anthropic:
    model: claude-haiku-4-5-20251001
    mode: batch
    max_tokens: 1024
  deepseek:
    base_url: https://api.deepseek.com
    model: deepseek-chat
    mode: direct
    concurrency: 10
    api_key_env: DEEPSEEK_API_KEY
    format: openai
  my-server:
    base_url: http://localhost:8080
    model: Qwen3-35B
    mode: direct
    concurrency: 1
    timeout: 30m
    format: openai
  agy-command:
    concurrency: 4
    timeout: 15m

default: openai
extract_meta: true
late_trace_mb: 16
```

| Key of a provider | Meaning |
|---|---|
| `base_url` | The address of the server, without `/v1`. cheapshot adds the path `/v1/chat/completions` or `/v1/messages`, and refuses an address that ends in `/v1` |
| `api_key_env` | The name of the environment variable that holds the key. If the variable is unset or empty, no request is sent |
| `format` | `openai` or `anthropic`: the format of the requests |
| `model` | The model that `prepare` uses without `-m`. Names with slashes, colons, or an ending such as `.gguf` work |
| `mode` | `batch` or `direct`, see [Run requests](pipes.md#run-requests) |
| `max_tokens` | The [limit on an answer](pipes.md#answer-length) when `--max-tokens` isn't given |
| `concurrency` | How many requests are sent at a time |
| `timeout` | The time limit of one request, such as `30m` |
| `extra_body` | [Extra fields](#extra-fields-in-a-request) of every request |

| Key of the file | Meaning |
|---|---|
| `default` | The provider that is used without `-p` |
| `extract_meta` | `true` makes `extract` always add the output of `--meta` |
| `late_trace_mb` | How many megabytes `--store` keeps of what a command had written when its [time ran out](steps.md#keep-every-answer): up to 1000, and 16 if you don't set it or set 0 |

- `claude-command` and `agy-command` aren't providers but [commands that `call` starts](line-ups.md#ways-to-reach-a-model). They take `concurrency` and `timeout` only.
- A provider with a `base_url` and no `api_key_env` gets no authorization header. The exceptions are the names `openai` and `anthropic`, which use `OPENAI_API_KEY` and `ANTHROPIC_API_KEY` and are refused without a key. Give a server of your own another name.
- An unknown key is an error that names it. So is a value that can't be used, such as an unknown `mode` or a `concurrency` that is negative or not a whole number, and a provider name that is neither in the file nor `openai` or `anthropic`.

## Environment variables

| Variable | Purpose |
|---|---|
| `OPENAI_API_KEY`, `ANTHROPIC_API_KEY` | The keys of the two providers |
| `OPENAI_BASE_URL`, `ANTHROPIC_BASE_URL` | Another address for them, when the config file sets none |
| `CHEAPSHOT_PROVIDER` | The provider that is used without `-p`. It goes before `default` in the config file |
| `CHEAPSHOT_CONFIG` | Another path for the config file |
| `CHEAPSHOT_DB` | Another path for the [database of batches](pipes.md#manage-batches) |

If none of `-p`, `CHEAPSHOT_PROVIDER`, and `default` names a provider, cheapshot uses `openai` or `anthropic`, whichever key is set. If both are set, name one.

## Your own model server

cheapshot works with servers that speak the OpenAI format, such as vLLM, llama.cpp, and Ollama. They usually need no key:

```yaml
providers:
  vllm:
    base_url: http://my-server:8000
    model: "/models/Qwen3.5-122B-A10B-NVFP4"
    format: openai
    mode: direct
    concurrency: 16
    timeout: 30m
  llamacpp:
    base_url: http://my-server:8080
    model: "Qwen3.6-35B-A3B-UD-Q4_K_XL.gguf"
    format: openai
    mode: direct
    concurrency: 1
  ollama:
    base_url: http://localhost:11434
    model: "llama3:8b-instruct"
    format: openai
    mode: direct
    concurrency: 4
```

`base_url` differs here from the OpenAI Python SDK, where the address includes `/v1`.

### Models that think

Some models, such as Qwen, write out their reasoning before they answer. `max_tokens` covers the reasoning and the answer together. If the reasoning uses most of it, the answer is cut off, and its `finish_reason` is `length`. Qwen's `thinking_budget` is a hint in the chat template that the model can exceed, not a limit that vLLM enforces.

- Set `max_tokens` well above the length of the answer that you expect, such as 16000.
- Remove the reasoning from the output with `extract --strip-thinking`.
- Turn thinking off for a task that doesn't need it.

```bash
# With thinking
cheapshot prepare -p vllm --max-tokens 16000 \
  --extra-body 'chat_template_kwargs={"enable_thinking":true,"thinking_budget":200}'

# Without thinking
cheapshot prepare -p vllm --extra-body 'chat_template_kwargs={"enable_thinking":false}'
```

## Extra fields in a request

You can add fields to the body of a request that cheapshot has no flag for, at three levels. A line goes before the command line, and the command line goes before the config file. Objects inside each other are merged.

1. In the config file, for every request to the provider:

   ```yaml
   providers:
     vllm:
       extra_body:
         chat_template_kwargs:
           enable_thinking: false
           thinking_budget: 100
   ```

2. On the command line, one field at a time. The value is JSON, so a string needs its quotes:

   ```bash
   cheapshot prepare -p vllm \
     --extra-body 'chat_template_kwargs={"enable_thinking":true}' \
     --extra-body 'repetition_penalty=1.05'
   ```

3. In a line of the input:

   ```json
   {"text": "prompt here", "extra_body": {"chat_template_kwargs": {"thinking_budget": 500}}}
   ```

Together, the three levels give these fields:

```json
{
  "chat_template_kwargs": {"enable_thinking": true, "thinking_budget": 500},
  "repetition_penalty": 1.05
}
```

An `extra_body` in a line that isn't an object is an error.

A line can also set `temperature`, `top_p`, `top_k`, `seed`, `stop`, `max_tokens`, `presence_penalty`, `frequency_penalty`, and `min_p` directly, outside `extra_body`. These fields go into the body of the request, and a template can't use them as placeholders.
