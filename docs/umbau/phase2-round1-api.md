# Phase 2, round 1 of the collected review: what the tests fix

Written with the tests, before the code. The decisions are in `review-phase2.md` (A1 to A8, B1, B2); the API stays
that of `ts/packages/local/test/API-U41b.md` and `ts/packages/core/test/factory/API.md`. Every text here is **new**
(not Python's); `<r>` is `pyRepr`.

## `XcodeBuilder` (`@forge/local`)

- **Queue (A1, A3).** `build`, `releaseArchive`, `screenshot` and `close` run in the order of the calls. A failed or
  aborted call does not stop the next. A call that is aborted while it waits rejects at once with `signal.reason`,
  starts nothing, and the calls behind it still wait for the running step. `close()` ignores the signal, also while it
  waits. `run()` is not queued (the steps use it themselves). A picture asked for after `close()` starts a simulator
  again; it takes another `close()`.
- **Whose simulator (A6).** One that `simctl list` shows as `Booted` is not the builder's, unless this builder started
  it earlier. Whether `simctl boot` is still called for it is left open.
- **Shutting down (A7, A8).** `close()` tries every simulator and then throws one `AppleBuildError`:
  `these simulators could not be shut down: PHONE (<why>), TABLET (<why>)`, hint `""`. `<why>` is the last line of the
  output, else `exit code <n>`, or the message of the `AppleBuildError` of `run`. A simulator that failed stays the
  builder's own, and the next `close()` tries only those. Output with `current state: Shutdown` counts as shut down.
  Decided on 2026-12-25 after a question: the same holds when a simulator does not make room for the next device. The
  picture is taken all the same, and `close()` tries the old one again.
- **Known limit.** The queue is the builder's: two builders with one data folder still share `shots/macos.png`.
- **Memory (A2).** Messages, file names, `log_tail` and the texts of errors are copies: 4 logs of 20 MB leave less than
  30 MB behind.
- **End of a program (A4).** What is left of its process group is gone when `run()` resolves (POSIX), for every exit
  code and with `split`.
- **App in the picture (A5).** Before the picture's build every `*.app` in that products folder is removed, and only
  that. A link is removed itself, never its target; a products folder that is a link is not followed (whether the
  picture then works is left open). `build` and the archives remove nothing.
- **Picture (A8).** More than 50 MB (50 * 1024 * 1024 bytes): `the screenshot is larger than 50 MB`, from the size of
  the open file, before it is read. Exactly 50 MB is accepted.

## Names and the manifest

- `findProject` (A8): the workspace or project it takes may not start with `-`:
  `a project may not start with a dash: <r>`, hint `""`. Only the chosen name counts.
- `parseManifest`, wrong type (B1): one problem per value, pydantic's text (`Input should be a valid list` for
  `services = ""`). The texts that `manifest-issues.ts` and `store-listing-problems.ts` share move to one place; no
  test can see that.
- `parseManifest`, a date or time for `database`, `storage`, `mail`, `payments`, a service or `env`: refused with
  pydantic's text, `Input should be a valid dictionary or instance of Database` (`env`: without a model), as in Python.
- `parseManifest`, `services.<n>.root` and `.output` (B2): refused when it is absolute (`/`, `\`, or a drive like `C:`) or has
  a `..` between `/` or `\`, on every system alike: `<r> is not a folder inside the product: use a relative path without ..`.
  Reported together with Forge's other rules for services. Python takes any text (deliberate deviation). The host
  worker's wire model has the same rule for both. The schema does not change
  (`contracts/schemas/app/AppManifest.json` has plain strings), and no golden case is affected.
- Known deviations of `parseManifest` that stay: `version = true` is refused (`Input should be 1`; Python takes it as
  1), and `nan` or `inf` in a whole number field gives `Input should be a valid integer, got a number with a fractional
  part` (Python: `Input should be a finite number`).

## Fakes

`test/support/fake-apple-tool.cjs` keeps the state of its simulators (`AppleFakes.running()`, `start(udid)`); one boots
on when its `simctl` is stopped, and `bootstatus -b` starts one that is down, as the real one does. New in `FakeState`:
`boot_ms`, `delays`, `app_name`, `app_mode`, `app_quit_ms`, `picture`, `show_apps`.
