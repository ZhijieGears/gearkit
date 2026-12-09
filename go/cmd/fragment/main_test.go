package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZhijieGears/gearkit/go/docstruct"
)

func TestCopiesFragment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "docstruct.yaml")
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{dir, "docstruct"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, docstruct.Fragment) {
		t.Fatalf("copy differs from docstruct.Fragment: %v", err)
	}
}

func TestRejects(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{dir}, {dir, "nosuch"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "docstruct") {
			t.Fatalf("%v: error %v, want one listing the fragments", args, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("wrote %d files", len(entries))
	}
}
