package datapack

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	m := strings.NewReplacer("RELEASE", srv.URL, "SIZE", "0", "SHA", hash(b)).Replace(manifest)
	dir := t.TempDir()
	s, err := Load(dir, []byte(m))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("colours"); !errors.Is(err, ErrMissing) {
		t.Fatalf("before install: %v", err)
	}
	if err := Install(dir, []byte(m)); err != nil {
		t.Fatal(err)
	}
	s, err = Load(dir, []byte(m))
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
	if _, err := Load(dir, []byte(m)); err == nil || !strings.Contains(err.Error(), "holds colours") {
		t.Fatalf("a file holding another table: %v", err)
	}
	bad := strings.NewReplacer("RELEASE", srv.URL, "SIZE", "0", "SHA", strings.Repeat("0", 64)).Replace(manifest)
	if err := Install(t.TempDir(), []byte(bad)); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("wrong sha256: %v", err)
	}
}
