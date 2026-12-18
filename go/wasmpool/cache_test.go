package wasmpool

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type recorded struct{ lines *[]string }

func (recorded) Enabled(context.Context, slog.Level) bool { return true }
func (r recorded) Handle(_ context.Context, rec slog.Record) error {
	line := rec.Message
	rec.Attrs(func(a slog.Attr) bool { line += " " + a.String(); return true })
	*r.lines = append(*r.lines, line)
	return nil
}
func (r recorded) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r recorded) WithGroup(string) slog.Handler      { return r }

func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func fileCache(t *testing.T, dir string) (*Cache, *[]string) {
	t.Helper()
	var lines []string
	c, err := OpenCache(dir, slog.New(recorded{&lines}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c, &lines
}

func compileBasic(t *testing.T, c *Cache) {
	t.Helper()
	p, err := New(basicWasm, Config{Name: "basic", Alloc: "alloc", Free: "free", Exports: []string{"inited"}, Instances: 1, Cache: c})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	err = p.With(context.Background(), nil, func(in *Instance) error {
		if call(t, in, "inited") != 1 {
			t.Error("the compiled module does not run")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// entry is the one file wazero v1.12.0 keeps for a compiled module: <dir>/wazero-<version>-<arch>-<os>/<key>.
func entry(t *testing.T, dir string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "wazero-*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("cache files %v, want one", files)
	}
	return files[0]
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("no inode")
	}
	return st.Ino
}

func TestCacheWritesThenReads(t *testing.T) {
	dir := filepath.Join(privateDir(t), "cache")
	c, lines := fileCache(t, dir)
	compileBasic(t, c)
	file := entry(t, dir)
	before := inode(t, file)
	// A miss writes the entry through a temporary file and a rename (wazero v1.12.0
	// internal/filecache/file_cache.go Add): an unchanged inode means the new cache read it.
	again, lines2 := fileCache(t, dir)
	compileBasic(t, again)
	if inode(t, file) != before {
		t.Error("the second compile wrote the entry again instead of reading it")
	}
	if len(*lines)+len(*lines2) != 0 {
		t.Errorf("problems reported: %v %v", *lines, *lines2)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("created the directory %v, want 0700", fi.Mode().Perm())
	}
}

func TestPrepareFillsTheCache(t *testing.T) {
	dir := privateDir(t)
	c, _ := fileCache(t, dir)
	if err := c.Prepare(context.Background(), basicWasm, tagWasm); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "wazero-*", "*"))
	if len(files) != 2 {
		t.Fatalf("cache files %v, want one for each module", files)
	}
	before := []uint64{inode(t, files[0]), inode(t, files[1])}
	again, _ := fileCache(t, dir)
	compileBasic(t, again)
	if after := []uint64{inode(t, files[0]), inode(t, files[1])}; after[0] != before[0] || after[1] != before[1] {
		t.Error("a pool did not read the prepared entry")
	}
}

func TestCorruptEntryIsReplaced(t *testing.T) {
	for _, damage := range []string{"truncated", "flipped"} {
		t.Run(damage, func(t *testing.T) {
			dir := privateDir(t)
			c, _ := fileCache(t, dir)
			compileBasic(t, c)
			file := entry(t, dir)
			good, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			bad := bytes.Clone(good)
			if damage == "truncated" {
				bad = bad[:len(bad)/2]
			} else {
				// After the version come the number of functions, an offset for each, the length of the
				// executable and the executable, which a CRC-32 follows (wazero v1.12.0
				// internal/engine/wazevo/engine_cache.go).
				v := 7 + int(bad[6])
				funcs := int(binary.LittleEndian.Uint32(bad[v:]))
				bad[v+4+8*funcs+8] ^= 0xff
			}
			if err := os.WriteFile(file, bad, 0o600); err != nil {
				t.Fatal(err)
			}
			again, lines := fileCache(t, dir)
			compileBasic(t, again)
			if len(*lines) != 1 || !strings.Contains((*lines)[0], "replaced") {
				t.Errorf("reported %v, want one line on the replaced entry", *lines)
			}
			now, err := os.ReadFile(entry(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			if len(now) != len(good) {
				t.Errorf("entry of %d bytes after the repair, want %d", len(now), len(good))
			}
			if leftovers, _ := filepath.Glob(filepath.Join(dir, "repair-*")); len(leftovers) != 0 {
				t.Errorf("left %v", leftovers)
			}
			third, lines3 := fileCache(t, dir)
			compileBasic(t, third)
			if len(*lines3) != 0 {
				t.Errorf("the repaired entry still fails: %v", *lines3)
			}
		})
	}
}

func TestEntryOfAnotherWazeroVersionIsRecompiled(t *testing.T) {
	dir := privateDir(t)
	c, _ := fileCache(t, dir)
	compileBasic(t, c)
	file := entry(t, dir)
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// The header is "WAZEVO", the length of the version and the version (wazero v1.12.0
	// internal/engine/wazevo/engine_cache.go).
	n := int(good[6])
	other := cat(good[:6], []byte{byte(len("v0.0.1-other"))}, []byte("v0.0.1-other"), good[7+n:])
	if err := os.WriteFile(file, other, 0o600); err != nil {
		t.Fatal(err)
	}
	again, lines := fileCache(t, dir)
	compileBasic(t, again)
	if len(*lines) != 0 {
		t.Errorf("reported %v; wazero recompiles a stale entry itself", *lines)
	}
	now, err := os.ReadFile(entry(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(now[:7+n], good[:7+n]) {
		t.Error("the stale entry was not written again with this version")
	}
}

func TestUnwritableDirectoryFallsBackToMemory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into any directory")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	c, lines := fileCache(t, dir)
	compileBasic(t, c)
	if len(*lines) != 1 || !strings.Contains((*lines)[0], "in memory") {
		t.Errorf("reported %v, want one line on compiling in memory", *lines)
	}
}

func TestDirectoryOthersCanWriteIsRefused(t *testing.T) {
	for _, mode := range []os.FileMode{0o777, 0o770, 0o702} {
		dir := t.TempDir()
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenCache(dir, nil); err == nil || !strings.Contains(err.Error(), "writable by others") {
			t.Errorf("mode %v: got %v, want a refusal", mode, err)
		}
	}
	dir := privateDir(t)
	sub := filepath.Join(dir, "wazero-v0.0.1-amd64-linux")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCache(dir, nil); err == nil || !strings.Contains(err.Error(), sub) {
		t.Errorf("a subdirectory others can write: got %v, want a refusal naming it", err)
	}
}

func TestCacheDirectoryFromTheEnvironment(t *testing.T) {
	c, err := cacheFromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if c.dir != "" {
		t.Errorf("unset: dir %q, want the in-memory cache", c.dir)
	}
	dir := privateDir(t)
	c, err = cacheFromEnv(func(k string) string {
		if k == CacheDirEnv {
			return dir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.dir != dir {
		t.Errorf("set: dir %q, want %s", c.dir, dir)
	}
	_ = c.Close(context.Background())
}
