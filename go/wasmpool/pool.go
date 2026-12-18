// Package wasmpool compiles a wasm32-wasip1 reactor module once in wazero v1.12.0
// (https://github.com/tetratelabs/wazero/tree/v1.12.0) and runs calls on a bounded set of its instances. Every
// pool of the process compiles through one Cache, which can keep the compiled code in a directory across restarts
// (README.md, section WebAssembly).
package wasmpool

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

type Config struct {
	Name        string
	Alloc, Free string
	FreeSized   bool
	Exports     []string
	Instances   int
	Init        func(ctx context.Context, in *Instance) error
	Host        func(ctx context.Context, rt wazero.Runtime) error
	System      bool
	Features    api.CoreFeatures
	Cache       *Cache
}

type Pool struct {
	c        Config
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	idle     chan *Instance
	slots    chan struct{}
}

type Instance struct {
	Mod         api.Module
	State       any
	funcs       map[string]api.Function
	alloc, free api.Function
	freeSized   bool
}

func (in *Instance) Func(name string) api.Function { return in.funcs[name] }

func New(wasm []byte, c Config) (*Pool, error) {
	if c.Instances < 1 {
		return nil, fmt.Errorf("%s: %d instances", c.Name, c.Instances)
	}
	cache := c.Cache
	if cache == nil {
		var err error
		if cache, err = ProcessCache(); err != nil {
			return nil, err
		}
	}
	rt, compiled, err := cache.compile(context.Background(), wasm, c.Name, c.Features, c.Host)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	exports := compiled.ExportedFunctions()
	for _, name := range c.names() {
		if _, ok := exports[name]; !ok {
			_ = rt.Close(context.Background())
			return nil, fmt.Errorf("%s lacks the export %s", c.Name, name)
		}
	}
	return &Pool{c: c, rt: rt, compiled: compiled, idle: make(chan *Instance, c.Instances), slots: make(chan struct{}, c.Instances)}, nil
}

func (c Config) names() []string {
	names := slices.Clone(c.Exports)
	for _, n := range []string{c.Alloc, c.Free} {
		if n != "" {
			names = append(names, n)
		}
	}
	return names
}

func newRuntime(ctx context.Context, cc wazero.CompilationCache, features api.CoreFeatures, host func(context.Context, wazero.Runtime) error) (wazero.Runtime, error) {
	// A call stops when its context ends, so that hostile input cannot run past a Gear's time budget (launchpad
	// docs/platform/gears.md, Gear-Timeout); wazero v1.12.0 then closes the instance's module.
	rc := wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 | features).WithCloseOnContextDone(true)
	if cc != nil {
		rc = rc.WithCompilationCache(cc)
	}
	rt := wazero.NewRuntimeWithConfig(ctx, rc)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, err
	}
	if host != nil {
		if err := host(ctx, rt); err != nil {
			_ = rt.Close(ctx)
			return nil, err
		}
	}
	return rt, nil
}

func (p *Pool) Close(ctx context.Context) error { return p.rt.Close(ctx) }

func (p *Pool) newInstance() (*Instance, error) {
	ctx := context.Background()
	mc := wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize")
	if p.c.System {
		mc = mc.WithSysWalltime().WithSysNanotime().WithSysNanosleep().WithRandSource(rand.Reader)
	}
	mod, err := p.rt.InstantiateModule(ctx, p.compiled, mc)
	if err != nil {
		return nil, err
	}
	in := &Instance{Mod: mod, funcs: map[string]api.Function{}, freeSized: p.c.FreeSized}
	for _, name := range p.c.names() {
		in.funcs[name] = mod.ExportedFunction(name)
	}
	if p.c.Alloc != "" {
		in.alloc = in.funcs[p.c.Alloc]
	}
	if p.c.Free != "" {
		in.free = in.funcs[p.c.Free]
	}
	if p.c.Init != nil {
		if err := p.c.Init(ctx, in); err != nil {
			_ = mod.Close(ctx)
			return nil, err
		}
	}
	return in, nil
}

func (p *Pool) With(ctx context.Context, keep func(error) bool, f func(in *Instance) error) error {
	var in *Instance
	select {
	case in = <-p.idle:
	default:
		select {
		case in = <-p.idle:
		case p.slots <- struct{}{}:
			var err error
			if in, err = p.newInstance(); err != nil {
				<-p.slots
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	err := f(in)
	if err != nil && (keep == nil || !keep(err) || in.Mod.IsClosed()) {
		_ = in.Mod.Close(context.Background())
		<-p.slots
		return err
	}
	p.idle <- in
	return err
}

type Buf struct {
	P, N uint32
}

func (in *Instance) Put(ctx context.Context, b []byte, n int) (Buf, error) {
	if in.alloc == nil {
		return Buf{}, errors.New("the pool has no alloc function")
	}
	n = max(n, len(b), 1)
	res, err := in.alloc.Call(ctx, uint64(n))
	if err != nil {
		return Buf{}, err
	}
	buf := Buf{P: uint32(res[0]), N: uint32(n)} //nolint:gosec // a wasm32 pointer and a length the module accepted
	if buf.P == 0 {
		return Buf{}, errors.New("the module is out of memory")
	}
	if !in.Mod.Memory().Write(buf.P, b) {
		return Buf{}, errors.New("buffer outside the module's memory")
	}
	return buf, nil
}

func (in *Instance) Read(b Buf, n uint32) ([]byte, error) {
	v, ok := in.Mod.Memory().Read(b.P, n)
	if !ok {
		return nil, errors.New("buffer outside the module's memory")
	}
	return append([]byte(nil), v...), nil
}

func (in *Instance) Release(ctx context.Context, bufs ...Buf) {
	if in.free == nil {
		return
	}
	for _, b := range bufs {
		if b.P == 0 {
			continue
		}
		if in.freeSized {
			_, _ = in.free.Call(ctx, uint64(b.P), uint64(b.N))
		} else {
			_, _ = in.free.Call(ctx, uint64(b.P))
		}
	}
}
