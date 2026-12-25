# Collected review of phase 1 (Go host worker), decisions of the orchestrator

Round 1 is UW06a's own (`uw06-port-note.md`, last section). Round 2 covers UW06b, UW07a and UW07b: tests first, then code.

## Code review (2026-12-25, on 7b54d43)

| No. | Severity | Finding | Decision |
| --- | --- | --- | --- |
| C1 | high | A download that hangs holds the edge's one turn: after a release Caddy points at the stopped container, successful jobs are reported as failed, after a restart no app is served | Fix. `Refresh` loads Caddy first with the downloads that are there. The downloads have a loop of their own, without the turn, and ask for a refresh when something changed. `OnChange` runs outside the job's time limit with a limit of its own (30 s), and a result that is ok stays ok (together with M2) |
| C2 | medium | A restore drill's download ends after 600 s in all, so large backups always "fail" | Fix. No limit in all but the job's; 90 s without a byte ends it |
| C3 | medium | Any error of `docker volume inspect` counts as "no files": a backup without the app's files is reported as good | Fix. Only "no such volume" means none; and a live plan with storage whose volume is missing is an error |
| C4 | medium | Docker errors other than "cannot connect" count as "container is gone": Caddy loses every app | Fix. Only "No such container/object" means gone, everything else is an error and Caddy keeps what it serves |
| C5 | low | A result that could not be reported is lost; the server offers the job again, and `sql` writes twice | Fix in the worker: report again with pauses (5 tries within about 2 minutes, the job listed as running meanwhile), and keep the last 100 finished results in memory: a job offered again is answered, not run. New server: never offer `sql` again |
| C6 | low | An app name that ends with `-` is released but never served | Fix. The worker refuses the release with a plain reason; the new server and the manifest check refuse the name (open issue) |
| C7 | low | `uiautomator dump` can fail with exit 0; the old screen is read then | Fix. Remove the file in the same shell call before the dump; no file afterwards is an error that says to try again |
| C8 | low | An emulator whose start was cut off can appear after its `rm -f` | Fix with M4: after a start that was cut off, `rm -f` again after a short pause |
| C9 | nit | Every error of the database question becomes "no database on this host" | Fix as C3 |
| C10 | nit | Apps without a database fail every scheduled archive | Server's matter, open issue for phase 4 |
| C11 | nit | A comment in `devicesession` says the server sees that a worker is gone | Correct the comment |
| C12 | tests | `result.Code == codeTimeout` in `live.go` has no test | Add one |
