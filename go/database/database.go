// Package database opens a Gear's part of the project's PostgreSQL, the schema gear_<name>, and brings its tables to
// what the Gear needs (launchpad gears/README.md section 2.2).
package database

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	gearkit "github.com/ZhijieGears/gearkit/go"
)

func Schema(gear string) string { return "gear_" + strings.ReplaceAll(gear, "-", "_") }

func Open(ctx context.Context, url, gear string) (*pgxpool.Pool, error) {
	if url == "" {
		return nil, fmt.Errorf("gear %s: %w", gear, gearkit.ErrDatabaseMissing)
	}
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	prepare(c.ConnConfig, gear)
	for k, v := range map[string]string{"statement_timeout": "30s", "lock_timeout": lockTimeout, "idle_in_transaction_session_timeout": "60s"} {
		c.ConnConfig.RuntimeParams[k] = v
	}
	pool, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	return pool, nil
}

const lockTimeout = "10s"

func prepare(c *pgx.ConnConfig, gear string) {
	c.RuntimeParams["search_path"] = Schema(gear) + ", public"
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = 10 * time.Second
	}
	lookup, dial := c.LookupFunc, c.DialFunc
	c.LookupFunc = func(ctx context.Context, host string) ([]string, error) {
		addrs, err := lookup(ctx, host)
		return addrs, unreachable(err)
	}
	c.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		n, err := dial(ctx, network, addr)
		if err != nil {
			return nil, unreachable(err)
		}
		return conn{n}, nil
	}
}

// conn marks what goes wrong between here and the server: pgx v5.13.0 passes a broken connection on as the plain
// network error, which gearkit.ProblemFor could not tell from one of the Gear's own.
type conn struct{ net.Conn }

func (c conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	return n, unreachable(err)
}

func (c conn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	return n, unreachable(err)
}

// pgx v5.13.0 ends a query whose context is done by a deadline on the connection, so a timeout says nothing about
// the server.
func unreachable(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return err
	}
	return fmt.Errorf("%w: %w", gearkit.ErrDatabaseUnavailable, err)
}
