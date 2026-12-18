package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	if err := run([]string{"x.wasm"}, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "GEAR_WASM_CACHE") {
		t.Errorf("unset directory: got %v", err)
	}
	if err := run(nil, func(string) string { return "dir" }); err == nil {
		t.Error("no modules accepted")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A module with one function, () -> (), whose body is empty (WebAssembly Core Specification 2.0, chapter 5).
	wasm := []byte{0, 'a', 's', 'm', 1, 0, 0, 0, 1, 4, 1, 0x60, 0, 0, 3, 2, 1, 0, 10, 4, 1, 2, 0, 0x0b}
	file := filepath.Join(dir, "m.wasm")
	if err := os.WriteFile(file, wasm, 0o600); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, "cache")
	if err := run([]string{file}, func(string) string { return cache }); err != nil {
		t.Fatal(err)
	}
	if got, _ := filepath.Glob(filepath.Join(cache, "wazero-*", "*")); len(got) != 1 {
		t.Errorf("cache files %v, want one", got)
	}
	if err := run([]string{filepath.Join(dir, "absent.wasm")}, func(string) string { return cache }); err == nil {
		t.Error("a missing file accepted")
	}
}
