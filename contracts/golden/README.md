# Golden data

Generated from the Python Forge, never edited by hand. Regenerate with `uv run python scripts/export_golden.py`
(`--check` changes nothing and fails when a file is missing, stale or orphaned). The TypeScript port is held to
these files: its CLI must reproduce the event streams, and its `prompts.ts` must render the prompt texts
character for character. Providers and templates are described in `providers/README.md` and
`templates/README.md`; the Apple build and store listing data (`apple/`, `uv run python
scripts/export_golden_apple.py`) in `apple/README.md`.

All files are UTF-8 with `\n` line endings. JSON has sorted keys, two-space indent and a final newline.

## runs/ (3 files)

`runs/<name>.json`, one per script in `tests/fixtures/fake/`: `hello`, `fix_buggy`, `live_output`.

- `input.args`: the CLI arguments, `<script>` and `<repo>` standing for the script file and the repo folder.
  The command is `forge --fake <script> -C <repo> run --json --yes "<prompt>"`.
- `input.script`: the FakeProvider script. In `bash` commands `<python>` stands for a quoted interpreter path
  that the harness fills in (so `fix_buggy` runs pytest with the interpreter at hand).
- `input.repo`: `examples/buggy` (copied and committed, like the eval repos) or `<seed>`: a repo holding one
  committed `README.md` with the text `# Sample project\n\nA tiny project for golden runs.\n`.
- `exit_code`, `events`: the JSON lines on stdout, parsed and normalised (below).
- `files_changed`: files added, modified or deleted in the repo (`.git`, `__pycache__`, `.pytest_cache`,
  `.forge` ignored) with the sha256 of the new content.

## evals/ (33 tasks + summary.json)

`evals/<task>.json` for every `evals/tasks/*.toml`, solved by `forge.evals.fake_script(task)`, run through the
same CLI call as a run in a fresh committed copy of the task's repo. Same fields as a run, plus `passed` and
`check`: `{command, exit_code, output}` of the task's check command (`{python}` is kept as a slot). The eval
machinery itself publishes no event stream, so the stream is the one of `run --json`.
`passed` is decided as `forge.evals.run_eval` does: the check command exits 0 (the CLI's own exit code is
`exit_code`). The check output is normalised first, then cut to its last 300 characters.
`evals/summary.json`: per task `{name, category, passed}`, `passed`, `total` and `table`, which is
`forge.evals.results_table` with cost `$0.0000` and time `0.0s` (the table `forge eval` prints; its other
output lines are not recorded).

## prompts/ (index.json + 83 constants + 59 renders + 3 override renders + 26 sent system prompts)

Raw text, so that a comparison is a byte comparison. Two different things are kept apart:

**What `render()` can do** (the prompt library): `constants/`, `render/`, `render_models/`.
- `prompts/constants/<NAME>.txt`: every upper-case text constant of `forge/prompts.py`.
- `prompts/render/<name>.txt`: `render(name, **slots)` for every entry of `PROMPTS`, generic model, with the
  fixed slot values of `index.json`.
- `prompts/render_models/<family>/<name>.txt`: `render(name, model=..., **slots)` for every entry of
  `OVERRIDES` (`gemini-2.5-pro`, `llama3.1:8b`). **The product never produces these**: no caller passes
  `model=` to `render()` for a prompt that has an override (see below).

**What is sent** to the provider: `prompts/sent/<scenario>/<role>.txt`, the system prompt of each of the 13
agent roles, built with the product's own functions (`agent.prompt_for`, `agent.prompt_slots`, `prompts.render`
without `model=`) over a minimal Ctx, exactly as `agent.run_agent` builds it. Only the machine facts `cwd`,
`os`, `shell` and `date` are fixed. Scenarios (`index.json` > `sent_scenarios`): `plain` (nothing optional)
and `full` (memory file, skill, deferred MCP tools, Apple builder, attachment, earlier turns). The Apple block
is empty for `apple_reviewer`, `apple_writer`, `release_reviewer` and `architect`, as in `agent.apple_text`.

`prompts/index.json`: version, fixed slot values, `OVERRIDES`, scenarios and, for every file, its kind, source
name and (for `render`) the slots it used.

## Normalisation (the TS side must apply the same rules)

1. `session_id` and every occurrence of it in text become `S1`.
2. Fields `ts`, `seconds`, `elapsed_s`, `duration_s` become `0`; `usage.input_tokens` becomes `0` (it
   estimates the system prompt, which holds the folder, OS release, shells and date), and so does the first
   number of `(N in, M out tokens)` in `session_done.report`.
3. Folders in any string become `<repo>`, `<home>`, `<tmp>` (longest first, native and posix spelling); the
   interpreter path becomes `<python>`.
4. `in 0.52s` of pytest becomes `in 0.00s`; `duration: 1.2s` of bash results becomes `duration: 0.0s`.
5. Concurrent tool calls: a batch is a maximal run of consecutive `tool_started`/`tool_output`/`tool_finished`
   events. If it holds more than one call and all are concurrency-safe (`can_run_concurrently`), it is sorted
   by (`tool_started` < `tool_output` < `tool_finished`, position of the call in the preceding `model_done`
   message's `tool_calls`). Other batches keep their order. Without this the finish order of parallel reads
   varies from run to run.
6. Each run uses an empty `FORGE_HOME` and `HOME`, and `PYTHONUTF8=1`, `NO_COLOR=1`, `TERM=dumb`.

`ModelDelta` chunking, call ids (`call_0`...) and `tool_output` batching are deterministic and kept as is.
