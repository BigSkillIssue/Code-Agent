# Fix round 1 for the Python host worker

The Go host worker (UW06a) gets a fix round after its review and a test on real gVisor. The user
decided that the Python worker gets the same fixes: a node can change between the two workers and
back, so both must use the same Docker arguments, labels, networks, addresses, files in the data
folder and messages. What each point asks for is in `uw06-port-note.md`, "Fix round" (points 1 to 9),
and in `forge-web/go/hostworker/API-UW06a.md`, "Round 1" (M and N). This file says which faults Python
has, which tests pin the fix, and which names the tests need.

Paths: `src/` is `forge-web/packages/hostworker/src/forge_hostworker/`, tests are in
`forge-web/tests/`. Line numbers are those of commit 288291e.

## The faults

| Point | In Python | Where | Tests |
| --- | --- | --- | --- |
| 1 The live release again only starts | yes: its containers are removed and made anew | `runner.py:233`, `:291` | `test_hostworker_rebuild.py`: `test_the_live_release_again_*` |
| 2 Clean-up at the start | yes: there is none, and nothing has a `forge.job` label | `cli.py:282` | `test_hostworker_cleanup.py`: `test_the_start_*`, `test_docker_trouble_*`, `test_one_network_that_stays_*`, `test_every_throwaway_carries_its_job`, `test_the_files_hand_over_*`; `test_hostworker_start.py`; `test_android_device.py` |
| 3 `DATABASE_URL` holds an address | yes: it holds the container's name | `postgres.py:114`, `:148` | `test_hostworker_networks.py`: `test_a_database_keeps_its_address_*`, `test_a_checks_steps_*`, `test_without_an_address_*` |
| 4 A subnet of the worker's choice, a fixed address | yes: Docker chooses both | `runner.py:270-277`, `postgres.py:64` | `test_hostworker_networks.py`: `test_the_apps_network_is_the_first_free_one`, `test_without_a_free_subnet_*`, `test_a_subnet_that_overlaps_*`, `test_subnets_are_not_tried_*`, `test_networks_that_cannot_be_listed_*`, `test_apps_that_start_at_once_*`, `test_a_network_that_goes_*` |
| 5 A network without the label stays | yes, follows from 3 | `runner.py:273`, `postgres.py:114` | `test_hostworker_networks.py`: `test_a_network_without_the_label_*`, `test_the_networks_label_*`, `test_an_odd_label_*` |
| 6 `resolv.conf` for gVisor's containers | yes: no mount anywhere | `runner.py:482`, `build.py:72`, `migrate.py:28`, `android.py:44`, `android_device.py:177` | `test_hostworker_resolvconf.py`: `test_only_containers_*`, `test_a_missing_*`, `test_the_clean_up_*`; `test_android_device.py` |
| 7 The choice of the name servers | yes: no `--dns`, no file | `cli.py:74-92`, `:282` | `test_hostworker_resolvconf.py`: the others; `test_hostworker_start.py`: `*_name_server*` |
| 8 `pg_isready -h 127.0.0.1` | yes | `postgres.py:122` | `test_hostworker_networks.py`: `test_the_database_is_asked_over_its_network_address` |
| 9 Doctor's check `names` | yes: missing | `doctor.py:30-66` | `test_hostworker_names.py`; `test_host_edge.py`: `test_a_ready_host_*` |
| M1 A failure after the first start | yes: only "not healthy" is cleaned up, not an error or a job that is cut off; a rollback the same; links are not looked at | `runner.py:244-254`, `:353-365`, `lifecycle.py:29` | `test_hostworker_release_safety.py`: `test_a_release_that_fails_*`, `test_a_link_in_any_service_*`, `test_a_rollback_that_fails_*`; `test_hostworker_rebuild.py`: `*_link_*` |
| M2 The switch is finished | yes: a cancel ends it half-way, and a failure to drop the oldest release fails the new one | `runner.py:255`, `:333-342`, `:366-368` | `test_hostworker_release_safety.py`: `test_a_healthy_release_*`, `test_an_oldest_release_*` |
| M2 in the client ("the job took too long" for a release that is live) | **no**: `asyncio.wait_for` returns the result of a task that finishes in spite of the cancel | `client.py:204` | `test_the_client_reports_*` (guard, green now) |
| M3 A release number built again | yes: the folder is emptied under running containers | `runner.py:200-202` | `test_hostworker_rebuild.py`: `test_a_release_built_again_*`, `test_a_release_in_use_*` |
| M4 Throwaway containers after a failure | yes | `build.py:99`, `migrate.py:54`, `checks.py:91`, `storage.py:28`, `backup.py:69`, `android.py:90`, `android_device.py:162` | `test_hostworker_cleanup.py`: `test_a_throwaway_*`, `test_a_cut_off_job_*`, `test_a_step_that_fails_*` |
| M5 The files' volume | yes: every failure of `inspect` counts as "none", and a cut-off hand-over leaves the volume | `storage.py:25-34` | `test_hostworker_cleanup.py`: `test_a_volume_*` |
| M6 Reserved service names | yes: `production-web` is allowed | `wire.py:49`, `:97` | `test_hostworker_rebuild.py`: `test_a_service_name_*`, `test_other_service_names_*` (guard) |
| N1 Logs before `rm -f` | yes: they are read after it, so they are empty | `runner.py:246-252` | `test_the_logs_are_read_before_the_containers_go` |
| N2 Half dumps | yes, worse than in Go: `pg_dump` writes into `<time>-<tag>.dump` itself, so a half one counts as a dump | `postgres.py:162-170` | `test_hostworker_cleanup.py`: `test_a_cut_off_backup_*`, `test_half_written_dumps_*`; `test_a_backup_leaves_*` (guard) |
| N3 | there is none: the review's list went N1, N2, N4 | | none |
| N4 The source's entries | yes: no limit on entries or on a path's length; many pax global headers raise `RecursionError` inside `tarfile` (about 500 are enough), which escapes `HostRunner.run`; a clash of file and folder raises `OSError`; the thread goes on after the job's end | `build.py:25-41` | `test_hostworker_sources.py` |
| N4 `drop_release` and its marker | yes: the folder goes first | `runner.py:425-431` | `test_an_oldest_release_*[its marker]` |

`test_hostworker_live.py` (marker `docker`, off by default) is Go's `live_docker_test.go`: an app's
whole life on a real Docker with gVisor, and a build that finds a public name. It has never run: no
daemon was there. Run it as root with `uv run pytest -m docker tests/test_hostworker_live.py`.

## Names the tests need

- `forge_hostworker/resolvconf.py`:
  - `HOST_FILES`: `/run/systemd/resolve/resolv.conf`, `/etc/resolv.conf`. The tests replace it, so it is
    read when `name_servers` is called, not as a default argument's value.
  - `name_servers(given=(), files=None) -> list[str]`; `None` means `HOST_FILES`. A wrong value of `--dns`
    is a `ValueError` of one line with `--dns` in it and the reason: `not an IPv4 address`, or `in a private or
    reserved network, which the firewall closes to the containers`; or the whole text
    `--dns: at most 3 name servers`.
  - `resolv_conf(data) -> Path` (`<data>/resolv.conf`) and `write_resolv_conf(data, servers)`: whole or not at
    all, 0644, a link is replaced and not followed, `OSError` when it cannot be written.
- `HostRunner.clean_up()`, async: the folders, containers and networks jobs left. It writes trouble to the
  log (a logger below `forge_hostworker`) and never raises.
- `forge-host-worker run --dns ADDRESS`, up to three times. A wrong value, or a file that cannot be
  written, is exit 2 with `error: ...` on stderr, before the first poll. The order is: `resolv.conf`, then
  `clean_up`, then the first poll.
- `forge-host-worker doctor` before the first `run` (node.sh does that) looks up with a temporary file of
  what `run` without `--dns` would write, and takes it away again.

`HostRunner`'s constructor does not change: containers mount `<data_dir>/resolv.conf`.

## Existing tests that changed

| Test | Change | Why |
| --- | --- | --- |
| `test_hostworker.py::test_a_release_runs_every_service_*` | `DATABASE_URL` has `@10.88.0.2:5432` | point 3 |
| `test_hostworker.py::test_one_network_and_one_database_per_app` | `network create` with subnet, range and label | point 4 |
| `test_hostworker.py::test_a_check_runs_migrations_and_tests_*` | the URL's host is an IPv4 address, not `<network>-db` | point 3 |
| `test_hostworker.py::test_migrations_run_once_*` | the address; "another source is built anew" is now shown with release 2 after a migrate job, not over the live release 1 | points 3 and M3 |
| `test_android_device.py::test_the_app_is_built_installed_*` | the mount of the build; `forge.job=<session>` on both containers | points 2 and 6 |
| `test_host_edge.py::ready_host`, `test_a_ready_host_passes_every_check` | a `resolv.conf` in the data folder; `names` is among the checks | point 9 |

The stand-in Docker (`docker_standin.py`, with `docker_standin_networks.py` and `docker_templates.py`)
now has networks with subnets and addresses, `inspect -f` with Go templates, volumes in use, logs that go
with their container, `--mount` with a missing source, and `hook`, `block` and `overtime` for calls that
fail, hang or take too long. An implementation may use other templates than Go's as long as the stand-in
knows them; it raises on what it does not know.

## For the implementation

- "Cut off" is `asyncio` cancellation: by `wait_for` in the client, or at the worker's end. The switch, and
  every clean-up in an `except` or `finally`, need a task of their own that is awaited to its end
  (`asyncio.shield` in a loop); a second cancel would end a plain `await` there.
- `DockerCli` does not end the docker program when its job is cancelled (`docker.py:58-63`: only its own
  timeout does). Tried out: the client program was still running afterwards. So a cancelled `docker run --rm` may
  still make its container after the clean-up looked for it. No test asks for this, since Go's tests of it
  belong to an earlier decision; it should be fixed with M4.
- `runner.py` has 497 lines and `wire.py` 496: the round needs new modules.

## Differences outside this round

The Go worker has these from its own port, and the Python worker does not. They are not in the round's
list, so no test asks for them; whether Python gets them is open:

- builds run only on `forge-build`, whatever `build_image_network` says;
- a `root` or `output` with `:`, `,` or control characters is refused, as is a value with a line break;
- one job at a time per app and environment;
- folders are 0700, files 0600, and `state.json` is written whole or not at all;
- an unknown job kind, or an sql job without a query, stops the app here (`runner.py:185`).

**Decided (orchestrator, 2026-12-25):** all five come to the Python worker, with their tests in round 2, because a node
can change between the workers and the firewall knows `forge-build` only. A docker program whose job was cancelled is
ended in this round (code with M4; its test comes in round 2).
