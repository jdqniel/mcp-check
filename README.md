# mcp-check

[![CI](https://github.com/jdqniel/mcp-check/actions/workflows/ci.yml/badge.svg)](https://github.com/jdqniel/mcp-check/actions/workflows/ci.yml)

Contract tests for stdio [MCP](https://modelcontextprotocol.io) servers. Fail the PR when a tool schema breaks, bloats or slows down. No LLM, no API keys.

```sh
go install github.com/jdqniel/mcp-check/cmd/mcp-check@latest
```

## Quickstart

```sh
mcp-check inspect -- node dist/server.js   # look: tools, token cost, latency
mcp-check init -- node dist/server.js      # write mcp-check.yaml
mcp-check run --update-snapshots           # record the baseline; commit .mcp-check/
mcp-check run                              # check against it
```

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

Exit codes: `0` all checks passed, `1` a check failed, `2` bad usage or config. `--json` prints the full report.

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
| Handshake | `initialize` fails, or the server doesn't declare `tools` |
| Tool definitions | `inputSchema` is not valid JSON Schema, or a name or description is missing, malformed or duplicated |
| Token budget | Tool definitions outgrow `max_total_tokens` or `max_tool_tokens` |
| Latency | Startup, `tools/list` or a call exceeds its budget |
| Breaking changes | Compared with the snapshot: a tool or parameter is removed, a parameter becomes required, or a type or enum narrows |
| Tests | A `tools/call` result doesn't match its assertions or golden snapshot |
| Clean stdout | The server prints anything but JSON-RPC to stdout |

Tokens are estimated at 4 characters each: good for budgets, not billing. Breaking-change detection follows nested objects, arrays and local `$ref`s; it does not compare constraints such as `minimum` or `pattern`.

## `mcp-check.yaml`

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

snapshots: .mcp-check     # directory, relative to this file

tests:
  - name: search finds docs
    tool: search_docs
    args: { query: install }
    max_ms: 2000
    assert:
      - contains: Install                    # no path: the result's text
      - path: structuredContent.total
        equals: 2
      - path: content[0].text.items[0].title # reads JSON inside text
        regex: ^Inst
    snapshot: true
    ignore: [structuredContent.at, "content[*].text.at"]

  - name: unknown document is an error
    tool: delete_doc
    args: { path: nope.md }
    expect_error: true
```

- **Conditions:** `equals`, `contains`, `regex` and `exists`. Paths use dots, `[0]` and `["odd.key"]`; `[*]` works in `ignore` only.
- **Errors:** `expect_error` accepts both `isError: true` and JSON-RPC errors. Assert on the latter with `error.code` and `error.message`.
- **Snapshots:** `ignore` masks values that change on every run. A failing test never overwrites its snapshot.

Only stdio servers are supported. Checks call your tools for real, so point the server at test data.

## Development

```sh
make check   # fmt, vet, lint, race tests, build (Go 1.24+)
make demo    # check the bundled mock server
```

License: [MIT](LICENSE).
