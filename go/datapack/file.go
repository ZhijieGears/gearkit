package datapack

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"runtime"
	"sync"
)

type mapping struct {
	once sync.Once
	b    []byte
	err  error
}

func (m *mapping) unmap() error {
	m.once.Do(func() {
		m.err = unmapFile(m.b)
		m.b = nil
	})
	return m.err
}

// A mapped page past the end of a truncated file raises SIGBUS
// (https://man7.org/linux/man-pages/man2/mmap.2.html), so a mapped package is
// never rewritten in place: WriteFile replaces it by rename.
func Open(dir, name string) (*Pack, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := mapFile(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	p, err := Parse(b)
	if err != nil {
		_ = unmapFile(b)
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	p.mapped = &mapping{b: b}
	runtime.AddCleanup(p, func(m *mapping) { _ = m.unmap() }, p.mapped)
	return p, nil
}

// Raw is a data file that is not a package (a library compiled to WebAssembly, a model; launchpad
// docs/platform/gears.md section 3.3), mapped read-only like a package.
type Raw struct {
	mapped *mapping
}

func OpenRaw(dir, name string) (*Raw, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := mapFile(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	r := &Raw{mapped: &mapping{b: b}}
	runtime.AddCleanup(r, func(m *mapping) { _ = m.unmap() }, r.mapped)
	return r, nil
}

func (r *Raw) Bytes() []byte { return r.mapped.b }

func (r *Raw) Close() error { return r.mapped.unmap() }

func (p *Pack) Close() error {
	if p.mapped == nil {
		return nil
	}
	return p.mapped.unmap()
}

// rename replaces the name atomically, so readers see the old file or the new
// one (https://man7.org/linux/man-pages/man2/rename.2.html).
func WriteFile(root *os.Root, name string, b []byte) error {
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return err
	}
	tmp := "." + name + "." + hex.EncodeToString(r[:]) + ".part"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
		return err
	}
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
