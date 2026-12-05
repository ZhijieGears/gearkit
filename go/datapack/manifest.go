package datapack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-faster/yaml"
)

type Published struct {
	Name        string `yaml:"name"`
	Format      int    `yaml:"format"`
	Version     string `yaml:"version"`
	Release     string `yaml:"release"`
	Size        int64  `yaml:"size"`
	SHA256      string `yaml:"sha256"`
	License     string `yaml:"license"`
	Attribution string `yaml:"attribution"`
}

type Provided struct {
	Name    string              `yaml:"name"`
	Format  int                 `yaml:"format"`
	Columns []string            `yaml:"columns"`
	Keys    map[string][]string `yaml:"keys"`
}

type Manifest struct {
	Data     []Published `yaml:"data"`
	Provided []Provided  `yaml:"provided"`
}

func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("manifest: %w", err)
	}
	for _, d := range m.Data {
		if d.Format != Format {
			return m, fmt.Errorf("manifest: data package %s has format %d, gearkit reads %d", d.Name, d.Format, Format)
		}
	}
	for _, p := range m.Provided {
		if p.Format != Format {
			return m, fmt.Errorf("manifest: provided table %s has format %d, gearkit reads %d", p.Name, p.Format, Format)
		}
	}
	return m, nil
}

var (
	ErrMissing = errors.New("data package is not installed")
	ErrUnknown = errors.New("no such data package")
)

// Set is the packages a Gear reads: each listed package is a unit that opens once, at Load or, for the
// packages lazy reports, on its first Get (launchpad docs/platform/performance.md section 2).
type Set struct {
	dir   string
	mu    sync.Mutex
	packs map[string]*unit
}

type unit struct {
	installed bool
	once      sync.Once
	pack      *Pack
	err       error
}

func Load(dir string, manifest []byte, lazy func(name string) bool) (*Set, error) {
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, err
	}
	s := &Set{dir: dir, packs: map[string]*unit{}}
	var names []string
	for _, d := range m.Data {
		names = append(names, d.Name)
	}
	for _, p := range m.Provided {
		names = append(names, p.Name)
	}
	for _, n := range names {
		u := &unit{}
		s.packs[n] = u
		if dir == "" {
			continue
		}
		switch _, err := os.Stat(filepath.Join(dir, n+".gpk")); {
		case err == nil:
			u.installed = true
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("data package %s: %w", n, err)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		if !s.packs[n].installed || lazy != nil && lazy(n) {
			continue
		}
		if _, err := s.Get(n); err != nil {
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
	for _, u := range s.packs {
		if u.pack != nil {
			errs = append(errs, u.pack.Close())
			u.pack = nil
		}
	}
	return errors.Join(errs...)
}

func (s *Set) Get(name string) (*Pack, error) {
	u, ok := s.packs[name]
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: %s", ErrUnknown, name)
	case !u.installed:
		return nil, fmt.Errorf("%w: %s", ErrMissing, name)
	}
	u.once.Do(func() {
		p, err := Open(s.dir, name+".gpk")
		switch {
		case err != nil:
			u.err = fmt.Errorf("data package %s: %w", name, err)
		case p.Meta.Name != name:
			_ = p.Close()
			u.err = fmt.Errorf("data package %s.gpk holds %s", name, p.Meta.Name)
		default:
			s.mu.Lock()
			u.pack = p
			s.mu.Unlock()
		}
	})
	return u.pack, u.err
}

func (s *Set) Installed(prefix string) []string {
	var out []string
	for n, u := range s.packs {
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
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, d := range m.Data {
		name := d.Name + ".gpk"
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
