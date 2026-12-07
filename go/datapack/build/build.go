// Package build is the command line of a Gear's data package builder:
//
//	fetch <table> <sources dir>                       download the sources the recipe offers today and record them in sources.json
//	build <table> <sources dir> <out dir> [<version>] build the table's packages from the recorded sources only: <table>.gpk, or one
//	                                                  package per unit of a split table (a provided table takes its columns and keys from the manifest)
//	build <name> <out dir>                            build a raw file (Recipe.File) from its pinned inputs and check its sha256
//	csv <table> <file.csv> <out dir> [<version>]      build a provided table from the project's CSV
//	release <table> <file.gpk | dir>                  check that the manifest lists the package (or every package of the table in dir), print the release notes
//	list <table> <dir> <repository url> <gear.yaml>   write the data entries of the table's packages in dir into gear.yaml
//
// The sources dir is the archive of what a build reads: fetch replaces a file
// only when its bytes changed and removes the files the recipe no longer offers.
//
// A table's version is the latest retrieval date, 2026.12.06 (today's date for csv); when that version is released
// and the sources change again the same day, the version is given as 2026.12.06.<n>, n from 2 (launchpad
// docs/platform/gears.md section 3.3). Without a version, build takes the manifest's version of the table when it
// is such a same-day version of the sources' date, so a rebuild gives the listed packages. It is distinct from the tag data/<table>/<version>+<n>, which adds packages
// built from the same sources to a released version.
package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-faster/yaml"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

type Recipe struct {
	License string
	// Attribution is the notice the license requires wherever the data is used.
	Attribution string
	// Sources gives the files the source offers on the day, as file name in the
	// sources dir to the URL it comes from.
	Sources func(today time.Time) map[string]string
	// Snapshot marks a table asked only about now (launchpad docs/platform/gears.md
	// section 3.3): the latest period of the source, every row without a period,
	// lookups take no date.
	Snapshot bool
	// Updates is how often the source publishes, an ISO 8601 duration such as P1Y or P3M (launchpad
	// docs/platform/gears.md section 3.3); empty when it publishes on no schedule. Packages and the manifest carry
	// it, and a package is stale once that period has passed since its version date (datapack.Stale). Build may
	// set Meta.Covers, the last date the source says its content is valid for. A split table gives it per unit in
	// Package, since each country's or language's source keeps its own schedule.
	Updates string
	// Build reads the recorded files, sorted by file name.
	Build func(sources *os.Root, recorded []datapack.Source) (datapack.Meta, []datapack.Row, error)
	// Units splits a table whose content differs by country or language into one package per unit
	// (launchpad docs/platform/gears.md section 3.3): country-<CC>, lang-<language> or common, each described
	// by Unit instead of License, Attribution, Updates and Build.
	Units []string
	Unit  func(unit string) Package
	// File builds a raw file released like a package instead of a table (launchpad docs/platform/gears.md
	// section 3.3); the other fields stay empty.
	File *File
}

// File is a raw file such as a library compiled to WebAssembly: built from inputs pinned by sha256 (sources and
// toolchain), it must come out with SHA256 on every build.
type File struct {
	// Name is the released file, e.g. zxing.wasm; Version the upstream version, the tag is data/<table>/<Version>.
	Name, Version        string
	License, Attribution string
	Inputs               []Input
	// Build gets the downloaded inputs of this platform by name and writes the file to out.
	Build  func(inputs map[string]string, out string) error
	SHA256 string
}

// Input is downloaded from URL and checked against SHA256; Platform (GOOS/GOARCH) limits it to one platform,
// as a toolchain's release archive is.
type Input struct {
	Name, URL, SHA256, Platform string
}

// Package is the package of one unit of a split table. Files are the recorded files it is built from and
// lists as its sources, all of them when nil.
type Package struct {
	License     string
	Attribution string
	// Updates is the unit's source's publishing period, as Recipe.Updates.
	Updates string
	Files   []string
	Build   func(sources *os.Root, recorded []datapack.Source) (datapack.Meta, []datapack.Row, error)
}

type spec struct {
	name string
	Package
}

func packages(table string, r Recipe) ([]spec, error) {
	if len(r.Units) == 0 {
		return []spec{{table, Package{License: r.License, Attribution: r.Attribution, Updates: r.Updates, Build: r.Build}}}, nil
	}
	if r.Build != nil || r.License != "" || r.Attribution != "" || r.Updates != "" || r.Unit == nil {
		return nil, fmt.Errorf("table %s has units: describe each with Unit, not License, Attribution, Updates and Build", table)
	}
	out := make([]spec, 0, len(r.Units))
	for _, u := range slices.Sorted(slices.Values(r.Units)) {
		if err := datapack.CheckUnit(u); err != nil {
			return nil, fmt.Errorf("table %s: %w", table, err)
		}
		out = append(out, spec{table + "-" + u, r.Unit(u)})
	}
	return out, nil
}

func Main(manifest []byte, recipes map[string]Recipe) {
	if err := Run(manifest, recipes, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func Run(manifest []byte, recipes map[string]Recipe, args []string, stdout io.Writer) error {
	usage := fmt.Errorf("usage: fetch <table> <sources dir> | build <table> <sources dir> <out dir> [<version>] | build <name> <out dir> | csv <table> <file.csv> <out dir> [<version>] | release <table> <file.gpk | dir> | list <table> <dir> <repository url> <gear.yaml>")
	if len(args) < 3 {
		return usage
	}
	cmd, table := args[0], args[1]
	if cmd == "csv" {
		if len(args) != 4 && len(args) != 5 {
			return usage
		}
		return fromCSV(manifest, table, args[2], args[3], optional(args, 4), stdout)
	}
	r, ok := recipes[table]
	file := ok && r.File != nil
	switch {
	case cmd == "release" && len(args) == 3 && file:
		return releaseFile(manifest, table, *r.File, args[2], stdout)
	case cmd == "release" && len(args) == 3:
		return release(manifest, table, args[2], stdout)
	case cmd == "list" && len(args) == 5 && file:
		return listFile(table, *r.File, args[2], args[3], args[4])
	case cmd == "list" && len(args) == 5:
		return list(table, args[2], args[3], args[4])
	case cmd == "release" || cmd == "list":
		return usage
	case !ok:
		return fmt.Errorf("no recipe for table %q", table)
	case file && cmd == "build" && len(args) == 3:
		return buildFile(table, *r.File, args[2], stdout)
	case file:
		return fmt.Errorf("%s is a raw file pinned by its recipe: build <name> <out dir> downloads its inputs and builds it", table)
	}
	switch {
	case cmd == "fetch" && len(args) == 3:
		return fetch(r, args[2])
	case cmd == "build" && (len(args) == 4 || len(args) == 5):
		return build(manifest, table, r, args[2], args[3], optional(args, 4), stdout)
	}
	return usage
}

func optional(args []string, i int) string {
	if len(args) > i {
		return args[i]
	}
	return ""
}

// sameDay reports whether suffix is ".<n>" with n a number from 2 written without leading zeros. It is a hand
// parser because a package-level regexp allocates at init in every Gear that imports this package.
func sameDay(suffix string) bool {
	n, ok := strings.CutPrefix(suffix, ".")
	if !ok || n == "" || n[0] == '0' || n == "1" {
		return false
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func dataVersion(date, given string) (string, error) {
	version := strings.ReplaceAll(date, "-", ".")
	if given == "" || given == version {
		return version, nil
	}
	if n, ok := strings.CutPrefix(given, version); ok && sameDay(n) {
		return given, nil
	}
	return "", fmt.Errorf("version %q: the sources give %s, or %s.<n> with n from 2 when %s is released and the sources changed the same day", given, version, version, version)
}

// listedSameDay is the version the manifest lists for the table when it is a same-day version of the sources' date,
// so that a build without a version gives the released packages again.
func listedSameDay(m datapack.Manifest, table, date string) string {
	for _, d := range m.Data {
		if datapack.OfTable(d.Name, table) {
			if v, err := dataVersion(date, d.Version); err == nil {
				return v
			}
		}
	}
	return ""
}

func makeDir(path string) (*os.Root, error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	if err := parent.MkdirAll(filepath.Base(path), 0o750); err != nil {
		return nil, err
	}
	return parent.OpenRoot(filepath.Base(path))
}

func fetch(r Recipe, dir string) error {
	root, err := makeDir(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	srcs, err := recorded(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	now := time.Now().UTC()
	got := map[string][]byte{}
	offered := r.Sources(now)
	for file, url := range offered {
		if got[file], err = download(url); err != nil {
			return err
		}
	}
	for file, b := range got {
		url := offered[file]
		i := slices.IndexFunc(srcs, func(s datapack.Source) bool { return s.File == file })
		if i >= 0 && srcs[i].URL == url && srcs[i].SHA256 == sum(b) {
			continue
		}
		if err := root.WriteFile(file, b, 0o600); err != nil {
			return err
		}
		rec := datapack.Source{File: file, URL: url, Retrieved: now.Format(time.DateOnly), SHA256: sum(b)}
		if i >= 0 {
			srcs[i] = rec
		} else {
			srcs = append(srcs, rec)
		}
	}
	var kept []datapack.Source
	for _, s := range srcs {
		if _, ok := offered[s.File]; ok {
			kept = append(kept, s)
		} else if err := root.Remove(s.File); err != nil {
			return err
		}
	}
	srcs = kept
	slices.SortFunc(srcs, func(a, b datapack.Source) int { return strings.Compare(a.File, b.File) })
	j, err := json.MarshalIndent(srcs, "", " ")
	if err != nil {
		return err
	}
	return root.WriteFile("sources.json", append(j, '\n'), 0o600)
}

func download(url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", datapack.UserAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

func recorded(root *os.Root) ([]datapack.Source, error) {
	j, err := root.ReadFile("sources.json")
	if err != nil {
		return nil, err
	}
	var srcs []datapack.Source
	if err := json.Unmarshal(j, &srcs); err != nil {
		return nil, fmt.Errorf("sources.json: %w", err)
	}
	return srcs, nil
}

func build(manifest []byte, table string, r Recipe, dir, out, given string, stdout io.Writer) error {
	m, err := datapack.ParseManifest(manifest)
	if err != nil {
		return err
	}
	specs, err := packages(table, r)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	srcs, err := recorded(root)
	if err != nil {
		return err
	}
	latest := ""
	for _, s := range srcs {
		b, err := root.ReadFile(s.File)
		if err != nil {
			return err
		}
		if sum(b) != s.SHA256 {
			return fmt.Errorf("%s does not match the sha256 in sources.json", s.File)
		}
		latest = max(latest, s.Retrieved)
	}
	if given == "" {
		given = listedSameDay(m, table, latest)
	}
	version, err := dataVersion(latest, given)
	if err != nil {
		return err
	}
	for _, p := range specs {
		used := srcs
		if p.Files != nil {
			used = nil
			for _, f := range slices.Sorted(slices.Values(p.Files)) {
				i := slices.IndexFunc(srcs, func(s datapack.Source) bool { return s.File == f })
				if i < 0 {
					return fmt.Errorf("%s: %s is not recorded in sources.json", p.name, f)
				}
				used = append(used, srcs[i])
			}
		}
		meta, rows, err := p.Build(root, used)
		if err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
		if meta.Updates != "" {
			return fmt.Errorf("%s: the update period comes from the recipe's or the unit's Updates, not Build", p.name)
		}
		for _, t := range m.Provided {
			if t.Name != p.name {
				continue
			}
			if meta.Columns != nil || meta.Keys != nil {
				return fmt.Errorf("%s is a provided table: its columns and keys come from the manifest, not the recipe", table)
			}
			meta.Columns, meta.Keys = t.Columns, t.Keys
		}
		meta.Name = p.name
		meta.Version = version
		meta.License = p.License
		meta.Attribution = p.Attribution
		meta.Snapshot = r.Snapshot
		meta.Updates = p.Updates
		meta.Sources = used
		b, err := datapack.Build(meta, rows)
		if err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
		if err := write(p.name, version, b, out, stdout); err != nil {
			return err
		}
	}
	return nil
}

func fromCSV(manifest []byte, table, file, out, given string, stdout io.Writer) error {
	m, err := datapack.ParseManifest(manifest)
	if err != nil {
		return err
	}
	for _, t := range m.Provided {
		if t.Name != table {
			continue
		}
		root, err := os.OpenRoot(filepath.Dir(file))
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()
		f, err := root.Open(filepath.Base(file))
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		version, err := dataVersion(time.Now().UTC().Format(time.DateOnly), given)
		if err != nil {
			return err
		}
		b, err := datapack.FromCSV(t, version, f)
		if err != nil {
			return err
		}
		return write(table, version, b, out, stdout)
	}
	return fmt.Errorf("the manifest provides no table %q", table)
}

// release checks the package file, or every package of the table in a directory, against the manifest:
// each listed exactly as built, none of the table's listed packages missing.
func release(manifest []byte, table, path string, stdout io.Writer) error {
	m, err := datapack.ParseManifest(manifest)
	if err != nil {
		return err
	}
	dir, names := path, []string(nil)
	name, single := strings.CutSuffix(filepath.Base(path), ".gpk")
	if single {
		dir, names = filepath.Dir(path), []string{name}
		if name != table {
			return fmt.Errorf("%s is not the package of table %s", path, table)
		}
	} else {
		for _, d := range m.Data {
			if datapack.OfTable(d.Name, table) {
				names = append(names, d.Name)
			}
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("the manifest publishes no table %q", table)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if !single {
		entries, err := fs.ReadDir(root.FS(), ".")
		if err != nil {
			return err
		}
		for _, e := range entries {
			n, ok := strings.CutSuffix(e.Name(), ".gpk")
			if ok && datapack.OfTable(n, table) && !slices.Contains(names, n) {
				return fmt.Errorf("the manifest does not list %s: list every package the tests run with", n)
			}
		}
	}
	var packs []*datapack.Pack
	for _, name := range names {
		i := slices.IndexFunc(m.Data, func(d datapack.Published) bool { return d.Name == name })
		if i < 0 {
			return fmt.Errorf("the manifest publishes no table %q", name)
		}
		d := m.Data[i]
		b, err := root.ReadFile(name + ".gpk")
		if err != nil {
			return err
		}
		p, err := datapack.Parse(b)
		if err != nil {
			return err
		}
		listed := datapack.Published{
			Name: name, Format: datapack.Format, Version: p.Meta.Version, Release: d.Release, Size: int64(len(b)), SHA256: sum(b),
			License: p.Meta.License, Attribution: p.Meta.Attribution, Updates: p.Meta.Updates,
		}
		if d != listed {
			return fmt.Errorf("the manifest lists %+v, the package is %+v: list the package the tests run with", d, listed)
		}
		packs = append(packs, p)
	}
	_, err = io.WriteString(stdout, notes(packs))
	return err
}

// notes gives each attribution and license once, with the packages it covers when there are several, then
// every source once.
func notes(packs []*datapack.Pack) string {
	type terms struct{ license, attribution string }
	var order []terms
	covers := map[terms][]string{}
	sources := map[datapack.Source]bool{}
	for _, p := range packs {
		t := terms{p.Meta.License, p.Meta.Attribution}
		if covers[t] == nil {
			order = append(order, t)
		}
		covers[t] = append(covers[t], p.Meta.Name)
		for _, s := range p.Meta.Sources {
			sources[s] = true
		}
	}
	var b strings.Builder
	for _, t := range order {
		if len(packs) > 1 {
			fmt.Fprintf(&b, "%s:\n\n", strings.Join(covers[t], ", "))
		}
		if t.attribution != "" {
			fmt.Fprintf(&b, "%s\n\n", t.attribution)
		}
		fmt.Fprintf(&b, "License: %s\n\n", t.license)
	}
	b.WriteString("Built from the archived sources:\n\n")
	for _, s := range slices.SortedFunc(maps.Keys(sources), func(a, b datapack.Source) int { return strings.Compare(a.File, b.File) }) {
		fmt.Fprintf(&b, "- %s from %s, retrieved %s, sha256 %s\n", s.File, s.URL, s.Retrieved, s.SHA256)
	}
	return b.String()
}

// list writes one data entry per package of the table in dir into the manifest file, in place of the
// table's entries there; the rest of the file stays as it is.
func list(table, dir, repository, manifestFile string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var listed []datapack.Published
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".gpk")
		if !ok || !datapack.OfTable(name, table) {
			continue
		}
		b, err := root.ReadFile(e.Name())
		if err != nil {
			return err
		}
		p, err := datapack.Parse(b)
		if err != nil {
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
		if len(listed) > 0 && listed[0].Version != p.Meta.Version {
			return fmt.Errorf("%s has version %s, %s has %s: one tag releases one version", e.Name(), p.Meta.Version, listed[0].Name, listed[0].Version)
		}
		listed = append(listed, datapack.Published{
			Name: name, Format: datapack.Format, Version: p.Meta.Version,
			Release: strings.TrimSuffix(repository, "/") + "/releases/download/data/" + table + "/" + p.Meta.Version + "/" + name + ".gpk",
			Size:    int64(len(b)), SHA256: sum(b), License: p.Meta.License, Attribution: p.Meta.Attribution,
			Updates: p.Meta.Updates,
		})
	}
	if len(listed) == 0 {
		return fmt.Errorf("%s holds no package of table %s", dir, table)
	}
	var block []string
	for _, d := range listed {
		block = append(block, "  - name: "+d.Name, "    format: "+strconv.Itoa(d.Format), "    version: "+strconv.Quote(d.Version),
			"    release: "+d.Release, "    size: "+strconv.FormatInt(d.Size, 10), "    sha256: "+d.SHA256,
			"    license: "+d.License, "    attribution: "+strconv.Quote(d.Attribution))
		if d.Updates != "" {
			block = append(block, "    updates: "+d.Updates)
		}
	}
	mroot, err := os.OpenRoot(filepath.Dir(manifestFile))
	if err != nil {
		return err
	}
	defer func() { _ = mroot.Close() }()
	old, err := mroot.ReadFile(filepath.Base(manifestFile))
	if err != nil {
		return err
	}
	text, err := replaceEntries(string(old), table, block)
	if err != nil {
		return fmt.Errorf("%s: %w", manifestFile, err)
	}
	m, err := datapack.ParseManifest([]byte(text))
	if err != nil {
		return err
	}
	var got []datapack.Published
	for _, d := range m.Data {
		if datapack.OfTable(d.Name, table) {
			got = append(got, d)
		}
	}
	if !slices.Equal(got, listed) {
		return fmt.Errorf("%s: the rewritten data entries do not read back as the packages", manifestFile)
	}
	return mroot.WriteFile(filepath.Base(manifestFile), []byte(text), 0o600)
}

// replaceEntries swaps the table's entries of the top-level data list (block style, or data: []) for block.
func replaceEntries(text, table string, block []string) (string, error) {
	lines := strings.Split(text, "\n")
	start := slices.IndexFunc(lines, func(l string) bool { return l == "data:" || l == "data: []" })
	if start < 0 {
		return "", errors.New("no top-level data list")
	}
	if lines[start] == "data: []" {
		return strings.Join(slices.Concat(lines[:start], []string{"data:"}, block, lines[start+1:]), "\n"), nil
	}
	out := slices.Clone(lines[:start+1])
	at := -1
	i := start + 1
	for i < len(lines) && strings.HasPrefix(lines[i], "  - ") {
		j := i + 1
		for j < len(lines) && strings.HasPrefix(lines[j], "    ") {
			j++
		}
		var entry []struct {
			Name string `yaml:"name"`
		}
		if err := yaml.Unmarshal([]byte(strings.Join(lines[i:j], "\n")), &entry); err != nil || len(entry) != 1 {
			return "", fmt.Errorf("data entry at line %d is not one block-style entry", i+1)
		}
		if datapack.OfTable(entry[0].Name, table) {
			if at < 0 {
				at = len(out)
			}
		} else {
			out = append(out, lines[i:j]...)
		}
		i = j
	}
	if at < 0 {
		at = len(out)
	}
	out = slices.Concat(out[:at], block, out[at:], lines[i:])
	return strings.Join(out, "\n"), nil
}

func write(table, version string, b []byte, out string, stdout io.Writer) error {
	root, err := makeDir(out)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := datapack.WriteFile(root, table+".gpk", b); err != nil {
		return err
	}
	if err := datapack.Store(b); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s %s size %d sha256 %s\n", table, version, len(b), sum(b))
	return err
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
