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

func TestFetchArchivesWhatTheRecipeOffers(t *testing.T) {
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
	fetch := func(offered map[string]string) error {
		return Run(nil, recipe(offered), []string{"fetch", "words", src}, &stdout)
	}
	record := func() string {
		b, err := os.ReadFile(filepath.Join(src, "sources.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if err := fetch(map[string]string{"1.txt": srv.URL + "/1", "2.txt": srv.URL + "/2"}); err != nil {
		t.Fatal(err)
	}
	both := record()
	if err := fetch(map[string]string{"1.txt": srv.URL + "/1", "2.txt": srv.URL + "/2"}); err != nil || record() != both {
		t.Fatalf("an unchanged file changed the record: %v\n%s", err, record())
	}
	body["/2"] = "c"
	if err := fetch(map[string]string{"1.txt": srv.URL + "/1", "2.txt": srv.URL + "/2", "3.txt": srv.URL + "/3"}); err == nil || record() != both {
		t.Fatalf("a failed fetch changed the archive: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "2.txt")); err != nil || string(b) != "b" {
		t.Fatalf("a failed fetch wrote a file: %q %v", b, err)
	}
	if err := fetch(map[string]string{"2.txt": srv.URL + "/2"}); err != nil {
		t.Fatal(err)
	}
	if got := record(); strings.Contains(got, `"1.txt"`) || got == both {
		t.Fatalf("the record kept a file no longer offered or an old sha256:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(src, "1.txt")); !os.IsNotExist(err) {
		t.Fatalf("a file no longer offered stayed in the archive: %v", err)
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

func TestSnapshot(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a")) }))
	defer srv.Close()
	r := recipe(map[string]string{"words.txt": srv.URL})
	snap := r["words"]
	snap.Snapshot = true
	r["words"] = snap
	tmp := t.TempDir()
	src, out := filepath.Join(tmp, "sources"), filepath.Join(tmp, "out")
	var stdout bytes.Buffer
	for _, args := range [][]string{{"fetch", "words", src}, {"build", "words", src, out}} {
		if err := Run(nil, r, args, &stdout); err != nil {
			t.Fatal(err)
		}
	}
	p, err := datapack.Open(out, "words.gpk")
	if err != nil || !p.Meta.Snapshot {
		t.Fatalf("snapshot %+v, err %v", p, err)
	}
}

func splitRecipe(offered map[string]string) map[string]Recipe {
	words := recipe(offered)["words"]
	return map[string]Recipe{"words": {
		Sources: words.Sources,
		Units:   []string{"lang-en", "country-DE", "common"},
		Unit: func(unit string) Package {
			p := Package{License: "CC0-1.0", Attribution: "Words by the test", Build: words.Build}
			switch unit {
			case "lang-en":
				p.Files = []string{"en.txt"}
			case "country-DE":
				p.License, p.Files = "MIT", []string{"de.txt"}
			}
			return p
		},
	}}
}

func TestSplitTableBuildListRelease(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.URL.Path[1:])) }))
	defer srv.Close()
	r := splitRecipe(map[string]string{"en.txt": srv.URL + "/hello", "de.txt": srv.URL + "/hallo"})
	tmp := t.TempDir()
	src, out, yaml := filepath.Join(tmp, "sources"), filepath.Join(tmp, "out"), filepath.Join(tmp, "gear.yaml")
	var stdout bytes.Buffer
	for _, args := range [][]string{{"fetch", "words", src}, {"build", "words", src, out}} {
		if err := Run(nil, r, args, &stdout); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(stdout.String(), "\n"); n != 3 {
		t.Fatalf("built %d packages: %s", n, stdout.String())
	}
	words := func(name string) (*datapack.Pack, []string) {
		b, err := os.ReadFile(filepath.Join(out, name+".gpk"))
		if err != nil {
			t.Fatal(err)
		}
		p, err := datapack.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		var ws []string
		for i := range p.Rows() {
			ws = append(ws, p.Value(i, "word"))
		}
		return p, ws
	}
	if p, ws := words("words-lang-en"); fmt.Sprint(ws) != "[hello]" || len(p.Meta.Sources) != 1 || p.Meta.Name != "words-lang-en" {
		t.Errorf("lang-en: %v %+v", ws, p.Meta)
	}
	if p, ws := words("words-country-DE"); fmt.Sprint(ws) != "[hallo]" || p.Meta.License != "MIT" {
		t.Errorf("country-DE: %v %+v", ws, p.Meta)
	}
	if _, ws := words("words-common"); len(ws) != 2 {
		t.Errorf("common: %v", ws)
	}
	before := "name: x\ndata:\n  - name: other\n    format: 1\n    version: \"1\"\n    release: r\n    size: 1\n    sha256: s\n    license: MIT\n    attribution: \"\"\n" +
		"  - name: words-lang-fr\n    format: 1\n    version: \"1\"\n    release: r\n    size: 1\n    sha256: s\n    license: MIT\n    attribution: \"\"\nprovided: []\n"
	if err := os.WriteFile(yaml, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(nil, r, []string{"release", "words", out}, &stdout); err == nil {
		t.Fatal("release before the manifest lists the packages")
	}
	if err := Run(nil, r, []string{"list", "words", out, "https://github.com/o/g", yaml}, &stdout); err != nil {
		t.Fatal(err)
	}
	m, _ := os.ReadFile(yaml)
	if !strings.HasPrefix(string(m), "name: x\ndata:\n  - name: other\n") || strings.Contains(string(m), "words-lang-fr") || !strings.HasSuffix(string(m), "provided: []\n") ||
		!strings.Contains(string(m), "release: https://github.com/o/g/releases/download/data/words/") {
		t.Fatalf("listed manifest:\n%s", m)
	}
	stdout.Reset()
	if err := Run(m, r, []string{"release", "words", out}, &stdout); err != nil {
		t.Fatal(err)
	}
	notes := stdout.String()
	if strings.Count(notes, "- de.txt") != 1 || strings.Count(notes, "- en.txt") != 1 || !strings.Contains(notes, "words-common, words-lang-en:") {
		t.Errorf("notes:\n%s", notes)
	}
	if err := os.Remove(filepath.Join(out, "words-common.gpk")); err != nil {
		t.Fatal(err)
	}
	if err := Run(m, r, []string{"release", "words", out}, &stdout); err == nil {
		t.Error("release with a listed package missing")
	}
	bad := splitRecipe(nil)
	w := bad["words"]
	w.License = "MIT"
	bad["words"] = w
	if err := Run(nil, bad, []string{"build", "words", src, out}, &stdout); err == nil {
		t.Error("a split recipe with a table-wide license")
	}
}

func TestSameDayVersion(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	words := []byte("a b")
	if err := os.WriteFile(filepath.Join(src, "words.txt"), words, 0o600); err != nil {
		t.Fatal(err)
	}
	record := fmt.Sprintf(`[{"file": "words.txt", "url": "https://example.com/w", "retrieved": "2026-12-06", "sha256": %q}]`, sum(words))
	if err := os.WriteFile(filepath.Join(src, "sources.json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	r := recipe(nil)
	for _, c := range []struct{ given, want string }{{"", "2026.12.06"}, {"2026.12.06", "2026.12.06"}, {"2026.12.06.2", "2026.12.06.2"}, {"2026.12.06.13", "2026.12.06.13"}} {
		args := []string{"build", "words", src, out}
		if c.given != "" {
			args = append(args, c.given)
		}
		var stdout bytes.Buffer
		if err := Run(nil, r, args, &stdout); err != nil {
			t.Fatalf("%q: %v", c.given, err)
		}
		p, err := datapack.Open(out, "words.gpk")
		if err != nil || p.Meta.Version != c.want || !strings.HasPrefix(stdout.String(), "words "+c.want+" size ") {
			t.Errorf("%q: version %q, out %q, %v; want %s", c.given, p.Meta.Version, stdout.String(), err, c.want)
		}
	}
	for _, bad := range []string{"2026.12.06.1", "2026.12.06.0", "2026.12.06.02", "2026.12.06.", "2026.12.06.2x", "2026.12.06.+2", "2026.12.06..2", "2026.12.06/2", "2026.12.05.2", "2026.12.07", "2026-12-06"} {
		var stdout bytes.Buffer
		if err := Run(nil, r, []string{"build", "words", src, out, bad}, &stdout); err == nil || !strings.Contains(err.Error(), "2026.12.06.<n>") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	for _, c := range []struct{ listed, want string }{{"2026.12.06.2", "2026.12.06.2"}, {"2026.12.06", "2026.12.06"}, {"2026.12.05.3", "2026.12.06"}} {
		listing := []byte("data:\n  - {name: words, format: 1, version: \"" + c.listed + "\", release: https://example.com/words.gpk, size: 1, sha256: x, license: CC0-1.0}\n")
		var stdout bytes.Buffer
		if err := Run(listing, r, []string{"build", "words", src, out}, &stdout); err != nil {
			t.Fatalf("listed %s: %v", c.listed, err)
		}
		if p, err := datapack.Open(out, "words.gpk"); err != nil || p.Meta.Version != c.want {
			t.Errorf("the manifest lists %s, the sources give 2026.12.06: built %q, %v; want %s", c.listed, p.Meta.Version, err, c.want)
		}
	}
	manifest := []byte("provided:\n  - {name: sizes, format: 1, columns: [code], keys: {code: [code]}}\n")
	in := filepath.Join(src, "sizes.csv")
	if err := os.WriteFile(in, []byte("valid_from,valid_to,code\n,,S\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	today := strings.ReplaceAll(time.Now().UTC().Format(time.DateOnly), "-", ".")
	var stdout bytes.Buffer
	if err := Run(manifest, nil, []string{"csv", "sizes", in, out, today + ".2"}, &stdout); err != nil {
		t.Fatal(err)
	}
	if p, err := datapack.Open(out, "sizes.gpk"); err != nil || p.Meta.Version != today+".2" {
		t.Errorf("csv with %s.2: %v", today, err)
	}
}

func TestUpdatePeriodFromTheRecipeOrUnitToPackagesAndManifest(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.URL.Path[1:])) }))
	defer srv.Close()
	offered := map[string]string{"en.txt": srv.URL + "/hello", "de.txt": srv.URL + "/hallo"}
	r := splitRecipe(offered)
	w := r["words"]
	unit := w.Unit
	w.Unit = func(u string) Package {
		p := unit(u)
		if u != "country-DE" {
			p.Updates = "P1Y"
		}
		return p
	}
	r["words"] = w
	tmp := t.TempDir()
	src, out, yaml := filepath.Join(tmp, "sources"), filepath.Join(tmp, "out"), filepath.Join(tmp, "gear.yaml")
	var stdout bytes.Buffer
	for _, args := range [][]string{{"fetch", "words", src}, {"build", "words", src, out}} {
		if err := Run(nil, r, args, &stdout); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"words-common.gpk": "P1Y", "words-lang-en.gpk": "P1Y", "words-country-DE.gpk": ""} {
		p, err := datapack.Open(out, name)
		if err != nil || p.Meta.Updates != want {
			t.Fatalf("%s: updates %q, want %q, err %v", name, p.Meta.Updates, want, err)
		}
	}
	if err := os.WriteFile(yaml, []byte("data: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(nil, r, []string{"list", "words", out, "https://github.com/o/g", yaml}, &stdout); err != nil {
		t.Fatal(err)
	}
	listed, _ := os.ReadFile(yaml)
	if strings.Count(string(listed), "    updates: P1Y\n") != 2 {
		t.Fatalf("listed manifest:\n%s", listed)
	}
	if err := Run(listed, r, []string{"release", "words", out}, &stdout); err != nil {
		t.Fatal(err)
	}
	if err := Run([]byte(strings.ReplaceAll(string(listed), "updates: P1Y", "updates: P2Y")), r, []string{"release", "words", out}, &stdout); err == nil {
		t.Error("release with another update period in the manifest")
	}

	whole := splitRecipe(offered)
	ww := whole["words"]
	ww.Updates = "P1Y"
	whole["words"] = ww
	if err := Run(nil, whole, []string{"build", "words", src, out}, &stdout); err == nil || !strings.Contains(err.Error(), "describe each with Unit") {
		t.Errorf("a split table with a recipe-wide update period: %v", err)
	}

	own := recipe(map[string]string{"en.txt": srv.URL + "/hello"})
	b := own["words"]
	b.Updates = "P3M"
	own["words"] = b
	ownOut := filepath.Join(tmp, "own")
	if err := Run(nil, own, []string{"build", "words", src, ownOut}, &stdout); err != nil {
		t.Fatal(err)
	}
	if p, err := datapack.Open(ownOut, "words.gpk"); err != nil || p.Meta.Updates != "P3M" {
		t.Fatalf("whole table: %+v, err %v", p, err)
	}
	inner := b.Build
	b.Build = func(sources *os.Root, recorded []datapack.Source) (datapack.Meta, []datapack.Row, error) {
		m, rows, err := inner(sources, recorded)
		m.Updates = "P1M"
		return m, rows, err
	}
	own["words"] = b
	if err := Run(nil, own, []string{"build", "words", src, out}, &stdout); err == nil || !strings.Contains(err.Error(), "not Build") {
		t.Errorf("Build giving its own update period: %v", err)
	}
}
