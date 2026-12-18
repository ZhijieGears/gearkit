package wasmpool

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

const CacheDirEnv = "GEAR_WASM_CACHE"

// Cache is the wazero compilation cache the pools compile through: in memory, so pools of one module share its
// compiled code, and in a directory when one is given, so a restarted process reads the code instead of compiling
// again (wazero v1.12.0 NewCompilationCacheWithDir).
type Cache struct {
	dir string
	cc  wazero.CompilationCache
	log *slog.Logger
}

var (
	processOnce  sync.Once
	processCache *Cache
	processErr   error
)

func ProcessCache() (*Cache, error) {
	processOnce.Do(func() { processCache, processErr = cacheFromEnv(os.Getenv) })
	return processCache, processErr
}

func cacheFromEnv(getenv func(string) string) (*Cache, error) {
	return OpenCache(getenv(CacheDirEnv), slog.Default())
}

func OpenCache(dir string, log *slog.Logger) (*Cache, error) {
	if log == nil {
		log = slog.Default()
	}
	if dir == "" {
		return &Cache{cc: wazero.NewCompilationCache(), log: log}, nil
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("wasm compilation cache %s: %w", dir, err)
	}
	if err := private(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("wasm compilation cache %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			if err := private(filepath.Join(dir, e.Name())); err != nil {
				return nil, err
			}
		}
	}
	cc, err := wazero.NewCompilationCacheWithDir(dir)
	if err == nil {
		err = writable(dir)
	}
	if err != nil {
		if cc != nil {
			_ = cc.Close(context.Background())
		}
		log.Warn("wasm compilation cache: cannot write the directory; compiling in memory only", "dir", dir, "err", err)
		return &Cache{cc: wazero.NewCompilationCache(), log: log}, nil
	}
	return &Cache{dir: dir, cc: cc, log: log}, nil
}

func private(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("wasm compilation cache %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("wasm compilation cache %s is not a directory", dir)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("wasm compilation cache %s is writable by others (mode %v): it holds native code the process executes; make it 0700", dir, fi.Mode().Perm())
	}
	if uid, ok := owner(fi); ok && uid != os.Geteuid() {
		return fmt.Errorf("wasm compilation cache %s belongs to user %d, not to the process's user %d: it holds native code the process executes", dir, uid, os.Geteuid())
	}
	return nil
}

func writable(dir string) error {
	f, err := os.CreateTemp(dir, "probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		return err
	}
	return os.Remove(name)
}

func (c *Cache) Close(ctx context.Context) error { return c.cc.Close(ctx) }

// prepareFeatures are the features of every module the Gears compile: decoding needs them, and the compiled code
// and the entry's key do not depend on them (wazero v1.12.0 internal/engine/wazevo/engine_cache.go fileCacheKey).
const prepareFeatures = api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling

// Prepare is of use only on the machine and in the build that will run the modules: wazero v1.12.0 keeps the
// entries by its version and the CPU's features (cache.go ensuresFileCache, internal/engine/wazevo/engine_cache.go).
func (c *Cache) Prepare(ctx context.Context, modules ...[]byte) error {
	for i, wasm := range modules {
		rt, _, err := c.compile(ctx, wasm, fmt.Sprintf("module %d", i+1), prepareFeatures, nil)
		if err != nil {
			return fmt.Errorf("module %d: %w", i+1, err)
		}
		if err := rt.Close(ctx); err != nil {
			return err
		}
	}
	return nil
}

// compile compiles wasm in a new runtime. wazero v1.12.0 returns from CompileModule the errors of reading and
// writing the cache's directory, a damaged entry's among them, without compiling (internal/engine/wazevo/engine.go
// CompileModule); compile then works around the cache and reports it, so that only the module's own errors fail.
func (c *Cache) compile(ctx context.Context, wasm []byte, name string, features api.CoreFeatures, host func(context.Context, wazero.Runtime) error) (wazero.Runtime, wazero.CompiledModule, error) {
	rt, compiled, err := compileIn(ctx, c.cc, wasm, features, host)
	if err == nil || c.dir == "" {
		return rt, compiled, err
	}
	cacheErr := err
	repairErr := c.repair(ctx, wasm, features, host)
	if repairErr == nil {
		if rt, compiled, err = compileIn(ctx, c.cc, wasm, features, host); err == nil {
			c.log.Warn("wasm compilation cache: replaced the module's entry", "dir", c.dir, "module", name, "err", cacheErr)
			return rt, compiled, nil
		}
		repairErr = err
	}
	rt, compiled, err = compileIn(ctx, nil, wasm, features, host)
	if err != nil {
		return nil, nil, err
	}
	c.log.Warn("wasm compilation cache: compiled the module without it", "dir", c.dir, "module", name, "err", cacheErr, "repair", repairErr)
	return rt, compiled, nil
}

func compileIn(ctx context.Context, cc wazero.CompilationCache, wasm []byte, features api.CoreFeatures, host func(context.Context, wazero.Runtime) error) (wazero.Runtime, wazero.CompiledModule, error) {
	rt, err := newRuntime(ctx, cc, features, host)
	if err != nil {
		return nil, nil, err
	}
	compiled, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, nil, err
	}
	return rt, compiled, nil
}

// repair compiles wasm into a cache in a new directory inside the cache's and moves the entry it writes over the
// module's, whose file name it cannot otherwise know: the name is a hash of the module, the code's format and the
// CPU's features (wazero v1.12.0 internal/engine/wazevo/engine_cache.go fileCacheKey), the same in both.
func (c *Cache) repair(ctx context.Context, wasm []byte, features api.CoreFeatures, host func(context.Context, wazero.Runtime) error) error {
	tmp, err := os.MkdirTemp(c.dir, "repair-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	cc, err := wazero.NewCompilationCacheWithDir(tmp)
	if err != nil {
		return err
	}
	defer func() { _ = cc.Close(ctx) }()
	rt, _, err := compileIn(ctx, cc, wasm, features, host)
	if err != nil {
		return err
	}
	_ = rt.Close(ctx)
	files, err := filepath.Glob(filepath.Join(tmp, "wazero-*", "*"))
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return fmt.Errorf("the repair compile left %d files", len(files))
	}
	rel, err := filepath.Rel(tmp, files[0])
	if err != nil {
		return err
	}
	if err := os.Rename(files[0], filepath.Join(c.dir, rel)); err != nil {
		return errors.Join(errors.New("moving the new entry"), err)
	}
	return nil
}
