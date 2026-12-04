package build

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

func recipe(url string) map[string]Recipe {
	return map[string]Recipe{"words": {
		License: "CC0-1.0",
		Sources: map[string]string{"words.txt": url},
		Build: func(sources *os.Root) (datapack.Meta, []datapack.Row, error) {
			b, err := sources.ReadFile("words.txt")
			if err != nil {
				return datapack.Meta{}, nil, err
			}
			var rows []datapack.Row
			for _, w := range strings.Fields(string(b)) {
				rows = append(rows, datapack.Row{From: datapack.OpenFrom, To: datapack.OpenTo, Values: map[string]string{"word": w}})
			}
			return datapack.Meta{Columns: []string{"word"}, Keys: map[string][]string{"word": {"word"}}}, rows, nil
		},
	}}
}

func TestFetchThenBuildFromTheRecord(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("b a")) }))
	defer srv.Close()
	r := recipe(srv.URL)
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
	if err != nil || p.Meta.License != "CC0-1.0" || len(p.Meta.Sources) != 1 || p.Meta.Sources[0].URL != srv.URL ||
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
