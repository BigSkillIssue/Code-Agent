package hostworker_test

// SEC-W6: the agent's SQL on its hosted app's database (agent_sql.py, W54) is hostile input. Reads run as
// forge_reader in read-only transactions, writes as forge_writer, neither a superuser, both set up by the
// worker as app before every query; psql's own commands are refused, and a read is one statement that reads.
//
// Ported from tests/test_sec_app_sql.py:
//   - test_reads_and_writes_never_run_as_the_superuser -> TestReadsAndWritesNeverRunAsTheSuperuser
//   - test_psql_meta_commands_are_refused -> TestPsqlMetaCommandsAreRefused
//   - test_a_read_is_one_reading_statement -> TestAReadIsOneReadingStatement
//   - test_ordinary_reads_still_run -> TestOrdinaryReadsStillRun
// Every further vector was run through Python's refusal() (Unicode white space, comments, quoting); Go must
// refuse what Python refuses. The set-up script is agent_sql.SETUP, word for word.

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const (
	noMeta     = "psql's own commands (a leading backslash) are not run; send SQL"
	oneAtATime = "a read is one statement (no ';' before its end); send one query at a time"
	onlyReads  = "a read starts with SELECT, WITH, TABLE, VALUES, EXPLAIN or SHOW; writes need write"
)

// setupSQL is agent_sql.SETUP.
const setupSQL = `DO $forge$
DECLARE
  who text;
  granted text;
  allowed text[];
BEGIN
  FOREACH who IN ARRAY ARRAY['forge_reader', 'forge_writer'] LOOP
    BEGIN
      EXECUTE format('CREATE ROLE %I', who);
    EXCEPTION WHEN duplicate_object THEN NULL;
    END;
    EXECUTE format('ALTER ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION '
                   'NOBYPASSRLS INHERIT CONNECTION LIMIT 4 PASSWORD NULL', who);
    EXECUTE format('ALTER ROLE %I RESET ALL', who);
    allowed := CASE who WHEN 'forge_reader' THEN ARRAY['pg_read_all_data']
               ELSE ARRAY['pg_read_all_data', 'pg_write_all_data'] END;
    FOR granted IN
      SELECT g.rolname FROM pg_auth_members m
      JOIN pg_roles g ON g.oid = m.roleid JOIN pg_roles r ON r.oid = m.member
      WHERE r.rolname = who AND NOT g.rolname = ANY (allowed)
    LOOP
      EXECUTE format('REVOKE %I FROM %I', granted, who);
    END LOOP;
    FOREACH granted IN ARRAY allowed LOOP
      EXECUTE format('GRANT %I TO %I', granted, who);
    END LOOP;
  END LOOP;
END
$forge$`

// psqlSetup and psqlQuery match the two psql runs of a query.
func psqlSetup(c []string) bool { return isCount(c) && argAfter(c, "-U") == "app" }
func psqlQuery(c []string) bool { return isCount(c) && argAfter(c, "-U") != "app" }

// sqlDocker is a stand-in whose shop has a running database that answers every psql.
func sqlDocker() *dockerStandIn {
	d := newDockerStandIn()
	d.containers[shopDB] = &standInContainer{labels: map[string]string{"forge.app": "shop", "forge.role": "database"}, running: true}
	d.order = []string{shopDB}
	d.hook = answers(reply{isCount, res(0, "id\n1", "")})
	return d
}

func sqlJob(query string, write bool) host.HostJob {
	job := shopJob(host.SQL, 0, nil)
	job.SQL = &host.SqlQuery{Query: query, Write: write, TimeoutS: 15}
	return job
}

// runSQL runs one query against a fresh stand-in.
func runSQL(t *testing.T, query string, write bool) (host.JobResult, *dockerStandIn) {
	t.Helper()
	d := sqlDocker()
	return mustRun(t, runnerFor(t.TempDir(), d), sqlJob(query, write), "", nil), d
}

// psqlRuns are the psql calls.
func psqlRuns(d *dockerStandIn) [][]string {
	return slices.DeleteFunc(d.callsOf("exec"), func(c []string) bool { return !isCount(c) })
}

func TestReadsAndWritesNeverRunAsTheSuperuser(t *testing.T) {
	query := "select * from orders"
	read, d := runSQL(t, query, false)
	if !read.OK || read.Error != "" || read.LogTail != "id\n1" {
		t.Fatalf("read = %+v", read)
	}
	runs := psqlRuns(d)
	setup := []string{"exec", "-e", "PGOPTIONS=-c client_min_messages=warning", shopDB, "psql", "-U", "app",
		"-d", "app", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-c", setupSQL}
	asReader := []string{"exec", "-e", "PGOPTIONS=-c statement_timeout=15000 -c default_transaction_read_only=on", shopDB,
		"psql", "-U", "forge_reader", "-d", "app", "-X", "-v", "ON_ERROR_STOP=1", "--csv", "-c", query}
	if len(runs) != 2 || !slices.Equal(runs[0], setup) || !slices.Equal(runs[1], asReader) {
		t.Fatalf("psql ran\n%q\nwant the set-up as app\n%q\nthen\n%q", runs, setup, asReader)
	}
	for _, part := range []string{"forge_reader", "forge_writer", "NOSUPERUSER", "NOCREATEROLE", "PASSWORD NULL", "pg_read_all_data", "pg_write_all_data"} {
		if !strings.Contains(runs[0][len(runs[0])-1], part) {
			t.Errorf("the set-up lacks %s", part)
		}
	}
	if s := runs[0][len(runs[0])-1]; strings.Contains(s, "pg_execute_server_program") || strings.Contains(s, query) {
		t.Errorf("the set-up holds what it must not: %s", s)
	}
	if !d.called("container", "inspect", "-f", "{{.State.Running}}", shopDB) {
		t.Errorf("the database was not looked for: %q", d.callsOf("container"))
	}

	update := "update orders set paid = true"
	write, d := runSQL(t, update, true)
	asWriter := []string{"exec", "-e", "PGOPTIONS=-c statement_timeout=15000", shopDB,
		"psql", "-U", "forge_writer", "-d", "app", "-X", "-v", "ON_ERROR_STOP=1", "--csv", "-c", update}
	if runs := psqlRuns(d); !write.OK || len(runs) != 2 || !slices.Equal(runs[0], setup) || !slices.Equal(runs[1], asWriter) {
		t.Errorf("write = %+v, psql ran\n%q\nwant\n%q", write, runs, asWriter)
	}
}

func TestTheRolesAreSetUpBeforeEveryQuery(t *testing.T) {
	d := sqlDocker()
	r := runnerFor(t.TempDir(), d)
	for range 2 {
		mustRun(t, r, sqlJob("select 1", false), "", nil)
	}
	var users []string
	for _, c := range psqlRuns(d) {
		users = append(users, argAfter(c, "-U"))
	}
	if want := []string{"app", "forge_reader", "app", "forge_reader"}; !slices.Equal(users, want) {
		t.Errorf("psql ran as %q, want %q", users, want)
	}
}

// refusedSQL checks that a query is refused with this text and never reaches docker.
func refusedSQL(t *testing.T, query string, write bool, want string) {
	t.Helper()
	result, d := runSQL(t, query, write)
	if result.OK || result.LogTail != want || result.Error != "the query failed" {
		t.Errorf("%q (write %v) = %+v, want %q", query, write, result, want)
	}
	if runs := d.callsOf("exec"); len(runs) != 0 {
		t.Errorf("%q (write %v): docker ran %q", query, write, runs)
	}
}

func TestPsqlMetaCommandsAreRefused(t *testing.T) {
	for _, query := range []string{
		`\! id`, `\copy t to program 'id'`, `  \o |sh`, `\`,
		"\t\n\v\f\r" + `\! id`, "\u00a0" + `\! id`, "\u0085" + `\! id`, "\u1680" + `\! id`, "\u2003" + `\! id`,
		"\u2028" + `\copy t to program 'id'`, "\u2029" + `\! id`, "\u202f" + `\! id`, "\u3000" + `\o |sh`,
		"\x1c" + `\! id`, "\x1d\x1e\x1f " + `\! id`, // white space to Python, not to Go's unicode.IsSpace
	} {
		refusedSQL(t, query, false, noMeta)
		refusedSQL(t, query, true, noMeta)
	}
}

func TestAReadIsOneReadingStatement(t *testing.T) {
	for _, query := range []string{
		"SET TRANSACTION READ WRITE; insert into orders values (1)",
		"BEGIN READ WRITE; delete from orders; COMMIT",
		"select 1; set default_transaction_read_only = off",
		"DO $$ BEGIN PERFORM 1; END $$",
		"select ';'", "select 1; ;", ";select 1", "select 1 -- a; b",
	} {
		refusedSQL(t, query, false, oneAtATime)
	}
	for _, query := range []string{
		"COPY (select 1) TO PROGRAM 'id'",
		"DO $$ BEGIN NULL END $$",
		"set role app",
		"commit",
		"analyze", "vacuum", "selects 1", "select(1)", "select*from orders",
		"-- select\ndelete from orders", "/* select */ insert into orders values (1)", "(delete from orders)",
		"-- only a comment", "/* open select 1", "-- x\rselect 1", "   ", "\u00a0\u2028", "();",
		"-- c\n" + `\! id`, "/* c */ " + `\! id`, "(" + `\! id)`,
		"\ufeffselect 1", "\u200bselect 1", "\u200b" + `\! id`,
		"W\u0130TH x as (select 1) select 1", "\u017felect 1", // letters that only look like, or fold to, a reading word
	} {
		refusedSQL(t, query, false, onlyReads)
	}
}

func TestOrdinaryReadsStillRun(t *testing.T) {
	for _, query := range []string{
		"select count(*) from orders;",
		"WITH paid AS (select * from orders where paid) select count(*) from paid",
		"-- what sold\nselect sku from orders",
		"/* newest */ (select * from orders order by id desc limit 5)",
		"explain select * from orders",
		"table orders",
		"show server_version",
		"values (1)", "SeLeCt 1", "((select 1))", "select 1;;", "select 1 ; \n", "select 1;\u2028",
		"\u00a0select 1", "\u2028select 1\u2029", "\x1cselect 1", "select\u00a01",
		"--\nselect 1", "/**/select 1", "-- a\n-- b\n/* c\nd */ ( /* e */ select 1)", "\u2003--\u2003x\nselect 1", "/* a */\u00a0select 1",
	} {
		result, d := runSQL(t, query, false)
		runs := psqlRuns(d)
		if !result.OK || len(runs) != 2 || argAfter(runs[1], "-U") != "forge_reader" || runs[1][len(runs[1])-1] != query {
			t.Errorf("%q = %+v, psql ran %q; want it run as it is by forge_reader", query, result, runs)
		}
	}
}

func TestAWriteMayBeSeveralStatements(t *testing.T) {
	query := "update orders set paid = true; delete from carts"
	result, d := runSQL(t, query, true)
	if runs := psqlRuns(d); !result.OK || len(runs) != 2 || runs[1][len(runs[1])-1] != query {
		t.Errorf("result = %+v, psql ran %q", result, runs)
	}
}

func TestSQLNeedsARunningDatabase(t *testing.T) {
	gone := newDockerStandIn()
	stopped := sqlDocker()
	stopped.containers[shopDB].running = false
	for name, d := range map[string]*dockerStandIn{"no database": gone, "a stopped database": stopped} {
		result := mustRun(t, runnerFor(t.TempDir(), d), sqlJob("select 1", false), "", nil)
		if result.OK || result.LogTail != "the app has no running database in this environment" || result.Error != "the query failed" {
			t.Errorf("%s: result = %+v", name, result)
		}
		if len(d.callsOf("exec")) != 0 || len(d.callsOf("start")) != 0 {
			t.Errorf("%s: docker ran %q", name, d.callsOf(""))
		}
	}
}

func TestAFailedSetUpOrQuerySaysSo(t *testing.T) {
	long := strings.Repeat("ü", 600) + "END"
	for _, tc := range []struct {
		name, want string
		prepare    func(d *dockerStandIn)
		runs       int
	}{
		{"the set-up fails", "the agent's database roles could not be set up: " + strings.Repeat("ü", 497) + "END",
			func(d *dockerStandIn) { d.hook = answers(reply{psqlSetup, res(3, "", long)}) }, 1},
		{"the set-up takes too long", "the agent's database roles could not be set up: docker exec took longer than 60s",
			func(d *dockerStandIn) { d.overtime = psqlSetup; d.hook = nil }, 1},
		{"the query fails", "id\n1\nERROR:  permission denied for table orders",
			func(d *dockerStandIn) {
				d.hook = answers(reply{psqlSetup, res(0, "", "")}, reply{psqlQuery, res(1, "id\n1\n", "ERROR:  permission denied for table orders\n")})
			}, 2},
		{"the query takes too long", "docker exec took longer than 30s",
			func(d *dockerStandIn) { d.overtime = psqlQuery; d.hook = nil }, 2},
	} {
		d := sqlDocker()
		tc.prepare(d)
		result := mustRun(t, runnerFor(t.TempDir(), d), sqlJob("select 1", false), "", nil)
		if result.OK || result.LogTail != tc.want || result.Error != "the query failed" || result.Hint != "" {
			t.Errorf("%s: result = %+v, want %q", tc.name, result, tc.want)
		}
		if runs := psqlRuns(d); len(runs) != tc.runs {
			t.Errorf("%s: %d psql runs, want %d", tc.name, len(runs), tc.runs)
		}
	}
}

func TestAnAnswerIsCutAfterItsFirst19000Characters(t *testing.T) {
	// Longer than the 64 KiB DockerCLI keeps of a command's end: the beginning, with the column names, counts.
	var rows strings.Builder
	rows.WriteString("id,name\n")
	for i := range 9000 {
		fmt.Fprintf(&rows, "%d,größe\n", i)
	}
	d := sqlDocker()
	d.hook = answers(reply{psqlSetup, res(0, "", "")}, reply{psqlQuery, res(0, rows.String(), "NOTICE: after\n")})
	result := mustRun(t, runnerFor(t.TempDir(), d), sqlJob("select * from t", false), "", nil)
	if want := string([]rune(rows.String())[:19_000]); !result.OK || result.LogTail != want {
		t.Errorf("ok %v, %d characters starting %.20q; want the first 19000 of the answer", result.OK, len([]rune(result.LogTail)), result.LogTail)
	}
	if err := result.Validate(); err != nil {
		t.Errorf("the server would refuse the result: %v", err)
	}
	d.hook = answers(reply{psqlSetup, res(0, "", "")}, reply{psqlQuery, res(0, "id\n1\n\n", "NOTICE: after \n")})
	if result := mustRun(t, runnerFor(t.TempDir(), d), sqlJob("select 1", false), "", nil); result.LogTail != "id\n1\nNOTICE: after" {
		t.Errorf("answer and notices = %q", result.LogTail)
	}
}

func TestAQueryHasItsOwnTimeLimit(t *testing.T) {
	for _, write := range []bool{false, true} {
		d := sqlDocker()
		job := sqlJob("select 1", write)
		job.SQL.TimeoutS = 120
		mustRun(t, runnerFor(t.TempDir(), d), job, "", nil)
		if setup, query := d.limitOf(psqlSetup), d.limitOf(psqlQuery); setup != 60 || query != 135 {
			t.Errorf("write %v: set-up %d s, query %d s; want 60 and 135", write, setup, query)
		}
		if runs := psqlRuns(d); len(runs) != 2 || !strings.HasPrefix(argAfter(runs[1], "-e"), "PGOPTIONS=-c statement_timeout=120000") {
			t.Errorf("write %v: psql ran %q", write, runs)
		}
	}
}

func TestACancelledQueryEnds(t *testing.T) {
	for what, at := range map[string]func([]string) bool{"during the set-up": psqlSetup, "during the query": psqlQuery} {
		dir := t.TempDir()
		d := sqlDocker()
		d.hook = nil
		cutOff(t, what, runnerFor(dir, d), d, dir, at, sqlJob("select pg_sleep(60)", false), "", map[string]string{})
		if !d.running(shopDB) {
			t.Errorf("%s: the app's database was stopped", what)
		}
	}
}
