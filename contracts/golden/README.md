# Golden data

Generated from the Python Forge, never edited by hand. Regenerate with `uv run python scripts/export_golden.py`
(`--check` changes nothing and fails when a file is missing, stale or orphaned). The TypeScript port is held to
these files: its CLI must reproduce the event streams, and its `prompts.ts` must render the prompt texts
character for character. Providers and templates are described in `providers/README.md` and
`templates/README.md`.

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
`evals/summary.json`: per task `{name, category, passed}`, `passed`, `total` and `table`, the text of
`forge --fake eval` with cost `$0.0000` and time `0.0s`.

## prompts/ (index.json + 83 constants + 59 renders + 39 system prompts)

Raw text, so that a comparison is a byte comparison.

- `prompts/constants/<NAME>.txt`: every upper-case text constant of `forge/prompts.py`.
- `prompts/render/<name>.txt`: `render(name, **slots)` for every entry of `PROMPTS`, with the generic model.
- `prompts/system/<family>/<role>.txt`: the finished system prompt (static text, override, environment
  section) of every role prompt, for `generic` (`gpt-5`), `gemini` (`gemini-2.5-pro`) and `local`
  (`llama3.1:8b`); the families differ where `OVERRIDES` says so.
- `prompts/index.json`: version, the fixed slot values, `OVERRIDES`, and for every file its kind, source
  name, model and the slots it used. The composed slots (`skills`, `deferred_tools`, `apple`, `attachments`,
  `conversation`) are built with `render()` as `agent.py` does.

## Normalisation (the TS side must apply the same rules)

1. `session_id` and every occurrence of it in text become `S1`.
2. Fields `ts`, `seconds`, `elapsed_s`, `duration_s` become `0`; `usage.input_tokens` becomes `0` (it
   estimates the system prompt, which holds the folder, OS release, shells and date), and so does the first
   number of `(N in, M out tokens)` in `session_done.report`.
3. Folders in any string become `<repo>`, `<home>`, `<tmp>` (longest first, native and posix spelling); the
   interpreter path becomes `<python>`.
4. `in 0.52s` of pytest becomes `in 0.00s`; `duration: 1.2s` of bash results becomes `duration: 0.0s`.
5. Concurrent tool calls: when a batch of tool events (between two `model_done`) holds several calls that are
   all concurrency-safe (`can_run_concurrently`), its events are sorted by (`tool_started` < `tool_output` <
   `tool_finished`, call id). Without this the finish order of parallel reads varies from run to run.
6. Each run uses an empty `FORGE_HOME` and `HOME`, and `PYTHONUTF8=1`, `NO_COLOR=1`, `TERM=dumb`.

`ModelDelta` chunking, call ids (`call_0`...) and `tool_output` batching are deterministic and kept as is.
