package hostworker

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The agent's SQL on its app's own database is hostile input (SEC-W6).
//
// `app`, the role the app itself uses, is the database's superuser (the official image makes POSTGRES_USER
// one), and a superuser can leave any read-only setting and run programs in the database container (`COPY … TO
// PROGRAM`). So the agent's SQL never runs as `app`: reads run as forge_reader (SELECT on everything) in
// read-only transactions, writes as forge_writer (rows only; schema changes belong in the app's migrations).
// Neither is a superuser or has a password; the worker sets both up again before every query, so whatever
// changed them since is undone. psql runs a `-c` that starts with a backslash as one of its own commands (`\!`
// is a shell), so such queries are refused; and a read is one statement that reads, so a mistake never gets as
// far as the database's own refusal.
const (
	sqlReader = "forge_reader"
	sqlWriter = "forge_writer"
)

const (
	setupWait   = 60 * time.Second
	queryGrace  = 15 * time.Second // beyond the statement's own limit, for psql to say that it ran out
	answerChars = 19_000           // characters of an answer kept (a result's log_tail holds 20 000)
)

// setupSQL sets up both roles, run as `app` before every query. It can run again and again; each role gets
// exactly its attributes and its one or two grants.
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

// sql runs the agent's query. What it printed, or why it was not run, is the result's log.
func (r *HostRunner) sql(ctx context.Context, job host.HostJob) (host.JobResult, error) {
	ok, text, err := r.runSQL(ctx, dbContainer(job.App, job.Environment), *job.SQL)
	if err != nil {
		return host.JobResult{}, err
	}
	result := host.JobResult{OK: ok, LogTail: text}
	if !ok {
		result.Error = "the query failed"
	}
	return result, nil
}

// runSQL runs a query on the database container called name (psql, CSV): whether it worked, and what it
// printed.
func (r *HostRunner) runSQL(ctx context.Context, name string, query host.SqlQuery) (bool, string, error) {
	if refused := sqlRefusal(query.Query, query.Write); refused != "" {
		return false, refused, nil
	}
	state, err := r.docker(ctx, "container", "inspect", "-f", "{{.State.Running}}", name)
	if err != nil {
		return false, "", err
	}
	if state.Code != 0 || strings.TrimSpace(state.Out) != "true" {
		return false, "the app has no running database in this environment", nil
	}
	ready, err := dockerFor(ctx, r.Docker, setupWait, "exec", "-e", "PGOPTIONS=-c client_min_messages=warning", name,
		"psql", "-U", "app", "-d", "app", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-c", setupSQL)
	if err != nil {
		return false, "", err
	}
	if ready.Code != 0 {
		return false, "the agent's database roles could not be set up: " + lastRunes(ready.Tail(), 500), nil
	}
	role, options := sqlWriter, "-c statement_timeout="+strconv.Itoa(query.TimeoutS*1000)
	if !query.Write {
		role, options = sqlReader, options+" -c default_transaction_read_only=on"
	}
	var rows headBuffer
	wait := time.Duration(query.TimeoutS)*time.Second + queryGrace
	done, err := dockerOutFor(ctx, r.Docker, wait, &rows, "exec", "-e", "PGOPTIONS="+options, name,
		"psql", "-U", role, "-d", "app", "-X", "-v", "ON_ERROR_STOP=1", "--csv", "-c", query.Query)
	if err != nil {
		return false, "", err
	}
	if done.Code == 124 {
		return false, done.Err, nil // the time limit, not half of an answer that may push it out of the log
	}
	return done.Code == 0, rows.answer(done.Err), nil
}

// headBuffer keeps the beginning of what psql prints, enough for answerChars characters of up to four bytes:
// an answer's first rows, below the columns' names, say more than its last ones.
type headBuffer struct {
	buf []byte
	cut bool // more came than was kept
}

// Write keeps what still fits and takes the rest without a word, so psql can finish.
func (h *headBuffer) Write(p []byte) (int, error) {
	room := 4*answerChars - len(h.buf)
	h.buf = append(h.buf, p[:min(room, len(p))]...)
	h.cut = h.cut || len(p) > room
	return len(p), nil
}

// answer is the kept rows, then what psql said besides; the first answerChars characters of that.
func (h *headBuffer) answer(notices string) string {
	text := strings.ToValidUTF8(string(h.buf), "\uFFFD")
	if !h.cut {
		text = strings.TrimRightFunc(text, pySpace)
		notices = strings.TrimRightFunc(notices, pySpace)
		if text != "" && notices != "" {
			text += "\n"
		}
		text += notices
	}
	if runes := []rune(text); len(runes) > answerChars {
		return string(runes[:answerChars])
	}
	return text
}

// sqlRefusal is why the agent's query is not run ("" when it is).
func sqlRefusal(query string, write bool) string {
	if strings.HasPrefix(strings.TrimLeftFunc(query, pySpace), `\`) {
		return "psql's own commands (a leading backslash) are not run; send SQL"
	}
	if write {
		return ""
	}
	body := strings.TrimRight(strings.TrimFunc(query, pySpace), ";")
	if strings.Contains(strings.TrimRightFunc(body, pySpace), ";") {
		return "a read is one statement (no ';' before its end); send one query at a time"
	}
	if !readingWord(firstWord(body)) {
		return "a read starts with SELECT, WITH, TABLE, VALUES, EXPLAIN or SHOW; writes need write"
	}
	return ""
}

// firstWord is a statement's first word, up to white space, after leading blanks, comments and parentheses.
func firstWord(body string) string {
	for {
		body = strings.TrimLeftFunc(body, func(c rune) bool { return c == '(' || pySpace(c) })
		switch {
		case strings.HasPrefix(body, "--"):
			_, body, _ = strings.Cut(body, "\n")
		case strings.HasPrefix(body, "/*") && strings.Contains(body[2:], "*/"):
			_, body, _ = strings.Cut(body[2:], "*/")
		default:
			if end := strings.IndexFunc(body, pySpace); end >= 0 {
				return body[:end]
			}
			return body
		}
	}
}

// readingWord says whether a statement that starts with word only reads. Only ASCII letters are folded:
// strings.ToLower makes an i of İ and strings.EqualFold takes ſ for s, PostgreSQL does neither.
func readingWord(word string) bool {
	lower := []byte(word)
	for i, c := range lower {
		if 'A' <= c && c <= 'Z' {
			lower[i] = c + 'a' - 'A'
		}
	}
	return slices.Contains([]string{"select", "with", "table", "values", "explain", "show"}, string(lower))
}

// pySpace is Python's str.isspace, which also counts U+001C to U+001F.
func pySpace(c rune) bool {
	return unicode.IsSpace(c) || (0x1c <= c && c <= 0x1f)
}
