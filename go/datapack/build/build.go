// Package build is the command line of a Gear's data package builder:
//
//	fetch <table> <sources dir>            download the official sources and record them in sources.json
//	build <table> <sources dir> <out dir>  build <table>.gpk from the recorded sources only (a provided table takes its columns and keys from the manifest)
//	csv <table> <file.csv> <out dir>       build a provided table from the project's CSV
package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

type Recipe struct {
	License string
	// Sources maps the file name in the sources dir to the URL it comes from.
	Sources map[string]string
	Build   func(sources *os.Root) (datapack.Meta, []datapack.Row, error)
}

func Main(manifest []byte, recipes map[string]Recipe) {
	if err := Run(manifest, recipes, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func Run(manifest []byte, recipes map[string]Recipe, args []string, stdout io.Writer) error {
	usage := fmt.Errorf("usage: fetch <table> <sources dir> | build <table> <sources dir> <out dir> | csv <table> <file.csv> <out dir>")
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
	today := time.Now().UTC().Format(time.DateOnly)
	files := make([]string, 0, len(r.Sources))
	for f := range r.Sources {
		files = append(files, f)
	}
	sort.Strings(files)
	var srcs []datapack.Source
	for _, file := range files {
		url := r.Sources[file]
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", datapack.UserAgent)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s: %s", url, resp.Status)
		}
		if err := root.WriteFile(file, b, 0o600); err != nil {
			return err
		}
		srcs = append(srcs, datapack.Source{URL: url, Retrieved: today, SHA256: sum(b)})
	}
	j, err := json.MarshalIndent(srcs, "", " ")
	if err != nil {
		return err
	}
	return root.WriteFile("sources.json", append(j, '\n'), 0o600)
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
	j, err := root.ReadFile("sources.json")
	if err != nil {
		return err
	}
	var srcs []datapack.Source
	if err := json.Unmarshal(j, &srcs); err != nil {
		return fmt.Errorf("sources.json: %w", err)
	}
	if len(srcs) != len(r.Sources) {
		return fmt.Errorf("sources.json records %d sources, the recipe has %d", len(srcs), len(r.Sources))
	}
	latest := ""
	for _, s := range srcs {
		file := ""
		for f, u := range r.Sources {
			if u == s.URL {
				file = f
			}
		}
		if file == "" {
			return fmt.Errorf("sources.json: %s is not a source of the recipe", s.URL)
		}
		b, err := root.ReadFile(file)
		if err != nil {
			return err
		}
		if sum(b) != s.SHA256 {
			return fmt.Errorf("%s does not match the sha256 in sources.json", file)
		}
		latest = max(latest, s.Retrieved)
	}
	meta, rows, err := r.Build(root)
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
