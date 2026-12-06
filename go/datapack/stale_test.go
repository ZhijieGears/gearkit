package datapack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func date(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestStaleOnceTheUpdatePeriodHasPassedSinceRetrieval(t *testing.T) {
	for _, c := range []struct {
		version, updates, on string
		stale                bool
	}{
		{"2026.01.05", "P1Y", "2027.01.04", false},
		{"2026.01.05", "P1Y", "2027.01.05", true},
		{"2026.01.05.3", "P1Y", "2027.01.05", true},
		{"2026.01.31", "P1M", "2026.03.02", false},
		{"2026.01.31", "P1M", "2026.03.03", true},
		{"2026.12.01", "P2W", "2026.12.14", false},
		{"2026.12.01", "P2W", "2026.12.15", true},
		{"2026.12.01", "P1Y6M10D", "2028.06.11", true},
		{"2026.12.01", "P1Y6M10D", "2028.06.10", false},
		{"2020.01.01", "", "2099.01.01", false},
	} {
		on := date(strings.ReplaceAll(c.on, ".", "-"))
		got, err := Stale(c.version, c.updates, on)
		if err != nil || got != c.stale {
			t.Errorf("Stale(%s, %s, %s) = %v, %v; want %v", c.version, c.updates, c.on, got, err, c.stale)
		}
	}
}

func TestStaleRefusesWhatIsNotAPeriodOrADate(t *testing.T) {
	for _, c := range []struct{ version, updates string }{
		{"2026.01.05", "P"},
		{"2026.01.05", "P0Y"},
		{"2026.01.05", "1Y"},
		{"2026.01.05", "PT1H"},
		{"2026.01.05", "P1D1Y"},
		{"v3.2", "P1Y"},
		{"2026.13.05", "P1Y"},
		{"2026.01.05-2", "P1Y"},
	} {
		if _, err := Stale(c.version, c.updates, time.Time{}); err == nil {
			t.Errorf("Stale(%q, %q) took it", c.version, c.updates)
		}
	}
}

func TestBuildRefusesABadUpdatePeriodOrCoversDate(t *testing.T) {
	meta := Meta{Name: "colours", Version: "2026.12.04", Columns: []string{"code"}, Keys: map[string][]string{"code": {"code"}}}
	for _, m := range []Meta{
		{Updates: "P1X"}, {Covers: "2026.12.31"}, {Version: "v1", Updates: "P1Y"},
	} {
		bad := meta
		bad.Updates, bad.Covers = m.Updates, m.Covers
		if m.Version != "" {
			bad.Version = m.Version
		}
		if _, err := Build(bad, nil); err == nil {
			t.Errorf("Build took updates %q, covers %q, version %q", bad.Updates, bad.Covers, bad.Version)
		}
	}
	good := meta
	good.Updates, good.Covers = "P1Y", "2027-12-31"
	b, err := Build(good, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if p.Meta.Updates != "P1Y" || p.Meta.Covers != "2027-12-31" || !p.Stale(date("2027-12-04")) || p.Stale(date("2027-12-03")) {
		t.Errorf("read back %+v", p.Meta)
	}
}

func TestManifestUpdatePeriods(t *testing.T) {
	m, err := ParseManifest([]byte("data:\n  - {name: holidays, format: 1, version: \"2026.01.05\", release: x, size: 1, sha256: x, license: x, attribution: x, updates: P1Y}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !m.Data[0].Stale(date("2027-01-05")) || m.Data[0].Stale(date("2027-01-04")) {
		t.Errorf("holidays listed as %+v", m.Data[0])
	}
	for _, y := range []string{
		"data:\n  - {name: holidays, format: 1, version: \"2026.01.05\", updates: P1Q}\n",
		"data:\n  - {name: zxing, file: zxing.wasm, version: \"2.1.0\", updates: P1Y}\n",
		"models:\n  - {name: m, file: m.onnx, version: \"2026.01.05\", updates: P1Y}\n",
	} {
		if _, err := ParseManifest([]byte(y)); err == nil {
			t.Errorf("took %s", y)
		}
	}
}

func TestInstalledListsStalePackagesOnly(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"holidays.gpk", "rates.gpk"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := []byte("data:\n" +
		"  - {name: holidays, format: 1, version: \"2026.01.05\", size: 1, updates: P1Y}\n" +
		"  - {name: rates, format: 1, version: \"2026.12.20\", size: 1, updates: P1M}\n" +
		"  - {name: absent, format: 1, version: \"2020.01.01\", size: 1, updates: P1D}\n" +
		"  - {name: words, format: 1, version: \"2020.01.01\", size: 1}\n")
	in, err := Snapshot(dir, manifest)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"holidays: version 2026.01.05, the source publishes every P1Y"}
	if got := in.Stale(date("2027-01-10")); !slices.Equal(got, want) {
		t.Errorf("stale on 2027-01-10: %v", got)
	}
	if got := in.Stale(date("2026-12-31")); got != nil {
		t.Errorf("stale on 2026-12-31: %v", got)
	}
}
