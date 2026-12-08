# Forge contract schemas

JSON Schemas of everything that crosses a boundary: events, messages, plan models, port models,
`ForgeConfig`, the app manifest and the arguments of all registered tools. They are the contract
for the TypeScript port. **Generated, never edited by hand.**

Regenerate after any change to the models or tools:

    uv run python scripts/export_schemas.py

`tests/test_contracts_export.py` fails when the files are out of date.

## Layout

- `events/`: one schema per event (`Event` subclasses, discriminator `kind`), the finding models
  they embed, and `AnyEvent.json`, the discriminated union that `parse_event` accepts.
- `messages/`: provider models (`Message`, `ToolCall`, `ToolResult`, `Usage`, `ChatRequest`, ...).
- `plan/`: `Question`, `TaskSpec`, `Step`, `Plan`, `Todo`.
- `ports/`: the pydantic models of `ports.py` (Protocols and exceptions are not exported).
- `config/ForgeConfig.json`: the same `ForgeConfig.model_json_schema()` that `forge config schema` prints.
- `app/`: `AppManifest`, `ManifestProblem`.
- `tools/<name>.json`: `{name, description, parameters}` per tool in `REGISTRY`; `parameters` is
  exactly the schema the provider receives (refs inlined, titles removed).
- `api/`: `Report`, `Attachment`, `HookOutcome`.
- `structured/`: models of structured model answers (`Verdict`, `Blueprint`, the three `ReviewAnswer`s, `PrivacyAnswer`), named `<module>.<Class>.json`.
- `index.json`: every file with its source (`module:Class`).

## Mode

Models are exported in pydantic's `validation` mode: it states what a reader must accept (fields
with defaults are optional). For every exported model the `serialization` schema is identical today,
so one file serves both directions; a test fails if that changes, then `*.input.json` and
`*.output.json` become necessary.

Single-value `kind`/`type` fields (event and part discriminators) are listed as `required`, because readers reject objects without them even though pydantic gives them a default.

Files are UTF-8, `\n` line endings, sorted keys, two-space indent, no timestamps or paths.
