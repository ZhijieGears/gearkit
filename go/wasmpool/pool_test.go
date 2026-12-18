package wasmpool

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
)

func memoryCache(t *testing.T) *Cache {
	t.Helper()
	c, err := OpenCache("", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func basicPool(t *testing.T, c Config) (*Pool, *atomic.Int32) {
	t.Helper()
	var made atomic.Int32
	c.Name, c.Alloc, c.Free, c.FreeSized = "basic", "alloc", "free_sized", true
	if c.Exports == nil {
		c.Exports = []string{"last_ptr", "last_size", "trap", "inited"}
	}
	if c.Instances == 0 {
		c.Instances = 1
	}
	if c.Cache == nil {
		c.Cache = memoryCache(t)
	}
	init := c.Init
	c.Init = func(ctx context.Context, in *Instance) error {
		made.Add(1)
		if init != nil {
			return init(ctx, in)
		}
		return nil
	}
	p, err := New(basicWasm, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	return p, &made
}

func call(t *testing.T, in *Instance, fn string, args ...uint64) uint64 {
	t.Helper()
	res, err := in.Func(fn).Call(context.Background(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return res[0]
}

func TestInstancesAreBoundedAndReused(t *testing.T) {
	p, made := basicPool(t, Config{Instances: 2})
	var running, most atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			err := p.With(context.Background(), nil, func(*Instance) error {
				n := running.Add(1)
				for {
					m := most.Load()
					if n <= m || most.CompareAndSwap(m, n) {
						break
					}
				}
				<-release
				running.Add(-1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	for running.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()
	if most.Load() != 2 {
		t.Errorf("%d calls ran at once, want 2", most.Load())
	}
	if made.Load() != 2 {
		t.Errorf("%d instances made for 5 calls on 2, want 2", made.Load())
	}
}

func TestStartFunctionAndInitRunOnEachInstance(t *testing.T) {
	p, _ := basicPool(t, Config{Init: func(ctx context.Context, in *Instance) error {
		in.State = "ready"
		return nil
	}})
	err := p.With(context.Background(), nil, func(in *Instance) error {
		if call(t, in, "inited") != 1 {
			t.Error("_initialize did not run")
		}
		if in.State != "ready" {
			t.Errorf("state %v, want what Init set", in.State)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWaitStopsWithTheContext(t *testing.T) {
	p, _ := basicPool(t, Config{Instances: 1})
	held, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = p.With(context.Background(), nil, func(*Instance) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	ran := false
	err := p.With(ctx, nil, func(*Instance) error { ran = true; return nil })
	if !errors.Is(err, context.DeadlineExceeded) || ran {
		t.Errorf("With on a full pool past the deadline: %v, ran %v; want context.DeadlineExceeded without running", err, ran)
	}
}

func TestErrorsDropTheInstanceUnlessKept(t *testing.T) {
	errKnown := errors.New("known")
	keep := func(err error) bool { return errors.Is(err, errKnown) }
	p, made := basicPool(t, Config{})
	var first *Instance
	if err := p.With(context.Background(), keep, func(in *Instance) error { first = in; return errKnown }); !errors.Is(err, errKnown) {
		t.Fatalf("got %v, want the function's error", err)
	}
	if err := p.With(context.Background(), keep, func(in *Instance) error {
		if in != first {
			t.Error("a kept error did not keep the instance")
		}
		_, err := in.Func("trap").Call(context.Background())
		return err
	}); err == nil {
		t.Fatal("trap returned no error")
	}
	if err := p.With(context.Background(), keep, func(in *Instance) error {
		if in == first {
			t.Error("an instance that trapped was used again")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if made.Load() != 2 {
		t.Errorf("%d instances made, want 2", made.Load())
	}
}

func TestBuffers(t *testing.T) {
	for _, sized := range []bool{true, false} {
		c := Config{Name: "basic", Alloc: "alloc", Free: "free", Exports: []string{"last_ptr", "last_size"}, Instances: 1, Cache: memoryCache(t)}
		if sized {
			c.Free, c.FreeSized = "free_sized", true
		}
		p, err := New(basicWasm, c)
		if err != nil {
			t.Fatal(err)
		}
		err = p.With(context.Background(), nil, func(in *Instance) error {
			b, err := in.Put(context.Background(), []byte("hello"), 16)
			if err != nil {
				return err
			}
			if b.N != 16 {
				t.Errorf("buffer of %d bytes, want the 16 asked for", b.N)
			}
			got, err := in.Read(b, 5)
			if err != nil || string(got) != "hello" {
				t.Errorf("read %q, %v", got, err)
			}
			in.Release(context.Background(), b, Buf{})
			if call(t, in, "last_ptr") != uint64(b.P) {
				t.Error("Release did not free the buffer")
			}
			size := int32(uint32(call(t, in, "last_size")))
			if sized && size != 16 || !sized && size != -1 {
				t.Errorf("sized %v: free got size %d", sized, size)
			}
			if _, err := in.Read(Buf{P: 1 << 20}, 1); err == nil {
				t.Error("read outside the memory returned no error")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = p.Close(context.Background())
	}
}

func TestPutWhenTheModuleIsOutOfMemory(t *testing.T) {
	p, err := New(basicWasm, Config{Name: "basic", Alloc: "alloc_none", Free: "free", Instances: 1, Cache: memoryCache(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	err = p.With(context.Background(), nil, func(in *Instance) error {
		_, err := in.Put(context.Background(), []byte("x"), 0)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "out of memory") {
		t.Errorf("got %v, want out of memory", err)
	}
}

func TestMissingExportFailsAtNew(t *testing.T) {
	_, err := New(basicWasm, Config{Name: "basic", Alloc: "alloc", Free: "free", Exports: []string{"absent"}, Instances: 1, Cache: memoryCache(t)})
	if err == nil || !strings.Contains(err.Error(), "absent") {
		t.Errorf("got %v, want an error naming the missing export", err)
	}
	if _, err := New(basicWasm, Config{Name: "basic", Instances: 0, Cache: memoryCache(t)}); err == nil {
		t.Error("0 instances accepted")
	}
}

func TestHostModules(t *testing.T) {
	host := func(ctx context.Context, rt wazero.Runtime) error {
		_, err := rt.NewHostModuleBuilder("env").NewFunctionBuilder().
			WithFunc(func(_ context.Context, v int32) int32 { return v + 1 }).Export("add_one").Instantiate(ctx)
		return err
	}
	p, err := New(hostWasm, Config{Name: "host", Exports: []string{"call"}, Instances: 1, Host: host, Cache: memoryCache(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	err = p.With(context.Background(), nil, func(in *Instance) error {
		if got := call(t, in, "call", 41); got != 42 {
			t.Errorf("call(41) = %d, want 42", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSystemClock(t *testing.T) {
	for _, system := range []bool{true, false} {
		p, err := New(clockWasm, Config{Name: "clock", Exports: []string{"now"}, Instances: 1, System: system, Cache: memoryCache(t)})
		if err != nil {
			t.Fatal(err)
		}
		err = p.With(context.Background(), nil, func(in *Instance) error {
			now := time.Unix(0, int64(call(t, in, "now")))
			near := time.Since(now).Abs() < time.Minute
			if near != system {
				t.Errorf("System %v: the module's clock reads %v", system, now)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = p.Close(context.Background())
	}
}

func TestFeatures(t *testing.T) {
	if _, err := New(tagWasm, Config{Name: "tag", Instances: 1, Cache: memoryCache(t)}); err == nil {
		t.Error("a tag section compiled without exception handling")
	}
	p, err := New(tagWasm, Config{Name: "tag", Instances: 1, Features: experimental.CoreFeaturesExceptionHandling, Cache: memoryCache(t)})
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Close(context.Background())
}

func TestDeadlineStopsARunningCall(t *testing.T) {
	var made atomic.Int32
	p, err := New(loopWasm, Config{
		Name: "loop", Exports: []string{"spin"}, Instances: 1, Cache: memoryCache(t),
		Init: func(context.Context, *Instance) error { made.Add(1); return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	var first *Instance
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = p.With(ctx, func(error) bool { return true }, func(in *Instance) error {
		first = in
		_, err := in.Func("spin").Call(ctx)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want context.DeadlineExceeded", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the endless loop ran %v past a 50 ms deadline", took)
	}
	if err := p.With(context.Background(), nil, func(in *Instance) error {
		if in == first {
			t.Error("the stopped instance was used again")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if made.Load() != 2 {
		t.Errorf("%d instances made, want 2", made.Load())
	}
}
