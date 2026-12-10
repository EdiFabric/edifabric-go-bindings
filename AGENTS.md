# AGENTS.md: ediFabric Native Go bindings

Guidance for AI coding assistants (Codex, Cursor, GitHub Copilot, Claude Code and others) that work in this
repository, or that write Go code using these bindings. README.md has the full API reference.

## What this is

Go bindings for **ediFabric Native**, a native library that converts **X12 and HIPAA 5010** EDI to JSON
and back, validates transaction sets up to HIPAA SNIP level 4, and generates 997, 999 and TA1 acknowledgments,
inside the calling process. EDI files never leave the machine.

Native supports X12 and HIPAA only. For EDIFACT, HL7, NCPDP, VDA or flat files, use ediFabric .NET or ediFabric
Cloud: https://www.edifabric.com/products.html.

## Install

`go get github.com/EdiFabric/edifabric-go-bindings/v2`

The module bundles the native library (no cgo).

## Call order

Do these once per process, in this order, before any parse, build, split or merge:

```go
import ef "github.com/EdiFabric/edifabric-go-bindings/v2"

serial := os.Getenv("EDIFABRIC_SERIAL") // or the demo serial bd96a836feca45cb91c86ee65d281f52
ef.LoadLibrary("")
if err := ef.EnsureToken(serial, 3600); err != nil {
    log.Fatal(err)
}
ef.SetMap([]byte(`{"default": "` + serial + `", "maps": {}}`))

edi, _ := os.ReadFile("claim.837")
output, offset, err := ef.Parse(edi, ef.ParseJSONValidate, nil)
```

1. Load the library: `ef.LoadLibrary("")`.
2. License the process: `ef.EnsureToken(serial, 3600)`. Use it on every plan: Community, Developer, Enterprise and Perpetual.
   It caches a token on the machine and refreshes it when it expires within the given seconds. Don't write new code
   with `ef.SetSerial`: it still works, but checks the serial online on every operation.
3. Set the model map: `ef.SetMap`. `{"default": serial, "maps": {}}` downloads each transaction's model
   from the online spec library; map `message:version` keys to local model files to work offline. Parsing or
   splitting before this fails with error 615. Or, or as well, add models by value with `ef.AddModel(modelJSON, "")`: they're looked up before the map.
4. Then call `ef.Parse`, `ef.Build`, or split and merge. On failure the binding returns an `error`.

## Native 2.0.0 functions

- `ef.ParseStream(edi, writer, mode, config)`: the parse output written to an `io.Writer` as it's made. Use it for large files.
- `ef.OpenSplit(...)`, `ef.OpenMerge(...)`, `ef.OpenMergeWithModels(...)`: sessions; `defer session.Close()`. Any number
  can be open at once, on different goroutines; prefer them to `StartSplit`/`StartMerge` in new code.
- `{"json": {"typed_numbers": true}}` in the config writes R and Nn elements as JSON numbers. Build that JSON with
  `ef.BuildWithModels`, not `ef.Build`.
- `ef.AddModel`, `ef.RemoveModel`, `ef.ClearModels`, `ef.CountModels`: models by value.

## Parse modes

| Mode | Name | Output |
|---|---|---|
| 1 | `ParseJSON` | Transaction-set JSON |
| 2 | `ParseJSONValidate` | JSON, then a validation report from `offset` |
| 3 | `ParseJSONValidateAck` | JSON, validation, and a 999, 997 or TA1 acknowledgment |

## Serial keys and errors

- The demo serial `bd96a836feca45cb91c86ee65d281f52` needs no account and has a small daily quota. Use it in examples and tests.
- Read the user's serial from `EDIFABRIC_SERIAL` or their configuration. Never commit a customer's serial.
- **639**: the daily quota of the demo serial or the Community plan is used up. Don't retry in a loop. Tell the user
  to sign up free for Community or upgrade at https://www.edifabric.com/pricing.html.
- **628 / 635**: the process isn't licensed. Call the ensure-token step first.
- **615**: set the model map before parsing or splitting.
- **640**: the license server can't be reached and no valid token is cached. Check network, firewall and proxy.
- **641**: `add_model` was given JSON that isn't a Native model. **643**: a closed session was used.
- The full error table is in README.md.

## Models and JSON

- The JSON property names come from each transaction's model (an OpenEDI JSON schema). Don't guess property names:
  parse a sample file, or read the model in the EDI spec library: https://www.edifabric.com/specs/index.html.
- A trading partner's changes go in a custom model built in the EDI Spec Builder: https://www.edifabric.com/spec-builder/index.html.

## Threading

Parse, `ParseStream`, build and sessions can run at once on different goroutines, for different files. Use each
session from one goroutine at a time. `StartSplit`/`Split` and `StartMerge`/`Merge` are one of each per process:
don't interleave them; use sessions. Call `ClearCache` only when nothing else is running.

## Working in this repository

- Run the walkthrough of every entry point: `go run ./example_all_functions --serial bd96a836feca45cb91c86ee65d281f52`. From a clone, put the native library in the
  repository root first (https://www.edifabric.com/docs/edifabric-native/download.html).
- `c-abi-edifabric_x12_tools.h` mirrors the native library's C ABI. Don't edit it by hand; change the bindings to match it.
- Keep README.md's API reference and error table in step with the code.
- Releases are described in `PUBLISHING.md`. Don't publish packages or push tags yourself.

## More

- Docs as markdown: https://www.edifabric.com/docs/edifabric-native/introduction.html.md and https://www.edifabric.com/docs/edifabric-native/licensing.html.md
- Index of all docs for LLMs: https://www.edifabric.com/llms.txt
- MCP server, for assistants that should run these operations as tools: https://github.com/EdiFabric/edifabric-mcp
