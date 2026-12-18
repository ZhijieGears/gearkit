package gearkit

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var initLine = regexp.MustCompile(`^init (\S+) @\S+ ms, \S+ ms clock, (\d+) bytes, \d+ allocs$`)

// Every package of the module allocates nothing while it initialises: a Gear pays for it on every start
// (launchpad docs/platform/performance.md section 2), and a Gear's gearcheck counts gearkit's packages
// against its own limit. The test builds a program that imports them all and reads GODEBUG=inittrace=1.
func TestNothingAllocatesAtInit(t *testing.T) {
	mod, err := exec.Command("go", "list", "-m").Output()
	if err != nil {
		t.Fatal(err)
	}
	module := strings.TrimSpace(string(mod))
	list, err := exec.Command("go", "list", "-f", `{{if ne .Name "main"}}{{.ImportPath}}{{end}}`, "./...").Output()
	if err != nil {
		t.Fatal(err)
	}
	pkgs := strings.Fields(string(list))
	var src strings.Builder
	src.WriteString("package main\n\nimport (\n")
	for _, p := range pkgs {
		// Go 1.27 refuses a program outside the module that imports its internal packages; the packages that use them
		// initialise them.
		if strings.Contains(p, "/internal/") {
			continue
		}
		src.WriteString("\t_ \"" + p + "\"\n")
	}
	src.WriteString(")\n\nfunc main() {}\n")
	dir := t.TempDir()
	main, bin := filepath.Join(dir, "main.go"), filepath.Join(dir, "imports")
	if err := os.WriteFile(main, []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("go", "build", "-o", bin, main).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	cmd := exec.Command(bin)
	// Nothing else in the environment: Go 1.27.4's syscall.copyenv copies it into a map on the first
	// os.Getenv, counted against whichever package reads it first (devkit gearcheck measured 218 KB for 2000 variables).
	cmd.Env = []string{"GODEBUG=inittrace=1"}
	var trace bytes.Buffer
	cmd.Stderr = &trace
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %s", err, trace.String())
	}
	lines := 0
	sc := bufio.NewScanner(&trace)
	for sc.Scan() {
		m := initLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		lines++
		if n, _ := strconv.Atoi(m[2]); n > 0 && (m[1] == module || strings.HasPrefix(m[1], module+"/")) {
			t.Errorf("%s allocates %d bytes at init", m[1], n)
		}
	}
	if lines == 0 {
		t.Fatalf("no GODEBUG=inittrace=1 lines: %s", trace.String())
	}
}
