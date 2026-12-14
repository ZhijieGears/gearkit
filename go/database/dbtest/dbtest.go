// Package dbtest gives tests and benches a database of their own, as a Gear finds it when it runs (launchpad
// gears/README.md section 2.2).
package dbtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZhijieGears/gearkit/go/database"
)

// DB is one migrated database. URL is what Config.Database holds, a role that may use the Gear's schema and nothing
// else (launchpad gears/README.md section 2.2); OwnerURL is the server's administrator in the same database.
type DB struct{ URL, OwnerURL string }

func New(t testing.TB, gear string, migrations fs.FS) DB {
	t.Helper()
	db, drop, err := Create(t.Context(), gear, migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := drop(); err != nil {
			t.Error(err)
		}
	})
	return db
}

const (
	password = "gear"
	// The advisory lock of who makes or removes templates; who copies one shares it (PostgreSQL 18, section 13.3.5).
	templates = 7_202_612_15
	unused    = 24 * time.Hour
)

// Create is New for programs that are no tests. The migrations run once for all that have the same, and each call
// copies what they made, about 40 ms on PostgreSQL 18. What a program killed before drop leaves behind goes when a template
// is next made, a day later.
func Create(ctx context.Context, gear string, migrations fs.FS) (db DB, drop func() error, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("dbtest: %w", err)
		}
	}()
	server, err := serverURL(ctx)
	if err != nil {
		return DB{}, nil, err
	}
	admin, err := pgx.Connect(ctx, server.String())
	if err != nil {
		return DB{}, nil, err
	}
	defer func() { err = errors.Join(err, admin.Close(context.WithoutCancel(ctx))) }()
	key, err := content(gear, migrations)
	if err != nil {
		return DB{}, nil, err
	}
	role := "gear_test_" + strings.TrimPrefix(database.Schema(gear), "gear_")
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock_shared($1)", templates); err != nil {
		return DB{}, nil, err
	}
	template, err := find(ctx, admin, key)
	if err == nil && template == "" {
		if _, err := admin.Exec(ctx, "SELECT pg_advisory_unlock_shared($1)", templates); err != nil {
			return DB{}, nil, err
		}
		if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", templates); err != nil {
			return DB{}, nil, err
		}
		template, err = find(ctx, admin, key)
		if err == nil && template == "" {
			template, err = makeTemplate(ctx, admin, server, key, gear, role, migrations)
		}
	}
	if err != nil {
		return DB{}, nil, err
	}
	name := named("copy")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+template); err != nil {
		return DB{}, nil, err
	}
	own := on(server, name)
	app := own
	app.User = url.UserPassword(role, password)
	return DB{URL: app.String(), OwnerURL: own.String()}, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		admin, err := pgx.Connect(ctx, server.String())
		if err != nil {
			return err
		}
		_, err = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		return errors.Join(err, admin.Close(ctx))
	}, nil
}

func on(server url.URL, database string) url.URL {
	server.Path = "/" + database
	return server
}

func named(what string) string {
	return fmt.Sprintf("gear_test_%d_%s_%s", time.Now().Unix(), what, strings.ToLower(rand.Text()[:12]))
}

func content(gear string, migrations fs.FS) (string, error) {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\n", gear)
	for _, f := range files {
		b, err := fs.ReadFile(migrations, f)
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(h, "%s %d\n%s", f, len(b), b)
	}
	return "template_" + hex.EncodeToString(h.Sum(nil)[:8]), nil
}

func find(ctx context.Context, admin *pgx.Conn, key string) (string, error) {
	var name string
	err := admin.QueryRow(ctx, `SELECT datname FROM pg_database WHERE datname ~ ('^gear_test_\d+_' || $1 || '$')`, key).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

func makeTemplate(ctx context.Context, admin *pgx.Conn, server url.URL, key, gear, role string, migrations fs.FS) (string, error) {
	if err := sweep(ctx, admin); err != nil {
		return "", err
	}
	var there bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&there); err != nil {
		return "", err
	}
	if !there {
		if _, err := admin.Exec(ctx, "CREATE ROLE "+role+" LOGIN PASSWORD '"+password+"'"); err != nil {
			return "", err
		}
	}
	half := named("half")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+half); err != nil {
		return "", err
	}
	dsn := on(server, half)
	if err := database.Migrate(ctx, dsn.String(), gear, role, migrations); err != nil {
		_, dropErr := admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE "+half+" WITH (FORCE)")
		return "", errors.Join(err, dropErr)
	}
	name := fmt.Sprintf("gear_test_%d_%s", time.Now().Unix(), key)
	_, err := admin.Exec(ctx, "ALTER DATABASE "+half+" RENAME TO "+name)
	return name, err
}

func sweep(ctx context.Context, admin *pgx.Conn) error {
	rows, err := admin.Query(ctx, `SELECT datname FROM pg_database d
		WHERE datname ~ '^gear_test_\d+_' AND split_part(datname, '_', 3)::bigint < $1
		AND NOT EXISTS (SELECT 1 FROM pg_stat_activity a WHERE a.datid = d.oid)`, time.Now().Add(-unused).Unix())
	if err != nil {
		return err
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range old {
		if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			return err
		}
	}
	return nil
}

// Images of https://hub.docker.com/r/pgvector/pgvector, by PostgreSQL major version.
func image(major string) (string, error) {
	switch major {
	case "16":
		return "pgvector/pgvector:1.0.0-pg16@sha256:e6d8e5e37ceb25639628e11ca011b90ff6f2b7beb9c2698b2575f3b0038a4c30", nil
	case "17":
		return "pgvector/pgvector:1.0.0-pg17@sha256:5b07d56d9dff59b4dcfa6bb385f1870c9c4a2f30389bab4444e8d361e0739061", nil
	case "", "18":
		return "pgvector/pgvector:1.0.0-pg18@sha256:63e9cea029fb69c2afb405eadc3e39e40d0619028d7745d203c04fd3352d3f2d", nil
	}
	return "", fmt.Errorf("GEAR_TEST_POSTGRES is %q: want 16, 17 or 18", major)
}

func serverURL(ctx context.Context) (url.URL, error) {
	if given := os.Getenv("GEAR_TEST_DATABASE_URL"); given != "" {
		u, err := url.Parse(given)
		if err != nil || u.Scheme == "" {
			return url.URL{}, errors.New("GEAR_TEST_DATABASE_URL is not a URL: want postgres://administrator:password@host:port/postgres")
		}
		return *u, nil
	}
	img, err := image(os.Getenv("GEAR_TEST_POSTGRES"))
	if err != nil {
		return url.URL{}, err
	}
	// Nothing here outlives a crash of the server, so it need not wait for the disk
	// (https://www.postgresql.org/docs/18/non-durability.html); parallel index builds share memory through /dev/shm,
	// which docker keeps at 64 MB by default.
	args := []string{
		"--memory", "1g", "--shm-size", "256m", "--publish", "127.0.0.1::5432", "--env", "POSTGRES_PASSWORD=" + password, img,
		"-c", "fsync=off", "-c", "synchronous_commit=off", "-c", "full_page_writes=off", "-c", "max_connections=300",
	}
	sum := sha256.Sum256([]byte(strings.Join(args, " ")))
	name := "gear-test-" + hex.EncodeToString(sum[:6])
	port, err := running(ctx, name, args)
	if err != nil {
		return url.URL{}, fmt.Errorf("no GEAR_TEST_DATABASE_URL, and the container %s does not run: %w", name, err)
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword("postgres", password), Host: "127.0.0.1:" + port, Path: "/postgres"}
	return u, answering(ctx, u)
}

func running(ctx context.Context, name string, args []string) (string, error) {
	if port, err := published(ctx, name); err == nil {
		return port, nil
	}
	_, started := docker(ctx, "start", name)
	if started != nil {
		_, started = docker(ctx, append([]string{"run", "--detach", "--name", name}, args...)...)
	}
	for wait := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		port, err := published(ctx, name)
		if err == nil {
			return port, nil
		}
		if started != nil && !strings.Contains(started.Error(), "already in use") || time.Now().After(wait) {
			return "", errors.Join(started, err)
		}
	}
}

func published(ctx context.Context, name string) (string, error) {
	out, err := docker(ctx, "port", name, "5432/tcp")
	if err != nil {
		return "", err
	}
	_, port, ok := strings.Cut(strings.TrimSpace(out), ":")
	if !ok {
		return "", fmt.Errorf("docker port %s: %q", name, out)
	}
	return port, nil
}

func docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // the arguments are this package's own
	out, err := cmd.Output()
	if e, ok := errors.AsType[*exec.ExitError](err); ok {
		return "", fmt.Errorf("docker %s: %s", args[0], strings.TrimSpace(string(e.Stderr)))
	}
	return string(out), err
}

func answering(ctx context.Context, u url.URL) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		conn, err := pgx.Connect(ctx, u.String())
		if err == nil {
			return conn.Close(ctx)
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(100 * time.Millisecond):
		}
	}
}
