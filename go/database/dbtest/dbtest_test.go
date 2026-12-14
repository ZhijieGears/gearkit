package dbtest

import (
	"context"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
)

var migrations = fstest.MapFS{"migrations/00001_note.sql": {Data: []byte("-- +goose Up\nCREATE TABLE note (id int PRIMARY KEY);")}}

func TestEachTestHasADatabaseOfItsOwn(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			db, drop, err := Create(t.Context(), "demo", migrations)
			if err != nil {
				t.Error(err)
				return
			}
			conn, err := pgx.Connect(t.Context(), db.URL)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := conn.Exec(t.Context(), "INSERT INTO gear_demo.note VALUES (1)"); err != nil {
				t.Error(err)
			}
			if err := drop(); err != nil {
				t.Error(err)
			}
			if _, err := pgx.Connect(t.Context(), db.URL); err == nil {
				t.Error("the database is still there")
			}
		})
	}
	wg.Wait()
}

func TestWhatWasLeftBehindGoes(t *testing.T) {
	server, err := serverURL(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.Connect(t.Context(), server.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	fresh := named("fresh")
	for _, name := range []string{"gear_test_1700000000_copy_x", fresh} {
		if _, err := admin.Exec(t.Context(), "CREATE DATABASE "+name); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE "+fresh) }()
	if err := sweep(t.Context(), admin); err != nil {
		t.Fatal(err)
	}
	var old, young int
	if err := admin.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE datname = 'gear_test_1700000000_copy_x'), count(*) FILTER (WHERE datname = $1) FROM pg_database`, fresh).Scan(&old, &young); err != nil {
		t.Fatal(err)
	}
	if old != 0 || young != 1 {
		t.Errorf("old %d, fresh %d", old, young)
	}
}

func TestTheImageIsOneWeSupport(t *testing.T) {
	t.Setenv("GEAR_TEST_DATABASE_URL", "")
	t.Setenv("GEAR_TEST_POSTGRES", "15")
	if _, err := serverURL(t.Context()); err == nil {
		t.Error("PostgreSQL 15 accepted")
	}
}
