package datapack

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-faster/yaml"
)

// Published is a data package, or with File a raw file released the same way (launchpad docs/platform/gears.md
// section 3.3): installed as File, not <name>.gpk, and without a format.
type Published struct {
	Name        string `yaml:"name"`
	File        string `yaml:"file,omitempty"`
	Format      int    `yaml:"format,omitempty"`
	Version     string `yaml:"version"`
	Release     string `yaml:"release"`
	Size        int64  `yaml:"size"`
	SHA256      string `yaml:"sha256"`
	License     string `yaml:"license"`
	Attribution string `yaml:"attribution"`
	Updates     string `yaml:"updates,omitempty"`
}

func (d Published) FileName() string {
	if d.File != "" {
		return d.File
	}
	return d.Name + ".gpk"
}

type Provided struct {
	Name    string              `yaml:"name"`
	Format  int                 `yaml:"format"`
	Columns []string            `yaml:"columns"`
	Keys    map[string][]string `yaml:"keys"`
}

// Manifest is what gearkit reads of a Gear's gear.yaml. Models are released like raw files and loaded like them, but
// installed in their own directory (launchpad docs/platform/gears.md section 3.3: setup's .gears/models/<Gear>).
type Manifest struct {
	Data     []Published `yaml:"data"`
	Provided []Provided  `yaml:"provided"`
	Models   []Published `yaml:"models"`
	Needs    []Need      `yaml:"needs"`
	Database *Database   `yaml:"database"`
}

// Database is there when the Gear stores data in the schema gear_<name> of the project's PostgreSQL (launchpad
// gears/README.md section 2.2): the lowest major version it runs on and the extensions its migrations create.
type Database struct {
	Postgres   int      `yaml:"postgres"`
	Extensions []string `yaml:"extensions"`
}

const oldestPostgres = 16

// Need is a Gear this one calls, with the major version of its contract (launchpad docs/platform/gears.md section 2.2).
type Need struct {
	Gear  string `yaml:"gear"`
	Major int    `yaml:"major"`
}

func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("manifest: %w", err)
	}
	for _, d := range m.Data {
		switch {
		case d.File != "" && (d.Format != 0 || d.File != filepath.Base(d.File) || strings.HasSuffix(d.File, ".gpk") || strings.HasPrefix(d.File, ".")):
			return m, fmt.Errorf("manifest: data file %s: file must be a plain file name, not .gpk, and has no format", d.Name)
		case d.File == "" && d.Format != Format:
			return m, fmt.Errorf("manifest: data package %s has format %d, gearkit reads %d", d.Name, d.Format, Format)
		}
		if err := checkUpdates(d.Version, d.Updates, ""); err != nil {
			return m, fmt.Errorf("manifest: data %s: %w", d.Name, err)
		}
	}
	for _, p := range m.Provided {
		if p.Format != Format {
			return m, fmt.Errorf("manifest: provided table %s has format %d, gearkit reads %d", p.Name, p.Format, Format)
		}
	}
	for _, d := range m.Models {
		if d.Updates != "" {
			return m, fmt.Errorf("manifest: model %s has an upstream version, not a retrieval date: it takes no update period", d.Name)
		}
		if d.File == "" || d.Format != 0 || d.File != filepath.Base(d.File) || strings.HasPrefix(d.File, ".") {
			return m, fmt.Errorf("manifest: model %s needs a plain file name and has no format", d.Name)
		}
	}
	if m.Database != nil && m.Database.Postgres < oldestPostgres {
		return m, fmt.Errorf("manifest: database.postgres is %d: give the lowest major version the Gear runs on, %d or later", m.Database.Postgres, oldestPostgres)
	}
	names := map[string]bool{}
	for _, n := range m.unitNames() {
		if names[n] {
			return m, fmt.Errorf("manifest: %s is listed twice among data, provided and models", n)
		}
		names[n] = true
	}
	return m, nil
}

func (m Manifest) unitNames() []string {
	var out []string
	for _, d := range slices.Concat(m.Data, m.Models) {
		out = append(out, d.Name)
	}
	for _, p := range m.Provided {
		out = append(out, p.Name)
	}
	return out
}

var (
	ErrMissing = errors.New("data package is not installed")
	ErrUnknown = errors.New("no such data package")
)

// Set is the packages, raw files and models a Gear reads: each listed one is a unit that opens once, at Load or, for
// those lazy reports, on first use (launchpad docs/platform/performance.md section 2). A released unit whose
// file has another size than the manifest gives fails to open: setup checked its sha256 when it installed it, so a
// size that differs means the file was replaced or damaged since; comparing the size costs no hashing.
type Set struct {
	mu    sync.Mutex
	units map[string]*unit
}

type unit struct {
	dir       string
	file      string
	raw       bool
	size      int64
	installed bool
	once      sync.Once
	pack      *Pack
	data      *Raw
	err       error
}

func Load(dir string, manifest []byte, lazy func(name string) bool) (*Set, error) {
	return LoadDirs(dir, "", manifest, lazy)
}

func LoadDirs(dataDir, modelDir string, manifest []byte, lazy func(name string) bool) (*Set, error) {
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, err
	}
	s := &Set{units: map[string]*unit{}}
	for _, d := range m.Data {
		s.units[d.Name] = &unit{dir: dataDir, file: d.FileName(), raw: d.File != "", size: d.Size}
	}
	for _, p := range m.Provided {
		s.units[p.Name] = &unit{dir: dataDir, file: p.Name + ".gpk", size: -1}
	}
	for _, d := range m.Models {
		s.units[d.Name] = &unit{dir: modelDir, file: d.File, raw: true, size: d.Size}
	}
	names := slices.Sorted(maps.Keys(s.units))
	for _, n := range names {
		u := s.units[n]
		if u.dir == "" {
			continue
		}
		switch _, err := os.Stat(filepath.Join(u.dir, u.file)); {
		case err == nil:
			u.installed = true
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("data %s: %w", n, err)
		}
	}
	for _, n := range names {
		if !s.units[n].installed || lazy != nil && lazy(n) {
			continue
		}
		if err := s.Open(n); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Set) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for _, u := range s.units {
		if u.pack != nil {
			errs = append(errs, u.pack.Close())
			u.pack = nil
		}
		if u.data != nil {
			errs = append(errs, u.data.Close())
			u.data = nil
		}
	}
	return errors.Join(errs...)
}

func (s *Set) unit(name string) (*unit, error) {
	u, ok := s.units[name]
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: %s", ErrUnknown, name)
	case !u.installed:
		return nil, fmt.Errorf("%w: %s", ErrMissing, name)
	}
	u.once.Do(func() {
		if u.raw {
			r, err := OpenRaw(u.dir, u.file)
			if err != nil {
				u.err = fmt.Errorf("data file %s: %w", name, err)
				return
			}
			if err := u.checkSize(len(r.Bytes())); err != nil {
				_ = r.Close()
				u.err = fmt.Errorf("data file %s: %w", name, err)
				return
			}
			s.mu.Lock()
			u.data = r
			s.mu.Unlock()
			return
		}
		p, err := Open(u.dir, u.file)
		if err == nil {
			if err = u.checkSize(len(p.mapped.b)); err != nil {
				_ = p.Close()
			}
		}
		switch {
		case err != nil:
			u.err = fmt.Errorf("data package %s: %w", name, err)
		case p.Meta.Name != name:
			_ = p.Close()
			u.err = fmt.Errorf("data package %s holds %s", u.file, p.Meta.Name)
		default:
			s.mu.Lock()
			u.pack = p
			s.mu.Unlock()
		}
	})
	return u, u.err
}

func (u *unit) checkSize(n int) error {
	if u.size >= 0 && int64(n) != u.size {
		return fmt.Errorf("%s has %d bytes, the manifest %d", u.file, n, u.size)
	}
	return nil
}

func (s *Set) Open(name string) error {
	_, err := s.unit(name)
	return err
}

func (s *Set) Get(name string) (*Pack, error) {
	u, err := s.unit(name)
	if err != nil {
		return nil, err
	}
	if u.raw {
		return nil, fmt.Errorf("data %s is a raw file: read it with File", name)
	}
	return u.pack, nil
}

func (s *Set) File(name string) ([]byte, error) {
	u, err := s.unit(name)
	if err != nil {
		return nil, err
	}
	if !u.raw {
		return nil, fmt.Errorf("data %s is a package: read it with Get", name)
	}
	return u.data.Bytes(), nil
}

func (s *Set) Installed(prefix string) []string {
	var out []string
	for n, u := range s.units {
		if u.installed && strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func Install(dir string, manifest []byte) error {
	m, err := ParseManifest(manifest)
	if err != nil {
		return err
	}
	return install(dir, m.Data)
}

func InstallDirs(dataDir, modelDir string, manifest []byte) error {
	m, err := ParseManifest(manifest)
	if err != nil {
		return err
	}
	if len(m.Models) > 0 && modelDir == "" {
		return errors.New("the manifest lists models: give the models directory")
	}
	if err := install(dataDir, m.Data); err != nil {
		return err
	}
	return install(modelDir, m.Models)
}

func install(dir string, files []Published) error {
	if len(files) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, d := range files {
		name := d.FileName()
		if b, err := root.ReadFile(name); err == nil && hash(b) == d.SHA256 {
			continue
		}
		path, err := Fetch(d.Release, d.SHA256)
		if err != nil {
			return fmt.Errorf("data package %s: %w", d.Name, err)
		}
		cache, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return err
		}
		b, err := cache.ReadFile(filepath.Base(path))
		_ = cache.Close()
		if err != nil {
			return err
		}
		if err := WriteFile(root, name, b); err != nil {
			return err
		}
	}
	return nil
}
