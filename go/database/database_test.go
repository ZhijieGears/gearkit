package database_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	gearkit "github.com/ZhijieGears/gearkit/go"
	"github.com/ZhijieGears/gearkit/go/database"
	"github.com/ZhijieGears/gearkit/go/database/dbtest"
	"github.com/ZhijieGears/gearkit/go/datapack"
)

func files(named map[string]string) fstest.MapFS {
	fs := fstest.MapFS{}
	for name, body := range named {
		fs["migrations/"+name] = &fstest.MapFile{Data: []byte("-- +goose Up\n" + body)}
	}
	return fs
}

var first = map[string]string{"00001_first.sql": `
CREATE EXTENSION IF NOT EXISTS vector SCHEMA public;
CREATE TABLE doc (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, words text NOT NULL, at vector(2));
CREATE SEQUENCE turn;`}

func exec1(t *testing.T, url, q string) error {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), q)
	return err
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()
	p, err := database.Open(t.Context(), url, "demo-gear")
	must(t, err)
	t.Cleanup(p.Close)
	return p
}

func state(err error) string {
	if e, ok := errors.AsType[*pgconn.PgError](err); ok {
		return e.Code
	}
	return ""
}

func TestTheGearUsesItsOwnSchemaAndNothingElse(t *testing.T) {
	t.Parallel()
	db := dbtest.New(t, "demo-gear", files(first))
	must(t, exec1(t, db.OwnerURL, "CREATE SCHEMA people; CREATE TABLE people.person (id int)"))
	p := open(t, db.URL)
	for _, q := range []string{
		"INSERT INTO doc (words, at) VALUES ('a', '[1,2]')",
		"UPDATE gear_demo_gear.doc SET words = 'b' WHERE at <-> '[1,2]' < 1",
		"SELECT nextval('turn')",
		"DELETE FROM doc",
	} {
		if _, err := p.Exec(t.Context(), q); err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		"SELECT * FROM people.person", "SELECT * FROM migrations.gear_demo_gear", "CREATE TABLE more (id int)",
		"CREATE TABLE public.more (id int)", "DROP TABLE doc", "CREATE SCHEMA other",
	} {
		if _, err := p.Exec(t.Context(), q); state(err) != "42501" {
			t.Errorf("%s: %v, want insufficient_privilege", q, err)
		}
	}
	var statement, lock, idle string
	must(t, p.QueryRow(t.Context(), "SELECT current_setting('statement_timeout'), current_setting('lock_timeout'), current_setting('idle_in_transaction_session_timeout')").Scan(&statement, &lock, &idle))
	if statement != "30s" || lock != "10s" || idle != "1min" {
		t.Errorf("timeouts %s %s %s", statement, lock, idle)
	}
}

func TestMigrateRunsWhatIsNew(t *testing.T) {
	t.Parallel()
	db := dbtest.New(t, "other", files(map[string]string{"00001_other.sql": "CREATE TABLE other (id int);"}))
	must(t, exec1(t, db.OwnerURL, "CREATE TABLE migrations.operations (version_id int); CREATE ROLE "+pgx.Identifier{role(t)}.Sanitize()))
	t.Cleanup(func() { dropRole(t, db.OwnerURL, role(t)) })
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = database.Migrate(t.Context(), db.OwnerURL, "demo-gear", role(t), files(first)) })
	}
	wg.Wait()
	must(t, errors.Join(errs...))
	more := map[string]string{
		"00001_first.sql": first["00001_first.sql"],
		"00002_more.sql":  "SET lock_timeout = '3h';\nSET search_path = people;\nCREATE TABLE gear_demo_gear.more (id int);",
		"00003_index.sql": "-- +goose NO TRANSACTION\nDROP INDEX CONCURRENTLY IF EXISTS words;\nCREATE INDEX CONCURRENTLY words ON doc (words);",
		"00004_seen.sql":  "CREATE TABLE seen AS SELECT current_setting('lock_timeout') AS lock;",
	}
	must(t, database.Migrate(t.Context(), db.OwnerURL, "demo-gear", role(t), files(more)))
	must(t, database.Migrate(t.Context(), db.OwnerURL, "demo-gear", role(t), files(more)))
	p := open(t, db.OwnerURL)
	var ran int
	var lock string
	must(t, p.QueryRow(t.Context(), "SELECT (SELECT max(version_id) FROM migrations.gear_demo_gear), (SELECT lock FROM seen)").Scan(&ran, &lock))
	if ran != 4 || lock != "10s" {
		t.Errorf("at file %d, with lock_timeout %s from the file before", ran, lock)
	}
	var reads, later bool
	must(t, exec1(t, db.OwnerURL, "CREATE TABLE gear_demo_gear.later (id int)"))
	must(t, p.QueryRow(t.Context(), "SELECT has_table_privilege($1, 'more', 'SELECT, INSERT'), has_table_privilege($1, 'later', 'UPDATE')", role(t)).Scan(&reads, &later))
	if !reads || !later {
		t.Errorf("the role reads what a later file made: %v, what comes afterwards: %v", reads, later)
	}
}

func role(t *testing.T) string { return strings.ToLower(t.Name()) }

func dropRole(t *testing.T, url, role string) {
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = conn.Close(context.Background()) }()
	name := pgx.Identifier{role}.Sanitize()
	if _, err := conn.Exec(context.Background(), "DROP OWNED BY "+name+" CASCADE; DROP ROLE "+name); err != nil {
		t.Error(err)
	}
}

func TestMigrateAsAnOwnerWhoMayNotCreateSchemas(t *testing.T) {
	t.Parallel()
	db := dbtest.New(t, "other", files(map[string]string{"00001_other.sql": "CREATE TABLE other (id int);"}))
	name := pgx.Identifier{role(t)}.Sanitize()
	must(t, exec1(t, db.OwnerURL, "CREATE ROLE "+name+" LOGIN PASSWORD 'gear'; GRANT ALL ON SCHEMA migrations TO "+name+"; CREATE SCHEMA gear_demo_gear AUTHORIZATION "+name+"; CREATE EXTENSION IF NOT EXISTS vector SCHEMA public"))
	t.Cleanup(func() { dropRole(t, db.OwnerURL, role(t)) })
	u, err := url.Parse(db.OwnerURL)
	must(t, err)
	u.User = url.UserPassword(role(t), "gear")
	must(t, database.Migrate(t.Context(), u.String(), "demo-gear", role(t), files(first)))
	p := open(t, u.String())
	if _, err := p.Exec(t.Context(), "INSERT INTO doc (words) VALUES ('a')"); err != nil {
		t.Error(err)
	}
}

func TestAMigrationThatCannotHaveItsLockGivesUp(t *testing.T) {
	t.Parallel()
	db := dbtest.New(t, "demo-gear", files(first))
	holder, err := pgx.Connect(t.Context(), db.OwnerURL)
	must(t, err)
	defer func() { _ = holder.Close(context.Background()) }()
	_, err = holder.Exec(t.Context(), "BEGIN; LOCK TABLE gear_demo_gear.doc")
	must(t, err)
	next := map[string]string{"00001_first.sql": first["00001_first.sql"], "00002_more.sql": "ALTER TABLE doc ADD COLUMN more text;"}
	start := time.Now()
	if err := database.Migrate(t.Context(), db.OwnerURL, "demo-gear", "", files(next)); state(err) != "55P03" {
		t.Errorf("%v after %s, want lock_not_available", err, time.Since(start))
	}
	_, err = holder.Exec(t.Context(), "ROLLBACK")
	must(t, err)
	must(t, database.Migrate(t.Context(), db.OwnerURL, "demo-gear", "", files(next)))
}

type cut struct {
	url string
	ln  net.Listener
	mu  sync.Mutex
	all []net.Conn
}

func through(t *testing.T, to string) *cut {
	t.Helper()
	u, err := url.Parse(to)
	must(t, err)
	server := u.Host
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	u.Host = ln.Addr().String()
	c := &cut{url: u.String(), ln: ln}
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", server)
			if err != nil {
				_ = in.Close()
				continue
			}
			c.mu.Lock()
			c.all = append(c.all, in, out)
			c.mu.Unlock()
			go func() { _, _ = io.Copy(out, in) }()
			go func() { _, _ = io.Copy(in, out) }()
		}
	}()
	t.Cleanup(c.close)
	return c
}

func (c *cut) close() {
	_ = c.ln.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range c.all {
		_ = n.Close()
	}
}

func TestProblems(t *testing.T) {
	t.Parallel()
	db := dbtest.New(t, "demo-gear", files(first))
	problem := func(name string, ctx context.Context, err error, code string, status int, retryable bool) {
		t.Helper()
		p := gearkit.ProblemFor(ctx, err)
		if p.Code != code || p.Status != status || p.Retryable != retryable || strings.Contains(p.Detail, "postgres") {
			t.Errorf("%s: %+v for %v", name, p, err)
		}
	}
	ctx := t.Context()
	_, err := database.Open(ctx, "", "demo-gear")
	problem("nothing configured", ctx, err, gearkit.CodeDatabaseMissing, http.StatusServiceUnavailable, false)
	for _, gone := range []string{"postgres://u:secret@127.0.0.1:1/x", "postgres://u:secret@no-such-host.invalid/x"} {
		_, err = database.Open(ctx, gone, "demo-gear")
		problem(gone, ctx, err, gearkit.CodeDatabaseBusy, http.StatusServiceUnavailable, true)
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("the password is in %v", err)
		}
	}
	u, err := url.Parse(db.URL)
	must(t, err)
	u.User = url.UserPassword(u.User.Username(), "secret")
	_, err = database.Open(ctx, u.String(), "demo-gear")
	problem("wrong password", ctx, err, gearkit.CodeInternal, http.StatusInternalServerError, false)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := database.Open(ctx, "postgres://u:secret@host:port/x", "demo-gear"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("not a URL: %v", err)
	}

	way := through(t, db.URL)
	p := open(t, way.url)
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = p.Exec(short, "SELECT pg_sleep(20)")
	problem("out of budget", short, err, gearkit.CodeTimeout, http.StatusGatewayTimeout, true)
	_, err = p.Exec(ctx, "SET statement_timeout = 20; SELECT pg_sleep(20)")
	problem("too slow", ctx, err, gearkit.CodeTimeout, http.StatusGatewayTimeout, true)
	_, err = p.Exec(ctx, "SELECT pg_terminate_backend(pg_backend_pid())")
	problem("shut down", ctx, err, gearkit.CodeDatabaseBusy, http.StatusServiceUnavailable, true)
	_, err = p.Exec(ctx, "SELECT 1/0")
	problem("a wrong statement", ctx, err, gearkit.CodeInternal, http.StatusInternalServerError, false)
	broken := make(chan error, 2)
	go func() { _, err := p.Exec(ctx, "SELECT pg_sleep(20)"); broken <- err }()
	go func() { _, err := p.Exec(ctx, "SELECT pg_sleep($1)", 20); broken <- err }()
	time.Sleep(300 * time.Millisecond)
	way.close()
	for range cap(broken) {
		problem("broken off", ctx, <-broken, gearkit.CodeDatabaseBusy, http.StatusServiceUnavailable, true)
	}
	_, err = p.Exec(ctx, "SELECT 1")
	problem("still gone", ctx, err, gearkit.CodeDatabaseBusy, http.StatusServiceUnavailable, true)
}

func TestWhatServeAsksFor(t *testing.T) {
	t.Parallel()
	db := dbtest.New(t, "other", files(map[string]string{"00001_other.sql": "CREATE TABLE other (id int);"}))
	d := database.For(files(first))
	m := datapack.Database{Postgres: 16}
	must(t, d.Prepare(t.Context(), "demo-gear", m, db.OwnerURL, db.URL))
	if _, err := open(t, db.URL).Exec(t.Context(), "INSERT INTO doc (words) VALUES ('a')"); err != nil {
		t.Error(err)
	}
	m.Postgres = 99
	if err := d.Prepare(t.Context(), "demo-gear", m, db.OwnerURL, db.URL); err == nil || !strings.Contains(err.Error(), "99") {
		t.Errorf("on an older server than the manifest says: %v", err)
	}
	must(t, d.Check(t.Context(), db.URL))
	if err := d.Check(t.Context(), "postgres://u:secret@127.0.0.1:1/x"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("check without a server: %v", err)
	}
}

func TestGearsWithoutStoredDataLinkNoDriver(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/ZhijieGears/gearkit/go", "github.com/ZhijieGears/gearkit/go/datapack").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, lib := range []string{"jackc/", "pressly/"} {
		if strings.Contains(string(out), lib) {
			t.Errorf("gearkit imports %s", lib)
		}
	}
}
