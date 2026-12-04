package datapack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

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

type Set struct {
	packs map[string]*Pack
}

func Load(dir string, manifest []byte) (*Set, error) {
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, d := range m.Data {
		names = append(names, d.Name)
	}
	for _, p := range m.Provided {
		names = append(names, p.Name)
	}
	s := &Set{packs: map[string]*Pack{}}
	for _, n := range names {
		s.packs[n] = nil
		if dir == "" {
			continue
		}
		p, err := Open(dir, n+".gpk")
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			_ = s.Close()
			return nil, fmt.Errorf("data package %s: %w", n, err)
		case p.Meta.Name != n:
			_ = p.Close()
			_ = s.Close()
			return nil, fmt.Errorf("data package %s.gpk holds %s", n, p.Meta.Name)
		default:
			s.packs[n] = p
		}
	}
	return s, nil
}

func (s *Set) Close() error {
	var errs []error
	for _, p := range s.packs {
		if p != nil {
			errs = append(errs, p.Close())
		}
	}
	return errors.Join(errs...)
}

func (s *Set) Get(name string) (*Pack, error) {
	p, ok := s.packs[name]
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: %s", ErrUnknown, name)
	case p == nil:
		return nil, fmt.Errorf("%w: %s", ErrMissing, name)
	}
	return p, nil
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
