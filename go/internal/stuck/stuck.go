// Package stuck counts, by name, the calls of the process that still run long past their deadline: work that
// cannot be stopped from outside (a WebAssembly call in wazero v1.12.0, wasmpool) and holds a core until the process
// restarts. serve's /healthz reports the count as a problem, so that the deployment restarts the process.
package stuck

import (
	"fmt"
	"slices"
	"sync"
	"time"
)

type entry struct {
	calls int
	after time.Duration
}

var (
	mu      sync.Mutex
	entries map[string]*entry
)

func Add(name string, stuckAfter time.Duration, n int) {
	mu.Lock()
	defer mu.Unlock()
	if entries == nil {
		entries = map[string]*entry{}
	}
	e := entries[name]
	if e == nil {
		e = &entry{after: stuckAfter}
		entries[name] = e
	}
	e.calls += n
	if e.calls == 0 {
		delete(entries, name)
	}
}

func Problems() []string {
	mu.Lock()
	defer mu.Unlock()
	var lines []string
	for name, e := range entries {
		what := "calls still running %v past their deadlines"
		if e.calls == 1 {
			what = "call still running %v past its deadline"
		}
		lines = append(lines, fmt.Sprintf("%s: %d "+what, name, e.calls, e.after))
	}
	slices.Sort(lines)
	return lines
}
