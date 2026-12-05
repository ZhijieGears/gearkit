package datapack

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestInstallOverAnOpenPackage(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old, err := FromCSV(table, "1", strings.NewReader(coloursCSV))
	if err != nil {
		t.Fatal(err)
	}
	next, err := FromCSV(table, "2", strings.NewReader(strings.ReplaceAll(coloursCSV, "green", "verde")))
	if err != nil {
		t.Fatal(err)
	}
	if err := Store(next); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "colours.gpk"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Open(dir, "colours.gpk")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	}()
	m := strings.NewReplacer("RELEASE", "http://127.0.0.1:1/unused", "SIZE", strconv.Itoa(len(next)), "SHA", hash(next)).Replace(manifest)
	if err := Install(dir, []byte(m)); err != nil {
		t.Fatal(err)
	}
	if got := p.Value(p.Find("code", "G", nil)[0], "name"); p.Meta.Version != "1" || got != "green" {
		t.Fatalf("the open package changed under its reader: version %s, G is %q", p.Meta.Version, got)
	}
	q, err := Open(dir, "colours.gpk")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = q.Close() }()
	if got := q.Value(q.Find("code", "G", nil)[0], "name"); q.Meta.Version != "2" || got != "verde" {
		t.Fatalf("installed package: version %s, G is %q", q.Meta.Version, got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("install left files behind: %v %v", entries, err)
	}
	if err := Install(dir, []byte(m)); err != nil {
		t.Fatalf("installing the version already there: %v", err)
	}
}

func TestOpenAndClose(t *testing.T) {
	b, err := FromCSV(table, "1", strings.NewReader(coloursCSV))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{"colours.gpk": b, "empty.gpk": nil, "cut.gpk": b[:len(b)/2]} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := Open(dir, "colours.gpk")
	if err != nil || p.Value(p.Find("code", "RD", nil)[0], "name") != "red" {
		t.Fatalf("open: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	for _, name := range []string{"empty.gpk", "cut.gpk", "missing.gpk"} {
		if _, err := Open(dir, name); err == nil {
			t.Errorf("%s opened", name)
		}
	}
}
