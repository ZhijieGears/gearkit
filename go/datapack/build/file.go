package build

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

func (f File) inputs() ([]Input, error) {
	var out []Input
	seen := map[string]bool{}
	for _, in := range f.Inputs {
		if in.Platform != "" && in.Platform != runtime.GOOS+"/"+runtime.GOARCH {
			continue
		}
		if seen[in.Name] {
			return nil, fmt.Errorf("input %s twice for %s/%s", in.Name, runtime.GOOS, runtime.GOARCH)
		}
		if in.Name == "" || in.URL == "" || len(in.SHA256) != 64 {
			return nil, fmt.Errorf("input %q needs a name, a URL and a sha256", in.Name)
		}
		seen[in.Name] = true
		out = append(out, in)
	}
	return out, nil
}

func buildFile(name string, f File, out string, stdout io.Writer) error {
	if f.Name == "" || f.Name != filepath.Base(f.Name) || strings.HasSuffix(f.Name, ".gpk") || f.Version == "" || f.License == "" || f.Build == nil {
		return fmt.Errorf("%s: the recipe's file needs a plain file name (not .gpk), a version, a license and a build", name)
	}
	ins, err := f.inputs()
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	paths := map[string]string{}
	for _, in := range ins {
		if paths[in.Name], err = datapack.Fetch(in.URL, in.SHA256); err != nil {
			return fmt.Errorf("%s: input %s: %w", name, in.Name, err)
		}
	}
	work, err := os.MkdirTemp("", "gearkit-build")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	built := filepath.Join(work, f.Name)
	if err := f.Build(paths, built); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	wroot, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	b, err := wroot.ReadFile(f.Name)
	_ = wroot.Close()
	if err != nil {
		return fmt.Errorf("%s: the build wrote no %s: %w", name, f.Name, err)
	}
	if sum(b) != f.SHA256 {
		return fmt.Errorf("%s: built %s with sha256 %s, the recipe pins %q: the build is not reproducible, or pin the new sha256 after checking why it changed", name, f.Name, sum(b), f.SHA256)
	}
	root, err := makeDir(out)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := datapack.WriteFile(root, f.Name, b); err != nil {
		return err
	}
	if err := datapack.Store(b); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s %s size %d sha256 %s\n", name, f.Version, len(b), sum(b))
	return err
}

func (f File) published(name, release string, b []byte) datapack.Published {
	return datapack.Published{
		Name: name, File: f.Name, Version: f.Version, Release: release, Size: int64(len(b)), SHA256: sum(b),
		License: f.License, Attribution: f.Attribution,
	}
}

func readBuilt(dir string, f File) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(f.Name)
}

func releaseFile(manifest []byte, name string, f File, dir string, stdout io.Writer) error {
	m, err := datapack.ParseManifest(manifest)
	if err != nil {
		return err
	}
	var listed *datapack.Published
	for i, d := range m.Data {
		if d.Name == name {
			listed = &m.Data[i]
		}
	}
	if listed == nil {
		return fmt.Errorf("the manifest publishes no file %q", name)
	}
	b, err := readBuilt(dir, f)
	if err != nil {
		return err
	}
	if built := f.published(name, listed.Release, b); *listed != built {
		return fmt.Errorf("the manifest lists %+v, the file is %+v: list the file the tests run with", *listed, built)
	}
	var notes strings.Builder
	if f.Attribution != "" {
		fmt.Fprintf(&notes, "%s\n\n", f.Attribution)
	}
	fmt.Fprintf(&notes, "License: %s\n\nBuilt reproducibly (sha256 %s) from inputs pinned by sha256:\n\n", f.License, sum(b))
	for _, in := range f.Inputs {
		platform := ""
		if in.Platform != "" {
			platform = " (" + in.Platform + ")"
		}
		fmt.Fprintf(&notes, "- %s%s from %s, sha256 %s\n", in.Name, platform, in.URL, in.SHA256)
	}
	_, err = io.WriteString(stdout, notes.String())
	return err
}

func listFile(name string, f File, dir, repository, manifestFile string) error {
	b, err := readBuilt(dir, f)
	if err != nil {
		return err
	}
	d := f.published(name, strings.TrimSuffix(repository, "/")+"/releases/download/data/"+name+"/"+f.Version+"/"+f.Name, b)
	block := []string{
		"  - name: " + d.Name, "    file: " + d.File, "    version: " + strconv.Quote(d.Version),
		"    release: " + d.Release, "    size: " + strconv.FormatInt(d.Size, 10), "    sha256: " + d.SHA256,
		"    license: " + d.License, "    attribution: " + strconv.Quote(d.Attribution),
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
	text, err := replaceEntries(string(old), name, block)
	if err != nil {
		return fmt.Errorf("%s: %w", manifestFile, err)
	}
	m, err := datapack.ParseManifest([]byte(text))
	if err != nil {
		return err
	}
	for _, got := range m.Data {
		if got.Name == name {
			if got != d {
				return fmt.Errorf("%s: the rewritten entry does not read back as the file", manifestFile)
			}
			return mroot.WriteFile(filepath.Base(manifestFile), []byte(text), 0o600)
		}
	}
	return errors.New(manifestFile + ": the rewritten entry is missing")
}
