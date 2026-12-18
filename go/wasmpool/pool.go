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
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/ZhijieGears/gearkit/go/internal/stuck"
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
	StuckAfter  time.Duration
}

// DefaultStuckAfter, used when Config.StuckAfter is 0, is how long a call may run past its deadline before it counts
// as stuck. It is far longer than any call of a Gear runs (the slowest measured, resvg on a large page, takes
// 3.7 s), so a call still running a minute past its deadline is an endless loop and not a slow input; and it is
// short enough that the core it holds is given back by a restart within about a minute plus the deployment's health
// check interval.
const DefaultStuckAfter = time.Minute

type Pool struct {
	c        Config
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	idle     chan *Instance
	slots    chan struct{}
	log      *slog.Logger
	stuck    atomic.Int32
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
	if c.StuckAfter == 0 {
		c.StuckAfter = DefaultStuckAfter
	}
	return &Pool{
		c: c, rt: rt, compiled: compiled, log: cache.log,
		idle: make(chan *Instance, c.Instances), slots: make(chan struct{}, c.Instances),
	}, nil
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
	rc := wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 | features)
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

// With runs f on an idle instance, a new one while there are fewer than Config.Instances, or waits for one until
// ctx ends. An error of f closes the instance unless keep(err) is true.
//
// WebAssembly cannot be stopped from outside without a check in every loop (wazero v1.12.0's
// WithCloseOnContextDone, which made calls 2-5× slower), so when ctx ends before f does, With returns ctx's error at
// once and f runs on in the background; when it ends its instance is closed, its state being unknown, and the slot
// is freed. The slot stays taken meanwhile, so Config.Instances still bounds the cores the pool uses. A call still
// running StuckAfter past its deadline is logged once and counted as stuck in /healthz until it ends, so that the
// deployment restarts the process. Hence f must not write anything the caller reads after With returned an error,
// other than the Instance and its State, which die with it. When ctx has no Done channel f runs on the calling
// goroutine.
func (p *Pool) With(ctx context.Context, keep func(error) bool, f func(in *Instance) error) error {
	in, err := p.take(ctx)
	if err != nil {
		return err
	}
	if ctx.Done() == nil {
		return p.give(in, keep, f(in))
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if v := recover(); v != nil {
				r.panicked, r.value = true, v
			}
			done <- r
		}()
		r.err = f(in)
	}()
	select {
	case r := <-done:
		return p.end(in, keep, r)
	case <-ctx.Done():
		select {
		case r := <-done:
			return p.end(in, keep, r)
		default:
		}
		go p.abandon(in, done)
		return ctx.Err()
	}
}

type result struct {
	err      error
	panicked bool
	value    any
}

func (p *Pool) take(ctx context.Context) (*Instance, error) {
	select {
	case in := <-p.idle:
		return in, nil
	default:
	}
	select {
	case in := <-p.idle:
		return in, nil
	case p.slots <- struct{}{}:
		in, err := p.newInstance()
		if err != nil {
			<-p.slots
			return nil, err
		}
		return in, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *Pool) give(in *Instance, keep func(error) bool, err error) error {
	if err != nil && (keep == nil || !keep(err) || in.Mod.IsClosed()) {
		p.drop(in)
		return err
	}
	p.idle <- in
	return err
}

func (p *Pool) drop(in *Instance) {
	_ = in.Mod.Close(context.Background())
	<-p.slots
}

func (p *Pool) end(in *Instance, keep func(error) bool, r result) error {
	if r.panicked {
		p.drop(in)
		panic(r.value)
	}
	return p.give(in, keep, r.err)
}

func (p *Pool) abandon(in *Instance, done <-chan result) {
	defer p.drop(in)
	after := time.NewTimer(p.c.StuckAfter)
	defer after.Stop()
	var r result
	select {
	case r = <-done:
	case <-after.C:
		name := "wasm pool " + p.c.Name
		p.stuck.Add(1)
		stuck.Add(name, p.c.StuckAfter, 1)
		p.log.Warn("a WebAssembly call runs past its deadline and cannot be stopped; restart the process to free its core",
			"pool", p.c.Name, "past", p.c.StuckAfter)
		r = <-done
		stuck.Add(name, p.c.StuckAfter, -1)
		p.stuck.Add(-1)
	}
	if r.panicked {
		p.log.Error("a WebAssembly call abandoned at its deadline panicked", "pool", p.c.Name, "panic", r.value)
	}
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
