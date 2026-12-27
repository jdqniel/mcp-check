# mcp-check

[![CI](https://github.com/jdqniel/mcp-check/actions/workflows/ci.yml/badge.svg)](https://github.com/jdqniel/mcp-check/actions/workflows/ci.yml)

`mcp-check` runs contract tests against stdio [MCP](https://modelcontextprotocol.io) servers in CI. It catches broken tool schemas, token bloat, slow handshakes, and regression bugs in pull requests without calling an LLM or spending API credits.

- **Token budgets:** tool definitions take up context in every session. Set a limit per tool or for the whole server, and a pull request that exceeds it fails.
- **Made for CI:** one binary or a GitHub Action, with exit codes, JSON output, and snapshots you commit and review like code.

## Install

Download a binary for macOS or Linux (`arm64` or `x86_64`) from the [releases page](https://github.com/jdqniel/mcp-check/releases). For example, on an Apple silicon Mac:

```sh
v=v0.1.0 name=mcp-check-$v-macos-arm64
curl -fLO "https://github.com/jdqniel/mcp-check/releases/download/$v/$name.tar.gz"
curl -fLO "https://github.com/jdqniel/mcp-check/releases/download/$v/$name.tar.gz.sha256"
shasum -a 256 -c "$name.tar.gz.sha256" && tar -xzf "$name.tar.gz"
"$name/mcp-check" --version   # then move it to a directory on your PATH
```

Or build it with Go 1.24 or newer:

```sh
go install github.com/jdqniel/mcp-check/cmd/mcp-check@latest
```

## Quickstart

```sh
mcp-check inspect -- node dist/server.js   # inspect tools, token cost, and latency
mcp-check init -- node dist/server.js      # generate mcp-check.yaml
mcp-check run --update-snapshots           # record a baseline and commit .mcp-check/
mcp-check run                              # verify against the baseline
mcp-check tap -- node dist/server.js       # watch live traffic from a real client
```

Example output when a pull request introduces breaking schema changes:

```console
$ mcp-check run
mock-docs 1.0.0

✓ handshake  (MCP 2025-11-25)
✓ latency  (init 395ms, tools/list 1ms)
✓ tool definitions  (2 tools)
✓ token budget  (≈112 tokens of 400)
✗ breaking changes
    - delete_doc: tool was removed
    - search_docs: parameter "limit" changed type from integer to string
    - search_docs: new required parameter "index"
✓ test: search finds the install guide  (1ms)
✓ clean stdout

6 passed, 0 warnings, 1 failed
```

`mcp-check` exits with `0` when all checks pass, `1` when a check fails, and `2` on invalid flags or config. Pass `--json` to emit the full report as JSON.

## GitHub Action

```yaml
steps:
  - uses: actions/checkout@v7
  - run: npm ci && npm run build
  - uses: jdqniel/mcp-check@v0
    with:
      config: mcp-check.yaml   # default
```

## What it checks

| Check | Fails when |
| --- | --- |
| Handshake | `initialize` fails, or the server does not advertise the `tools` capability. |
| Tool definitions | An `inputSchema` is invalid JSON Schema, or a tool name or description is missing, malformed, or duplicated. |
| Token budget | The `tools/list` payload exceeds `max_total_tokens` or `max_tool_tokens`. |
| Latency | Process startup, `tools/list`, or an individual tool call exceeds its millisecond budget. |
| Breaking changes | A tool or parameter disappears, an optional parameter becomes required, or a type or enum narrows compared with the saved snapshot. |
| Tests | A `tools/call` result fails an assertion or differs from its golden snapshot. |
| Clean stdout | The server writes non-JSON-RPC output to stdout. |

`mcp-check` estimates token counts at 4 characters per token, which works well for regression budgets even though it is not an exact tokenizer. Breaking-change detection traverses nested objects, arrays, and local `$ref` definitions, but it does not compare numeric or regex constraints such as `minimum` or `pattern`.

## Configuration (`mcp-check.yaml`)

```yaml
server:
  command: [node, dist/server.js]
  cwd: .                  # relative to this file
  env: { LOG_LEVEL: error }
  timeout_ms: 30000       # per request

budgets:                  # all optional
  max_total_tokens: 8000
  max_tool_tokens: 1500
  max_init_ms: 10000      # process start to initialize response
  max_list_ms: 2000

schema:
  require_descriptions: true
  require_param_descriptions: false
  name_pattern: '^[a-zA-Z0-9_-]{1,64}$'

snapshots: .mcp-check     # directory relative to this file

tests:
  - name: search finds docs
    tool: search_docs
    args: { query: install }
    max_ms: 2000
    assert:
      - contains: Install                    # without path, checks the result text
      - path: structuredContent.total
        equals: 2
      - path: content[0].text.items[0].title # parses JSON inside text blocks
        regex: ^Inst
    snapshot: true
    ignore: [structuredContent.at, "content[*].text.at"]

  - name: unknown document is an error
    tool: delete_doc
    args: { path: nope.md }
    expect_error: true
```

Details on writing assertions:

- Supported matchers are `equals`, `contains`, `regex`, and `exists`. Paths support dot notation, array indexes like `[0]`, and quoted keys like `["odd.key"]`. Wildcard `[*]` is supported in `ignore` only.
- Setting `expect_error: true` accepts both MCP tool errors (`isError: true`) and JSON-RPC protocol errors. You can assert on protocol errors using `error.code` and `error.message`.
- Use `ignore` to mask timestamps, IDs, or other dynamic fields in snapshots. A failing test never overwrites its snapshot file.

`mcp-check` supports stdio servers only. Because it executes your tools for real, point the server at test fixtures or a local database rather than production data.

## Watching live traffic: `mcp-check tap`

`run` tests a server on its own. `tap` sits between a real client and the server and shows each JSON-RPC call with its latency, size and errors, plus the token cost of every tool. It forwards bytes unmodified and mirrors signals, stderr, and the exit code.

![Live view: token cost per tool and recent calls with latency and errors](docs/live-view.png)

Put it in front of the server command in your MCP client config:

```json
{
  "mcpServers": {
    "everything": {
      "command": "mcp-check",
      "args": ["tap", "--log", "/tmp/everything.jsonl", "--ui", ":8787", "--",
               "npx", "-y", "@modelcontextprotocol/server-everything"]
    }
  }
}
```

| Flag | Effect |
| --- | --- |
| `--log <file>` | Append a JSONL trace (created with mode `0600`) |
| `--ui <addr>` | Serve a live view (`:8787` binds loopback; give a host to expose it) |
| `--payloads` | Record params and results in the trace. Off by default because they may contain secrets |
| `--quiet` | Do not print calls to stderr |

Each call is printed to stderr as it finishes (`→` client request, `←` server request):

```
[mcp-check] → tools/call search_docs           ok           159ms     110B
[mcp-check] → tools/call update_index          tool_error   0.4ms     119B  index unavailable: update_index
[mcp-check] 7 calls, 2 errors, p95 159ms, 4 tools ≈ 447 tokens
```

`mcp-check tap report trace.jsonl` summarizes a trace: slowest tools, heaviest definitions, tools never called, and errors. It accepts `--top <n>` and `--json`. If inspection cannot keep up with traffic, `tap` drops inspection events and reports how many, rather than slowing the server down.

## Development

```sh
make check     # runs fmt, vet, lint, race tests, and build
make demo      # runs mcp-check against the bundled mock server
make demo-tap  # runs mcp-check tap with the live view on :8787
make dist      # builds the release archives and Homebrew formula into dist/
```

Pushing a `vX.Y.Z` tag publishes a release and moves the major tag (`v0`) that the GitHub Action uses. To try the build without publishing, run the Release workflow by hand and download its `dist` artifact. Each release includes `mcp-check.rb`, a Homebrew formula ready to copy into a tap.

License: [MIT](LICENSE).
