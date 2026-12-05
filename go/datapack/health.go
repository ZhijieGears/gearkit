package datapack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Installed are the data files in a directory when the Gear started. Check finds a file deleted or changed since
// by its size alone, without hashing or loading it: setup checked the sha256 when it installed the file
// (launchpad docs/platform/performance.md section 2).
type Installed struct {
	dir   string
	files []installedFile
}

type installedFile struct {
	name string
	size int64
}

func Snapshot(dir string, manifest []byte) (*Installed, error) {
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, d := range m.Data {
		names = append(names, d.FileName())
	}
	for _, p := range m.Provided {
		names = append(names, p.Name+".gpk")
	}
	in := &Installed{dir: dir}
	for _, n := range names {
		switch st, err := os.Stat(filepath.Join(dir, n)); {
		case err == nil:
			in.files = append(in.files, installedFile{n, st.Size()})
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("data %s: %w", n, err)
		}
	}
	return in, nil
}

func (in *Installed) Check() []string {
	var out []string
	for _, f := range in.files {
		st, err := os.Stat(filepath.Join(in.dir, f.name))
		switch {
		case errors.Is(err, os.ErrNotExist):
			out = append(out, f.name+": missing")
		case err != nil:
			out = append(out, fmt.Sprintf("%s: %v", f.name, err))
		case st.Size() != f.size:
			out = append(out, fmt.Sprintf("%s: %d bytes, %d when the Gear started", f.name, st.Size(), f.size))
		}
	}
	return out
}
