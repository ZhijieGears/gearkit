package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ZhijieGears/gearkit/go/docstruct"
)

var fragments = map[string][]byte{
	"docstruct": docstruct.Fragment,
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "fragment:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: fragment <contract directory> <fragment>... (fragments: %s)", names())
	}
	dir := args[0]
	for _, name := range args[1:] {
		b, ok := fragments[name]
		if !ok {
			return fmt.Errorf("no fragment %q (fragments: %s)", name, names())
		}
		path := filepath.Join(dir, name+".yaml")
		if old, err := os.ReadFile(path); err == nil && string(old) == string(b) { //nolint:gosec // the Gear's own contract directory, as asked
			continue
		}
		if err := os.WriteFile(path, b, 0o644); err != nil { //nolint:gosec // a contract file in the Gear's repository, readable like the rest
			return err
		}
	}
	return nil
}

func names() string {
	var out []string
	for n := range fragments {
		out = append(out, n)
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}
