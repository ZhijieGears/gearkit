package build

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

func TestRawFileBuildListReleaseAndLoad(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.URL.Path[1:])) }))
	defer srv.Close()
	src, tool := []byte("source"), []byte("tool")
	f := File{
		Name: "lib.wasm", Version: "3.2.1", License: "Apache-2.0", Attribution: "lib by its authors",
		Inputs: []Input{
			{Name: "src", URL: srv.URL + "/source", SHA256: sum(src)},
			{Name: "tool", URL: srv.URL + "/tool", SHA256: sum(tool), Platform: runtime.GOOS + "/" + runtime.GOARCH},
			{Name: "tool", URL: srv.URL + "/elsewhere", SHA256: sum([]byte("elsewhere")), Platform: "plan9/mips"},
		},
		Build: func(in map[string]string, out string) error {
			a, err := os.ReadFile(in["src"])
			if err != nil {
				return err
			}
			b, err := os.ReadFile(in["tool"])
			if err != nil {
				return err
			}
			return os.WriteFile(out, append(a, b...), 0o600)
		},
		SHA256: sum([]byte("sourcetool")),
	}
	recipes := map[string]Recipe{"lib": {File: &f}}
	tmp := t.TempDir()
	out := filepath.Join(tmp, "dist")
	var stdout bytes.Buffer
	if err := Run(nil, recipes, []string{"build", "lib", out}, &stdout); err != nil {
		t.Fatal(err)
	}
	if want := "lib 3.2.1 size 10 sha256 " + sum([]byte("sourcetool")) + "\n"; stdout.String() != want {
		t.Errorf("build printed %q", stdout.String())
	}
	if err := Run(nil, recipes, []string{"build", "lib", tmp, out}, &stdout); err == nil {
		t.Error("a raw file built like a table")
	}
	unpinned := f
	unpinned.SHA256 = sum([]byte("other"))
	if err := Run(nil, map[string]Recipe{"lib": {File: &unpinned}}, []string{"build", "lib", out}, &stdout); err == nil || !strings.Contains(err.Error(), "not reproducible") {
		t.Errorf("another sha256: %v", err)
	}
	manifest := filepath.Join(tmp, "gear.yaml")
	if err := os.WriteFile(manifest, []byte("name: g\ndata: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(nil, recipes, []string{"list", "lib", out, "https://github.com/o/g", manifest}, &stdout); err != nil {
		t.Fatal(err)
	}
	m, _ := os.ReadFile(manifest)
	want := "name: g\ndata:\n  - name: lib\n    file: lib.wasm\n    version: \"3.2.1\"\n" +
		"    release: https://github.com/o/g/releases/download/data/lib/3.2.1/lib.wasm\n    size: 10\n    sha256: " + sum([]byte("sourcetool")) +
		"\n    license: Apache-2.0\n    attribution: \"lib by its authors\"\n"
	if string(m) != want {
		t.Fatalf("gear.yaml:\n%s", m)
	}
	stdout.Reset()
	if err := Run(m, recipes, []string{"release", "lib", out}, &stdout); err != nil || !strings.Contains(stdout.String(), "- src from "+srv.URL+"/source") {
		t.Errorf("release: %v %q", err, stdout.String())
	}
	if err := Run(bytes.Replace(m, []byte("size: 10"), []byte("size: 11"), 1), recipes, []string{"release", "lib", out}, &stdout); err == nil {
		t.Error("release accepted a wrong size")
	}
	srv.Close()
	data := t.TempDir()
	if err := datapack.Install(data, m); err != nil {
		t.Fatal(err)
	}
	s, err := datapack.Load(data, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if b, err := s.File("lib"); err != nil || string(b) != "sourcetool" {
		t.Errorf("file: %q %v", b, err)
	}
	if _, err := s.Get("lib"); err == nil {
		t.Error("a raw file read as a package")
	}
	if _, err := datapack.Load(t.TempDir(), m, nil); err != nil {
		t.Fatal(err)
	}
	empty, _ := datapack.Load(t.TempDir(), m, nil)
	if _, err := empty.File("lib"); !errors.Is(err, datapack.ErrMissing) {
		t.Errorf("not installed: %v", err)
	}
}
