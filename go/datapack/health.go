package datapack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Installed are the data files and models when the Gear started. Check finds a file deleted or changed since
// by its size alone, without hashing or loading it: setup checked the sha256 when it installed the file
// (launchpad docs/platform/performance.md section 2).
type Installed struct {
	files []installedFile
}

type installedFile struct {
	dir, name string
	size      int64
}

func Snapshot(dir string, manifest []byte) (*Installed, error) {
	return SnapshotDirs(dir, "", manifest)
}

func SnapshotDirs(dataDir, modelDir string, manifest []byte) (*Installed, error) {
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, err
	}
	var files []installedFile
	for _, d := range m.Data {
		files = append(files, installedFile{dir: dataDir, name: d.FileName()})
	}
	for _, p := range m.Provided {
		files = append(files, installedFile{dir: dataDir, name: p.Name + ".gpk"})
	}
	for _, d := range m.Models {
		files = append(files, installedFile{dir: modelDir, name: d.File})
	}
	in := &Installed{}
	for _, f := range files {
		if f.dir == "" {
			continue
		}
		switch st, err := os.Stat(filepath.Join(f.dir, f.name)); {
		case err == nil:
			f.size = st.Size()
			in.files = append(in.files, f)
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("data %s: %w", f.name, err)
		}
	}
	return in, nil
}

func (in *Installed) Check() []string {
	var out []string
	for _, f := range in.files {
		st, err := os.Stat(filepath.Join(f.dir, f.name))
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
