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

## Security review (2026-12-25, on 7b54d43)

No high finding.

| No. | Severity | Finding | Decision |
| --- | --- | --- | --- |
| S1 | medium | After a reboot Docker starts the apps before the firewall's rules are loaded, connections opened then stay open, and when `firewall --apply` fails the apps run without any | Fix, in two parts. (a) Unit and installer (after UW09a): `forge-firewall.service`, oneshot, `Before=docker.service`, `ExecStartPre=-iptables -N DOCKER-USER`, and Docker requires it by a drop-in: no rules, no Docker. (b) Go: `run` checks jumps and chains at its start and before every job that starts containers, loads them again every 5 minutes when something is missing (the mesh's too), and refuses such a job when that fails |
| S2 | medium | What containers print goes to the host's disk without a limit (files' tar, dump, bundle): a sparse file of 10 TB fills the disk at the next backup | Fix. A writer with a limit around each: files at most `StorageGB` + 10 % + 64 MiB, dump 100 GiB, bundle 2 GiB; every output also stops at 5 % (at least 5 GiB) free disk. Over it: the container ends, a plain error, nothing left |
| S3 | medium | The backup's tar runs as root without `DAC_OVERRIDE`: one private file (0600) of the app makes every backup fail | Fix. `--user 0:0 --cap-add DAC_READ_SEARCH --read-only` and limits for memory, CPU and processes |
| S4 | medium, Python only | `shutil.rmtree` of Python 3.12 fails from about 1000 levels on: folders of builds and of deleted apps stay | Not now: part of the question to the user whether the Python worker is mended at all |
| S5 | low | Builds of different customers share an open network | Fix. `enable_icc=false`; an existing `forge-build` with another subnet or without the option is refused with the command that mends it; `doctor` checks both |
| S6 | low | Extremely deep folders survive the clean-up (`os.RemoveAll` holds a descriptor for each level) | Fix. Remove without one descriptor per level; what could not be removed is logged |
| S7 | low | Writing SQL of the agent can switch its time limit off and hold locks for ever | Fix. `timeout -k 5 <s>` in the container, and after a cut-off `pg_terminate_backend` for both roles |
| S8 | low | The firewall knows two source networks only; a network elsewhere has no rules | Fix. Each network the worker uses is checked to lie in 10.88.0.0/16 or to be 10.89.0.0/24, the throwaway ones get their subnet from the worker, too |
| S9 | nits | Settings of the SQL roles per database survive; two apps with one host; group 0 for `/dev/kvm`; no `--memory-swap` for the emulator; `forge0` stays up without an address; links above `certificates` | Fix all in the worker: `ALTER ROLE … IN DATABASE app RESET ALL` and the revoke of memberships whoever granted them; a host or domain that is taken or lies under the apps domain is left out with a warning; group 0 refused; `--memory-swap` equal to `--memory`; `wg-quick down` and closed rules when the address is gone; each folder from Caddy's storage on opened without links |

S1 (a), S2, S3, S5, S7 and S8 hit the Python worker alike.

## The Python host worker is mended too (user, 2026-12-25)

The user decided that both host workers get the fixes: the two faults under real gVisor, UW06a's round 1 where Python
has the same fault, and round 2 above (S4 included). This replaces "Python keeps both faults for now" in
`uw06-port-note.md` and the "not now" of S4.

- Both workers do the same: the same Docker arguments, labels, networks, files in the data folder and messages, because a
  node can change from one to the other and back (UW09a). The Go tests of a round are the model for the Python ones.
- Order: tests of Python round 1 next to the Go round, then its code; round 2 for both afterwards. Real Docker with gVisor
  is the last check of each round, for both workers.
- No new package; `runner.py` (497 lines) is split by responsibility when it has to grow.
- Round 2 also brings the Python worker what the Go one has from its port (`py-round1.md`, "Differences outside this
  round"): builds on `forge-build` only, refused `root`/`output`/values with odd characters, one job at a time for each app
  and environment, 0700/0600 and a `state.json` written whole or not at all, an unknown job kind never stops an app.
