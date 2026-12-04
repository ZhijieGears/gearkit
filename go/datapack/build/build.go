// Package build is the command line of a Gear's data package builder:
//
//	fetch <table> <sources dir>            download the sources the recipe offers today and record them in sources.json
//	build <table> <sources dir> <out dir>  build <table>.gpk from the recorded sources only (a provided table takes its columns and keys from the manifest)
//	csv <table> <file.csv> <out dir>       build a provided table from the project's CSV
//	release <table> <file.gpk>             check that the manifest lists the package, print its release notes
//	list <table> <file.gpk> <release url> <gear.yaml>
//	                                       write the package's version, release, size and sha256 into its data entry
//
// The sources dir is an archive: fetch replaces a file only when its bytes
// changed, and keeps the files the recipe no longer offers, so a table merged
// from a series of releases (a file per month) keeps the releases the source
// has since taken down.
package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

type Recipe struct {
	License string
	// Attribution is the notice the license requires wherever the data is used.
	Attribution string
	// Sources gives the files the source offers on the day, as file name in the
	// sources dir to the URL it comes from.
	Sources func(today time.Time) map[string]string
	// Build reads the recorded files, sorted by file name.
	Build func(sources *os.Root, recorded []datapack.Source) (datapack.Meta, []datapack.Row, error)
}

func Main(manifest []byte, recipes map[string]Recipe) {
	if err := Run(manifest, recipes, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func Run(manifest []byte, recipes map[string]Recipe, args []string, stdout io.Writer) error {
	usage := fmt.Errorf("usage: fetch <table> <sources dir> | build <table> <sources dir> <out dir> | csv <table> <file.csv> <out dir> | release <table> <file.gpk> | list <table> <file.gpk> <release url> <gear.yaml>")
	if len(args) < 3 {
		return usage
	}
	cmd, table := args[0], args[1]
	if cmd == "csv" {
		if len(args) != 4 {
			return usage
		}
		return fromCSV(manifest, table, args[2], args[3], stdout)
	}
	if cmd == "list" {
		if len(args) != 5 {
			return usage
		}
		return list(table, args[2], args[3], args[4])
	}
	if cmd == "release" {
		if len(args) != 3 {
			return usage
		}
		return release(manifest, table, args[2], stdout)
	}
	r, ok := recipes[table]
	if !ok {
		return fmt.Errorf("no recipe for table %q", table)
	}
	switch {
	case cmd == "fetch" && len(args) == 3:
		return fetch(r, args[2])
	case cmd == "build" && len(args) == 4:
		return build(manifest, table, r, args[2], args[3], stdout)
	}
	return usage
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

func build(manifest []byte, table string, r Recipe, dir, out string, stdout io.Writer) error {
	m, err := datapack.ParseManifest(manifest)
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
	meta, rows, err := r.Build(root, srcs)
	if err != nil {
		return err
	}
	for _, t := range m.Provided {
		if t.Name != table {
			continue
		}
		if meta.Columns != nil || meta.Keys != nil {
			return fmt.Errorf("%s is a provided table: its columns and keys come from the manifest, not the recipe", table)
		}
		meta.Columns, meta.Keys = t.Columns, t.Keys
	}
	meta.Name = table
	meta.Version = strings.ReplaceAll(latest, "-", ".")
	meta.License = r.License
	meta.Attribution = r.Attribution
	meta.Sources = srcs
	b, err := datapack.Build(meta, rows)
	if err != nil {
		return err
	}
	return write(table, meta.Version, b, out, stdout)
}

func fromCSV(manifest []byte, table, file, out string, stdout io.Writer) error {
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
		version := strings.ReplaceAll(time.Now().UTC().Format(time.DateOnly), "-", ".")
		b, err := datapack.FromCSV(t, version, f)
		if err != nil {
			return err
		}
		return write(table, version, b, out, stdout)
	}
	return fmt.Errorf("the manifest provides no table %q", table)
}

func release(manifest []byte, table, file string, stdout io.Writer) error {
	m, err := datapack.ParseManifest(manifest)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(m.Data, func(d datapack.Published) bool { return d.Name == table })
	if i < 0 {
		return fmt.Errorf("the manifest publishes no table %q", table)
	}
	d := m.Data[i]
	p, listed, err := published(table, file, d.Release)
	if err != nil {
		return err
	}
	if d != listed {
		return fmt.Errorf("the manifest lists %+v, the package is %+v: list the package the tests run with", d, listed)
	}
	var notes strings.Builder
	if p.Meta.Attribution != "" {
		fmt.Fprintf(&notes, "%s\n\n", p.Meta.Attribution)
	}
	fmt.Fprintf(&notes, "License: %s\n\nBuilt from the archived sources:\n\n", p.Meta.License)
	for _, s := range p.Meta.Sources {
		fmt.Fprintf(&notes, "- %s from %s, retrieved %s, sha256 %s\n", s.File, s.URL, s.Retrieved, s.SHA256)
	}
	_, err = io.WriteString(stdout, notes.String())
	return err
}

func readFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(filepath.Base(path))
}

func published(table, file, releaseURL string) (*datapack.Pack, datapack.Published, error) {
	b, err := readFile(file)
	if err != nil {
		return nil, datapack.Published{}, err
	}
	p, err := datapack.Parse(b)
	if err != nil {
		return nil, datapack.Published{}, err
	}
	return p, datapack.Published{
		Name: table, Format: datapack.Format, Version: p.Meta.Version, Release: releaseURL, Size: int64(len(b)), SHA256: sum(b),
		License: p.Meta.License, Attribution: p.Meta.Attribution,
	}, nil
}

func list(table, file, releaseURL, manifestFile string) error {
	_, listed, err := published(table, file, releaseURL)
	if err != nil {
		return err
	}
	old, err := readFile(manifestFile)
	if err != nil {
		return err
	}
	lines := strings.Split(string(old), "\n")
	start := slices.Index(lines, "  - name: "+table)
	if start < 0 {
		return fmt.Errorf("%s has no data entry \"  - name: %s\" in block style", manifestFile, table)
	}
	values := map[string]string{
		"version": strconv.Quote(listed.Version), "release": listed.Release,
		"size": strconv.FormatInt(listed.Size, 10), "sha256": listed.SHA256,
	}
	for i := start + 1; i < len(lines) && strings.HasPrefix(lines[i], "    "); i++ {
		key, _, ok := strings.Cut(strings.TrimSpace(lines[i]), ":")
		if v, set := values[key]; ok && set {
			lines[i] = "    " + key + ": " + v
			delete(values, key)
		}
	}
	if len(values) > 0 {
		return fmt.Errorf("%s: the data entry of %s lacks %v", manifestFile, table, slices.Sorted(maps.Keys(values)))
	}
	text := []byte(strings.Join(lines, "\n"))
	m, err := datapack.ParseManifest(text)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(m.Data, func(d datapack.Published) bool { return d.Name == table })
	if i < 0 || m.Data[i] != listed {
		return fmt.Errorf("%s: the data entry of %s does not match the package %+v (license and attribution come from the recipe)", manifestFile, table, listed)
	}
	root, err := os.OpenRoot(filepath.Dir(manifestFile))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.WriteFile(filepath.Base(manifestFile), text, 0o600)
}

func write(table, version string, b []byte, out string, stdout io.Writer) error {
	root, err := makeDir(out)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(table+".gpk", b, 0o600); err != nil {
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
