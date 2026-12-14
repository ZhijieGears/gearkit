package datapack

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func day(s string) int64 {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return Day(t)
}

var table = Provided{
	Name: "colours", Format: Format, Columns: []string{"entity", "code", "name"},
	Keys: map[string][]string{"code": {"code"}, "entity": {"entity"}},
}

const coloursCSV = `valid_from,valid_to,entity,code,name
,2001-01-01,1,R,red
2001-01-01,,1,RD,red
1999-06-01,,2,G,green
`

func build(t *testing.T) *Pack {
	t.Helper()
	b, err := FromCSV(table, "2026.12.04", strings.NewReader(coloursCSV))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLookupByKeyAndPeriod(t *testing.T) {
	p := build(t)
	if p.Meta.Name != "colours" || p.Meta.Version != "2026.12.04" || p.Rows() != 3 {
		t.Fatalf("meta %+v, %d rows", p.Meta, p.Rows())
	}
	rows := p.Find("code", "R", nil)
	if len(rows) != 1 {
		t.Fatalf("R: %v", rows)
	}
	if from, to := p.Period(rows[0]); from != OpenFrom || to != day("2001-01-01") || p.Value(rows[0], "name") != "red" {
		t.Fatalf("R: %d %d %q", from, to, p.Value(rows[0], "name"))
	}
	ent := p.Find("entity", "1", nil)
	if len(ent) != 2 || p.Value(ent[0], "code") != "R" || p.Value(ent[1], "code") != "RD" {
		t.Fatalf("entity 1 in order of start: %v", ent)
	}
	if from, to := p.Period(ent[1]); from != day("2001-01-01") || to != OpenTo {
		t.Fatalf("RD: %d %d", from, to)
	}
	if got := p.Find("code", "X", nil); len(got) != 0 || p.HasIndex("name") {
		t.Fatalf("unknown code %v, index on name %v", got, p.HasIndex("name"))
	}
}

func TestSameInputSameBytes(t *testing.T) {
	a, _ := FromCSV(table, "1", strings.NewReader(coloursCSV))
	b, _ := FromCSV(table, "1", strings.NewReader(coloursCSV))
	if !bytes.Equal(a, b) {
		t.Fatal("two builds of the same rows differ")
	}
}

func TestRejectedInput(t *testing.T) {
	cases := map[string]string{
		"overlapping periods of one code": "valid_from,valid_to,entity,code,name\n,2001-01-01,1,R,red\n2000-01-01,,2,R,rose\n",
		"empty period":                    "valid_from,valid_to,entity,code,name\n2001-01-01,2001-01-01,1,R,red\n",
		"unknown column":                  "valid_from,valid_to,entity,code,name,size\n,,1,R,red,big\n",
		"missing column":                  "valid_from,valid_to,entity,code\n,,1,R\n",
		"bad date":                        "valid_from,valid_to,entity,code,name\n2001-13-01,,1,R,red\n",
	}
	for name, csv := range cases {
		if _, err := FromCSV(table, "1", strings.NewReader(csv)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	b, _ := FromCSV(table, "1", strings.NewReader(coloursCSV))
	for _, bad := range [][]byte{b[:len(b)-1], append([]byte("NOTAPACK"), b[8:]...), nil} {
		if _, err := Parse(bad); err == nil {
			t.Error("corrupt package accepted")
		}
	}
}

const manifest = `name: demo
data:
  - {name: colours, format: 1, version: "1", release: RELEASE, size: SIZE, sha256: SHA}
provided:
  - {name: sizes, format: 1, columns: [code], keys: {code: [code]}}
`

func TestInstallLoadAndMissing(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	b, _ := FromCSV(table, "1", strings.NewReader(coloursCSV))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(b) }))
	defer srv.Close()
	m := strings.NewReplacer("RELEASE", srv.URL, "SIZE", fmt.Sprint(len(b)), "SHA", hash(b)).Replace(manifest)
	dir := t.TempDir()
	s, err := Load(dir, []byte(m), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("colours"); !errors.Is(err, ErrMissing) {
		t.Fatalf("before install: %v", err)
	}
	if err := Install(dir, []byte(m)); err != nil {
		t.Fatal(err)
	}
	s, err = Load(dir, []byte(m), nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.Get("colours"); err != nil || p.Meta.Name != "colours" {
		t.Fatalf("after install: %v", err)
	}
	if _, err := s.Get("sizes"); !errors.Is(err, ErrMissing) {
		t.Fatalf("provided table not given: %v", err)
	}
	if _, err := s.Get("nope"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sizes.gpk"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, []byte(m), nil); err == nil || !strings.Contains(err.Error(), "holds colours") {
		t.Fatalf("a file holding another table: %v", err)
	}
	bad := strings.NewReplacer("RELEASE", srv.URL, "SIZE", fmt.Sprint(len(b)), "SHA", strings.Repeat("0", 64)).Replace(manifest)
	if err := Install(t.TempDir(), []byte(bad)); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("wrong sha256: %v", err)
	}
}

func ipRow(from, to int64, start, end, country string) Row {
	return Row{From: from, To: to, Values: map[string]string{"start": start, "end": end, "country": country}}
}

func TestRangeIndex(t *testing.T) {
	d := day("2026-11-01")
	meta := Meta{Name: "ip", Version: "1", Columns: []string{"start", "end", "country"}, Ranges: map[string]Range{"ip": {Encoding: "ip", Start: "start", End: "end"}}}
	b, err := Build(meta, []Row{
		ipRow(OpenFrom, d, "1.0.0.0", "1.0.0.255", "AU"),
		ipRow(d, OpenTo, "1.0.0.0", "1.0.0.127", "AU"),
		ipRow(d, OpenTo, "1.0.0.128", "1.0.0.255", "CN"),
		ipRow(OpenFrom, OpenTo, "2001:db8::", "2001:db8::ffff", "DE"),
		ipRow(OpenFrom, OpenTo, "::", "1fff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", "ZZ"),
		ipRow(OpenFrom, OpenTo, "224.0.0.0", "255.255.255.255", "ZZ"),
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	countries := func(key string) []string {
		var out []string
		for _, r := range p.Find("ip", key, nil) {
			from, _ := p.Period(r)
			out = append(out, fmt.Sprintf("%s@%t", p.Value(r, "country"), from == d))
		}
		return out
	}
	for key, want := range map[string][]string{
		"1.0.0.200":        {"AU@false", "CN@true"},
		"::ffff:1.0.0.200": {"AU@false", "CN@true"},
		"1.0.0.5":          {"AU@false", "AU@true"},
		"1.0.0.0":          {"AU@false", "AU@true"},
		"1.0.0.255":        {"AU@false", "CN@true"},
		"1.0.1.0":          nil,
		"0.0.0.1":          nil,
		"2001:db8::1":      {"DE@false"},
		"2001:db8::1:0":    nil,
		"::1":              {"ZZ@false"},
		"255.255.255.255":  {"ZZ@false"},
		"ffff::1":          nil,
		"fe80::1%eth0":     nil,
		"not an address":   nil,
	} {
		if got := countries(key); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", key, got, want)
		}
	}
	for key, want := range map[string]string{"2001:db8::1": "2001:db8::-2001:db8::ffff", "1.0.0.200": "1.0.0.0-1.0.0.255"} {
		r := p.Find("ip", key, nil)[0]
		if got := p.Value(r, "start") + "-" + p.Value(r, "end"); got != want {
			t.Errorf("range of %s: %s, want %s", key, got, want)
		}
	}
	_, err = Build(meta, []Row{
		ipRow(OpenFrom, OpenTo, "1.0.0.0", "1.0.0.255", "AU"),
		ipRow(d, OpenTo, "1.0.0.128", "1.0.1.255", "CN"),
	})
	if err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("ranges in force at the same time overlap: %v", err)
	}
	snapshot := meta
	snapshot.Snapshot = true
	if _, err := Build(snapshot, []Row{ipRow(d, OpenTo, "1.0.0.0", "1.0.0.255", "AU")}); err == nil {
		t.Error("a snapshot with a period was accepted")
	}
	if _, err := Build(snapshot, []Row{ipRow(OpenFrom, OpenTo, "1.0.0.0", "1.0.0.255", "AU")}); err != nil {
		t.Error(err)
	}
	for _, r := range [][2]string{{"1.0.0.9", "1.0.0.1"}, {"1.0.0.0", "::1"}, {"1.0.0.0", ""}} {
		if _, err := Build(meta, []Row{ipRow(OpenFrom, OpenTo, r[0], r[1], "AU")}); err == nil {
			t.Errorf("range %q was accepted", r)
		}
	}
}

func TestLoadOpensUnitsAtStartOrOnFirstUse(t *testing.T) {
	de := table
	de.Name = "words-country-DE"
	b, _ := FromCSV(de, "1", strings.NewReader(coloursCSV))
	m := fmt.Sprintf(`name: demo
data:
  - {name: words-country-DE, format: 1, version: "1", release: x, size: %d, sha256: x}
  - {name: words-country-ES, format: 1, version: "1", release: x, size: 0, sha256: x}
  - {name: words-lang-de, format: 1, version: "1", release: x, size: %d, sha256: x}
provided: []
`, len(b), len("damaged"))
	dir := t.TempDir()
	for name, body := range map[string][]byte{"words-country-DE": b, "words-lang-de": []byte("damaged")} {
		if err := os.WriteFile(filepath.Join(dir, name+".gpk"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(dir, []byte(m), nil); err == nil {
		t.Fatal("start-up accepted a damaged package")
	}
	s, err := Load(dir, []byte(m), func(name string) bool { return strings.HasPrefix(name, "words-lang-") })
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Installed(CountryPackage("words", "")); !slices.Equal(got, []string{"words-country-DE"}) {
		t.Errorf("installed countries %v", got)
	}
	if _, err := s.Get("words-country-ES"); !errors.Is(err, ErrMissing) {
		t.Errorf("country not installed: %v", err)
	}
	if _, err := s.Get(LangPackage("words", "de")); err == nil || errors.Is(err, ErrMissing) {
		t.Errorf("damaged lazy package on first use: %v", err)
	}
	if p, err := s.Get("words-country-DE"); err != nil || p.Meta.Name != "words-country-DE" {
		t.Errorf("eager package: %v", err)
	}
}

func TestUnitNames(t *testing.T) {
	for name, ok := range map[string]bool{
		"words": true, "words-country-CN": true, "words-lang-zh-Hant": true, "words-common": true, "words-country-cn": false,
		"words-lang-ZH": false, "words-text": false, "wordsmith": false,
	} {
		if OfTable(name, "words") != ok {
			t.Errorf("%s of words: %v", name, !ok)
		}
	}
}

func TestManifestRawFiles(t *testing.T) {
	if _, err := ParseManifest([]byte("data:\n  - {name: zx, file: zx.wasm}\n")); err != nil {
		t.Errorf("a raw file: %v", err)
	}
	for _, entry := range []string{"{name: zx, file: zx.wasm, format: 1}", "{name: zx, file: a/zx.wasm}", "{name: zx, file: zx.gpk}", "{name: zx, file: .zx}", "{name: zx}"} {
		if _, err := ParseManifest([]byte("data:\n  - " + entry + "\n")); err == nil {
			t.Errorf("%s accepted", entry)
		}
	}
}

func TestLoadRejectsAUnitWhoseSizeDiffersFromTheManifest(t *testing.T) {
	b, err := FromCSV(table, "1", strings.NewReader(coloursCSV))
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("\x00asm compiled library")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "colours.gpk"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.wasm"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := func(packSize, rawSize int) []byte {
		return fmt.Appendf(nil, "data:\n"+
			"  - {name: colours, format: 1, version: \"1\", release: x, size: %d, sha256: x}\n"+
			"  - {name: lib, file: lib.wasm, version: \"1\", release: x, size: %d, sha256: x}\n", packSize, rawSize)
	}
	s, err := Load(dir, manifest(len(b), len(raw)), nil)
	if err != nil {
		t.Fatalf("sizes as the manifest has them: %v", err)
	}
	if got, err := s.File("lib"); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("raw file: %q %v", got, err)
	}
	if _, err := Load(dir, manifest(len(b)+1, len(raw)), nil); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("start-up accepted a package of another size: %v", err)
	}
	if _, err := Load(dir, manifest(len(b), len(raw)-1), nil); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("start-up accepted a raw file of another size: %v", err)
	}
	s, err = Load(dir, manifest(len(b)-1, len(raw)+1), func(string) bool { return true })
	if err != nil {
		t.Fatalf("lazy units are not opened at start-up: %v", err)
	}
	if _, err := s.Get("colours"); err == nil || errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("lazy package of another size on first use: %v", err)
	}
	if _, err := s.File("lib"); err == nil || errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("lazy raw file of another size on first use: %v", err)
	}
}

func TestModels(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	model := []byte("onnx model weights")
	data, models := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(models, "langid-lang-es.onnx"), model, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := func(size int) []byte {
		return fmt.Appendf(nil, "data: []\nmodels:\n"+
			"  - {name: langid-lang-es, file: langid-lang-es.onnx, version: \"1\", release: http://127.0.0.1:1/unused, size: %d, sha256: %s}\n"+
			"  - {name: absent, file: absent.onnx, version: \"1\", release: http://127.0.0.1:1/unused, size: 1, sha256: x}\n", size, hash(model))
	}
	s, err := LoadDirs(data, models, manifest(len(model)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.File("langid-lang-es"); err != nil || !bytes.Equal(got, model) {
		t.Errorf("model: %q %v", got, err)
	}
	if _, err := s.File("absent"); !errors.Is(err, ErrMissing) {
		t.Errorf("model not installed: %v", err)
	}
	if got := s.Installed(""); !slices.Equal(got, []string{"langid-lang-es"}) {
		t.Errorf("installed %v", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Load(models, manifest(len(model)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.File("langid-lang-es"); !errors.Is(err, ErrMissing) {
		t.Errorf("a model is never read from the data directory: %v", err)
	}
	if _, err := LoadDirs(data, models, manifest(len(model)+1), nil); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("start-up accepted a model of another size: %v", err)
	}
	installed, err := SnapshotDirs(data, models, manifest(len(model)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(models, "langid-lang-es.onnx")); err != nil {
		t.Fatal(err)
	}
	if got := installed.Check(); !slices.Equal(got, []string{"langid-lang-es.onnx: missing"}) {
		t.Errorf("health of a deleted model: %v", got)
	}
	if err := Store(model); err != nil {
		t.Fatal(err)
	}
	only := strings.SplitAfter(string(manifest(len(model))), "unused, size: "+fmt.Sprint(len(model))+", sha256: "+hash(model)+"}\n")[0]
	if err := InstallDirs(data, models, []byte(only)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(models, "langid-lang-es.onnx")); err != nil || !bytes.Equal(got, model) {
		t.Errorf("installed model: %q %v", got, err)
	}
	if entries, _ := os.ReadDir(data); len(entries) != 0 {
		t.Errorf("a model installed into the data directory: %v", entries)
	}
}

func TestManifestModels(t *testing.T) {
	for entry, ok := range map[string]bool{
		"models: [{name: m, file: m.onnx}]":                                  true,
		"models: [{name: m}]":                                                false,
		"models: [{name: m, file: a/m.onnx}]":                                false,
		"models: [{name: m, file: m.onnx, format: 1}]":                       false,
		"models: [{name: m, file: .m}]":                                      false,
		"data: [{name: m, file: m.wasm}]\nmodels: [{name: m, file: m.onnx}]": false,
	} {
		if _, err := ParseManifest([]byte(entry)); (err == nil) != ok {
			t.Errorf("%s: %v", entry, err)
		}
	}
}

func TestManifestDatabase(t *testing.T) {
	for entry, ok := range map[string]bool{
		"database: {postgres: 16}":                       true,
		"database: {postgres: 18, extensions: [vector]}": true,
		"database: {extensions: [vector]}":               false,
		"database: {postgres: 15}":                       false,
	} {
		if _, err := ParseManifest([]byte(entry)); (err == nil) != ok {
			t.Errorf("%s: %v", entry, err)
		}
	}
}
