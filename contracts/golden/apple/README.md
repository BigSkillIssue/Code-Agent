# Golden Apple data (U41b, U41c)

Generated from the Python code, never edited by hand: `uv run python scripts/export_golden_apple.py`
(`--check` changes nothing and fails when a file is missing, stale or orphaned). Every file is
`{...}` with sorted keys, two-space indent and a final newline. The xcodebuild outputs are written
to look like Xcode's; they are not recordings of a real Mac. Paths of the data folder and the
project root appear as `<data>` and `<root>`.

| File | What it holds |
| --- | --- |
| `parse-build.json` | `cases[]`: `name`, `input` (`out`, `ok`, `platform`, `action`, `scheme`, `artifact`), `result` (an `AppleBuildResult`), optional `note`. For `parse_build`. |
| `build-report.json` | `cases[]`: `name`, `root`, `result` (an `AppleBuildResult`), `report` (the text of `build_report`, no trailing newline). |
| `schemes.json` | `pick[]`: `schemes` and `picked` (platform to name or null) for `pick_scheme`. `listing[]`: the answer of `xcodebuild -list -json` (`output`, text or object, and `exit_code`) with `result` (`value` or `error` and `hint`) and the `calls`. |
| `devices.json` | `cases[]`: `simctl` (the answer of `simctl list devices available --json`, object or text), `platform`, `wanted`, `configured_devices` (null: the default), `result` (`[udid, name]` or `{error, hint}`). `runtime_version[]`, `default_devices`. |
| `argv.json` | `builds[]`, `releases[]`, `projects[]`: every call the builder makes as `calls[]` of `{argv, timeout}` (seconds), with the `result` (`{value}` or `{error, hint}`). |
| `listing.json` | `facts` (field names, categories, URL pattern), `valid[]` (`input`, `listing_json` as `save_listing` writes it, `compact_json`), `invalid[]` (`input`, `errors` as `loc`, `msg`, `type`, `problems`, and `errors_json_mode` where it differs), `booleans[]`, `drafts[]`. |

Facts to know:

- The builder cases run the real `XcodeBuilder` with `run` replaced by a recorder, so no Xcode is needed.
  The recorder makes `Demo.xcodeproj` when `xcodegen` ran, like the real tool.
- `listing_json` has no trailing newline (as `save_listing` writes it); `problems` is the text Forge
  Web shows (`loc` joined by `.`, or `listing`, then the message, joined by `; `).
- `errors` come from `model_validate` on a parsed object (what the server does). The top-level
  "not an object" message differs in `model_validate_json`: see `errors_json_mode`.
- The case "a line number beyond 2^53" does not survive `JSON.parse`; compare it as text.
- No data for the stage B texts of the flows and `save_approval`.
