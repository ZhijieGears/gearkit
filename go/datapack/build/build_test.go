package build

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

func recipe(offered map[string]string) map[string]Recipe {
	return map[string]Recipe{"words": {
		License:     "CC0-1.0",
		Attribution: "Words by the test",
		Sources:     func(time.Time) map[string]string { return offered },
		Build: func(sources *os.Root, recorded []datapack.Source) (datapack.Meta, []datapack.Row, error) {
			var rows []datapack.Row
			for _, s := range recorded {
				b, err := sources.ReadFile(s.File)
				if err != nil {
					return datapack.Meta{}, nil, err
				}
				for _, w := range strings.Fields(string(b)) {
					rows = append(rows, datapack.Row{From: datapack.OpenFrom, To: datapack.OpenTo, Values: map[string]string{"word": w}})
				}
			}
			return datapack.Meta{Columns: []string{"word"}, Keys: map[string][]string{"word": {"word"}}}, rows, nil
		},
	}}
}

func TestFetchThenBuildFromTheRecord(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("b a")) }))
	defer srv.Close()
	r := recipe(map[string]string{"words.txt": srv.URL})
	tmp := t.TempDir()
	src, out := filepath.Join(tmp, "sources"), filepath.Join(tmp, "out")
	var stdout bytes.Buffer
	if err := Run(nil, r, []string{"fetch", "words", src}, &stdout); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	var first []byte
	for range 2 {
		if err := Run(nil, r, []string{"build", "words", src, out}, &stdout); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(out, "words.gpk"))
		if err != nil {
			t.Fatal(err)
		}
		if first != nil && !bytes.Equal(first, b) {
			t.Fatal("two builds from the same sources differ")
		}
		first = b
	}
	p, err := datapack.Parse(first)
	if err != nil || p.Meta.License != "CC0-1.0" || p.Meta.Attribution != "Words by the test" || len(p.Meta.Sources) != 1 || p.Meta.Sources[0].URL != srv.URL ||
		len(p.Find("word", "a", nil)) != 1 || !strings.HasPrefix(stdout.String(), "words ") {
		t.Fatalf("package %+v, err %v, out %q", p, err, stdout.String())
	}
	provided := []byte("provided:\n  - {name: words, format: 1, columns: [word], keys: {word: [word]}}\n")
	if err := Run(provided, r, []string{"build", "words", src, out}, &stdout); err == nil || !strings.Contains(err.Error(), "come from the manifest") {
		t.Fatalf("a recipe giving its own columns for a provided table: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "words.txt"), []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(nil, r, []string{"build", "words", src, out}, &stdout); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("changed source: %v", err)
	}
}

func TestFetchKeepsTheArchive(t *testing.T) {
	body := map[string]string{"/1": "a", "/2": "b"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := body[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(b))
	}))
	defer srv.Close()
	src := filepath.Join(t.TempDir(), "sources")
	var stdout bytes.Buffer
	if err := Run(nil, recipe(map[string]string{"1.txt": srv.URL + "/1"}), []string{"fetch", "words", src}, &stdout); err != nil {
		t.Fatal(err)
	}
	record := func() string {
		b, err := os.ReadFile(filepath.Join(src, "sources.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	delete(body, "/1")
	if err := Run(nil, recipe(map[string]string{"2.txt": srv.URL + "/2"}), []string{"fetch", "words", src}, &stdout); err != nil {
		t.Fatal(err)
	}
	if got := record(); !strings.Contains(got, `"1.txt"`) || !strings.Contains(got, `"2.txt"`) || strings.Index(got, `"1.txt"`) > strings.Index(got, `"2.txt"`) {
		t.Fatalf("a file the source took down left the archive: %s", got)
	}
	both := record()
	if err := Run(nil, recipe(map[string]string{"2.txt": srv.URL + "/2"}), []string{"fetch", "words", src}, &stdout); err != nil || record() != both {
		t.Fatalf("an unchanged file changed the record: %v\n%s", err, record())
	}
	body["/2"] = "c"
	if err := Run(nil, recipe(map[string]string{"2.txt": srv.URL + "/2", "3.txt": srv.URL + "/3"}), []string{"fetch", "words", src}, &stdout); err == nil || record() != both {
		t.Fatalf("a failed fetch changed the archive: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "2.txt")); err != nil || string(b) != "b" {
		t.Fatalf("a failed fetch wrote a file: %q %v", b, err)
	}
	if err := Run(nil, recipe(map[string]string{"2.txt": srv.URL + "/2"}), []string{"fetch", "words", src}, &stdout); err != nil || record() == both {
		t.Fatalf("a changed file kept its old record: %v", err)
	}
}

func TestProvidedTableFromCSV(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	manifest := []byte("provided:\n  - {name: sizes, format: 1, columns: [code], keys: {code: [code]}}\n")
	tmp := t.TempDir()
	in := filepath.Join(tmp, "sizes.csv")
	if err := os.WriteFile(in, []byte("valid_from,valid_to,code\n,,S\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if err := Run(manifest, nil, []string{"csv", "sizes", in, tmp}, &stdout); err != nil {
		t.Fatal(err)
	}
	p, err := datapack.Open(tmp, "sizes.gpk")
	if err != nil || len(p.Find("code", "S", nil)) != 1 {
		t.Fatalf("%v", err)
	}
	if err := Run(manifest, nil, []string{"csv", "colours", in, tmp}, &stdout); err == nil {
		t.Fatal("a table the manifest does not provide was built")
	}
}

func TestReleaseChecksTheManifest(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a")) }))
	defer srv.Close()
	r := recipe(map[string]string{"words.txt": srv.URL})
	tmp := t.TempDir()
	src, out := filepath.Join(tmp, "sources"), filepath.Join(tmp, "out")
	var stdout bytes.Buffer
	if err := Run(nil, r, []string{"fetch", "words", src}, &stdout); err != nil {
		t.Fatal(err)
	}
	if err := Run(nil, r, []string{"build", "words", src, out}, &stdout); err != nil {
		t.Fatal(err)
	}
	var name, version, sha string
	var size int64
	if _, err := fmt.Sscanf(stdout.String(), "%s %s size %d sha256 %s", &name, &version, &size, &sha); err != nil {
		t.Fatal(err)
	}
	gpk := filepath.Join(out, "words.gpk")
	manifest := func(license string) []byte {
		return fmt.Appendf(nil, "data:\n  - {name: words, format: 1, version: %q, release: r, size: %d, sha256: %s, license: %s, attribution: Words by the test}\n", version, size, sha, license)
	}
	stdout.Reset()
	if err := Run(manifest("CC0-1.0"), r, []string{"release", "words", gpk}, &stdout); err != nil {
		t.Fatal(err)
	}
	if notes := stdout.String(); !strings.HasPrefix(notes, "Words by the test\n") || !strings.Contains(notes, "License: CC0-1.0") || !strings.Contains(notes, "words.txt from "+srv.URL) {
		t.Fatalf("notes %q", notes)
	}
	if err := Run(manifest("MIT"), r, []string{"release", "words", gpk}, &stdout); err == nil {
		t.Fatal("a manifest with another license passed")
	}
	if err := Run(nil, r, []string{"release", "words", gpk}, &stdout); err == nil {
		t.Fatal("a manifest without the table passed")
	}
}

func TestListWritesTheDataEntry(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a")) }))
	defer srv.Close()
	r := recipe(map[string]string{"words.txt": srv.URL})
	tmp := t.TempDir()
	src, out := filepath.Join(tmp, "sources"), filepath.Join(tmp, "out")
	var stdout bytes.Buffer
	for _, args := range [][]string{{"fetch", "words", src}, {"build", "words", src, out}} {
		if err := Run(nil, r, args, &stdout); err != nil {
			t.Fatal(err)
		}
	}
	gpk, yaml := filepath.Join(out, "words.gpk"), filepath.Join(tmp, "gear.yaml")
	entry := func(license string) string {
		return "name: x\ndata:\n  - name: words\n    format: 1\n    version: \"2000.01.01\"\n    release: https://old\n    size: 1\n    sha256: 00\n    license: " +
			license + "\n    attribution: Words by the test\nprovided: []\n"
	}
	for _, license := range []string{"MIT", "CC0-1.0"} {
		if err := os.WriteFile(yaml, []byte(entry(license)), 0o600); err != nil {
			t.Fatal(err)
		}
		err := Run(nil, r, []string{"list", "words", gpk, "https://new/words.gpk", yaml}, &stdout)
		got, rerr := os.ReadFile(yaml)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if license == "MIT" {
			if err == nil || string(got) != entry(license) {
				t.Fatalf("an entry whose license differs from the package was rewritten: %v\n%s", err, got)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := Run(got, r, []string{"release", "words", gpk}, &stdout); err != nil {
			t.Fatalf("release after list: %v\n%s", err, got)
		}
		if !strings.Contains(string(got), "release: https://new/words.gpk\n") || !strings.HasSuffix(string(got), "attribution: Words by the test\nprovided: []\n") {
			t.Fatalf("rewritten manifest:\n%s", got)
		}
	}
}
