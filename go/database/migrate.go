package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	gearkit "github.com/ZhijieGears/gearkit/go"
	"github.com/ZhijieGears/gearkit/go/datapack"
)

// turn is the advisory lock launchpad's own migrations take as well: whatever changes this database waits for the
// others (launchpad gears/README.md section 2.2).
const turn = 7_202_612_14

// Migrate runs the files of migrations/ that have not run yet, as the owner of the Gear's tables, and lets role, the
// one the Gear runs as, read and write the schema: nothing more, and nothing at all to do if role is the owner
// itself or empty. Each file gets a connection of its own, so what one sets does not reach the next, and gives up
// waiting for a lock after 10 s unless it says otherwise.
func Migrate(ctx context.Context, url, gear, role string, files fs.FS) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("migrate %s: %w", gear, err)
		}
	}()
	if url == "" {
		return gearkit.ErrDatabaseMissing
	}
	files, err = fs.Sub(files, "migrations")
	if err != nil {
		return err
	}
	c, err := pgx.ParseConfig(url)
	if err != nil {
		return err
	}
	prepare(c, gear)
	c.RuntimeParams["lock_timeout"] = lockTimeout
	db := stdlib.OpenDB(*c)
	db.SetMaxIdleConns(0)
	defer func() { err = errors.Join(err, db.Close()) }()

	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, err := conn.ExecContext(ctx, "SET lock_timeout = 0"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", turn); err != nil {
		return err
	}
	for _, schema := range []string{"migrations", Schema(gear)} {
		if err := ensureSchema(ctx, conn, schema); err != nil {
			return err
		}
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, files, goose.WithTableName("migrations."+Schema(gear)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	for {
		r, err := p.UpByOne(ctx)
		if errors.Is(err, goose.ErrNoNextVersion) {
			break
		}
		if err != nil {
			return err
		}
		slog.InfoContext(ctx, "migrated", "schema", Schema(gear), "file", r.Source.Path, "duration_ms", r.Duration.Milliseconds())
	}
	if role == "" || role == c.User {
		return nil
	}
	return grant(ctx, conn, Schema(gear), role)
}

// PostgreSQL 18 asks for the right to create schemas before it looks whether CREATE SCHEMA IF NOT EXISTS has anything
// to do (https://www.postgresql.org/docs/18/sql-createschema.html), and the owner of a Gear's tables may lack it.
func ensureSchema(ctx context.Context, conn *sql.Conn, name string) error {
	var there bool
	if err := conn.QueryRowContext(ctx, "SELECT to_regnamespace($1) IS NOT NULL", name).Scan(&there); err != nil || there {
		return err
	}
	_, err := conn.ExecContext(ctx, "CREATE SCHEMA "+name)
	return err
}

func grant(ctx context.Context, conn *sql.Conn, schema, role string) error {
	role = pgx.Identifier{role}.Sanitize()
	for _, q := range []string{
		"GRANT USAGE ON SCHEMA " + schema + " TO " + role,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA " + schema + " TO " + role,
		"GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA " + schema + " TO " + role,
		"ALTER DEFAULT PRIVILEGES IN SCHEMA " + schema + " GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO " + role,
		"ALTER DEFAULT PRIVILEGES IN SCHEMA " + schema + " GRANT USAGE, SELECT ON SEQUENCES TO " + role,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

func For(migrations fs.FS) gearkit.Database { return stored{migrations} }

type stored struct{ migrations fs.FS }

func (s stored) Prepare(ctx context.Context, gear string, m datapack.Database, migrateURL, url string) error {
	c, err := pgx.ParseConfig(url)
	if err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, migrateURL)
	if err != nil {
		return err
	}
	var version int
	err = conn.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version)
	if err := errors.Join(err, conn.Close(ctx)); err != nil {
		return err
	}
	if version/10000 < m.Postgres {
		return fmt.Errorf("gear %s runs on PostgreSQL %d or later, this is %d", gear, m.Postgres, version/10000)
	}
	return Migrate(ctx, migrateURL, gear, c.User, s.migrations)
}

func (s stored) Check(ctx context.Context, url string) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	return errors.Join(conn.Ping(ctx), conn.Close(ctx))
}
