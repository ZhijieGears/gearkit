// Command wasmcache compiles WebAssembly modules into the directory GEAR_WASM_CACHE names at deployment. It is run
// from the Gears' module, as their account, on their machine: wazero v1.12.0 keeps the entries by its version, taken
// from the build's go.mod, and the CPU's features (cache.go ensuresFileCache, internal/version/version.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ZhijieGears/gearkit/go/wasmpool"
)

func main() {
	if err := run(os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "wasmcache:", err)
		os.Exit(1)
	}
}

func run(files []string, getenv func(string) string) error {
	if len(files) == 0 {
		return errors.New("usage: wasmcache <module.wasm>…")
	}
	dir := getenv(wasmpool.CacheDirEnv)
	if dir == "" {
		return fmt.Errorf("%s is not set: there is no directory to fill", wasmpool.CacheDirEnv)
	}
	c, err := wasmpool.OpenCache(dir, nil)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(context.Background()) }()
	for _, f := range files {
		wasm, err := os.ReadFile(f) //nolint:gosec // a module the deployment names
		if err != nil {
			return err
		}
		start := time.Now()
		if err := c.Prepare(context.Background(), wasm); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		fmt.Printf("%s\t%v\n", f, time.Since(start).Round(time.Millisecond))
	}
	return nil
}
