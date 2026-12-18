package wasmpool

// The test modules are written here in the WebAssembly binary format (WebAssembly Core Specification 2.0, chapter
// 5, https://webassembly.github.io/spec/core/binary/) instead of checked in as .wasm files: each is a few dozen bytes
// and no WAT assembler is needed to change them.

const (
	i32 = 0x7f
	i64 = 0x7e
)

func uleb(n uint64) []byte {
	var b []byte
	for {
		c := byte(n & 0x7f)
		n >>= 7
		if n == 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func vec(items ...[]byte) []byte { return cat(uleb(uint64(len(items))), cat(items...)) }

func name(s string) []byte { return cat(uleb(uint64(len(s))), []byte(s)) }

func section(id byte, items ...[]byte) []byte {
	body := vec(items...)
	return cat([]byte{id}, uleb(uint64(len(body))), body)
}

func module(sections ...[]byte) []byte {
	return cat([]byte{0, 'a', 's', 'm', 1, 0, 0, 0}, cat(sections...))
}

func functype(params, results []byte) []byte {
	return cat([]byte{0x60}, vec(bytesOf(params)...), vec(bytesOf(results)...))
}

func bytesOf(b []byte) [][]byte {
	out := make([][]byte, len(b))
	for i := range b {
		out[i] = b[i : i+1]
	}
	return out
}

func code(instructions ...byte) []byte {
	body := cat([]byte{0}, instructions, []byte{0x0b})
	return cat(uleb(uint64(len(body))), body)
}

func export(n string, kind, index byte) []byte { return cat(name(n), []byte{kind, index}) }

func mutI32(v byte) []byte { return []byte{i32, 1, 0x41, v, 0x0b} }

// basicWasm's bodies, in the opcodes of WebAssembly Core Specification 2.0 section 5.4: alloc bumps a heap pointer
// from 1024 and returns the old one; alloc_none returns 0; free and free_sized record their arguments, which last_ptr
// and last_size give back (last_size is -1 until free_sized is called); trap is unreachable; _initialize sets the
// flag inited returns.
var basicWasm = module(
	section(1, functype([]byte{i32}, []byte{i32}), functype([]byte{i32}, nil), functype([]byte{i32, i32}, nil),
		functype(nil, []byte{i32}), functype(nil, nil)),
	section(3, []byte{0}, []byte{0}, []byte{1}, []byte{2}, []byte{3}, []byte{3}, []byte{4}, []byte{4}, []byte{3}),
	section(5, []byte{0, 1}),
	section(6, []byte{i32, 1, 0x41, 0x80, 0x08, 0x0b}, mutI32(0), mutI32(0x7f), mutI32(0)),
	section(7, export("memory", 2, 0), export("alloc", 0, 0), export("alloc_none", 0, 1), export("free", 0, 2),
		export("free_sized", 0, 3), export("last_ptr", 0, 4), export("last_size", 0, 5), export("trap", 0, 6),
		export("_initialize", 0, 7), export("inited", 0, 8)),
	section(10,
		code(0x23, 0, 0x23, 0, 0x20, 0, 0x6a, 0x24, 0),
		code(0x41, 0),
		code(0x20, 0, 0x24, 1),
		code(0x20, 0, 0x24, 1, 0x20, 1, 0x24, 2),
		code(0x23, 1),
		code(0x23, 2),
		code(0x00),
		code(0x41, 1, 0x24, 3),
		code(0x23, 3)),
)

// hostWasm imports env.add_one (i32) -> i32 and exports call, which returns add_one of its argument (opcodes of
// WebAssembly Core Specification 2.0 section 5.4).
var hostWasm = module(
	section(1, functype([]byte{i32}, []byte{i32})),
	section(2, cat(name("env"), name("add_one"), []byte{0, 0})),
	section(3, []byte{0}),
	section(7, export("call", 0, 1)),
	section(10, code(0x20, 0, 0x10, 0)),
)

// clockWasm exports now, the realtime clock in nanoseconds since 1970 from WASI's clock_time_get (WASI preview 1,
// https://github.com/WebAssembly/WASI/blob/main/legacy/preview1/docs.md), which writes it at address 0.
var clockWasm = module(
	section(1, functype([]byte{i32, i64, i32}, []byte{i32}), functype(nil, []byte{i64})),
	section(2, cat(name("wasi_snapshot_preview1"), name("clock_time_get"), []byte{0, 0})),
	section(3, []byte{1}),
	section(5, []byte{0, 1}),
	section(7, export("memory", 2, 0), export("now", 0, 1)),
	section(10, code(0x41, 0, 0x42, 1, 0x41, 0, 0x10, 0, 0x1a, 0x41, 0, 0x29, 3, 0)),
)

// tagWasm declares one exception tag: section 13 of the exception handling proposal
// (https://github.com/WebAssembly/exception-handling/blob/main/proposals/exception-handling/Exceptions.md), which
// wazero v1.12.0 decodes only with experimental.CoreFeaturesExceptionHandling.
var tagWasm = module(
	section(1, functype(nil, nil)),
	section(13, []byte{0, 0}),
)

// heldWasm imports env.held () -> i32 and exports spin, which calls it until it returns 0: loop, call 0, br_if 0
// (opcodes of WebAssembly Core Specification 2.0 section 5.4). It stands for a call that never ends, such as an
// endless loop on hostile input, for as long as a test holds it, and lets the test end it afterwards.
var heldWasm = module(
	section(1, functype(nil, []byte{i32}), functype(nil, nil)),
	section(2, cat(name("env"), name("held"), []byte{0, 0})),
	section(3, []byte{1}),
	section(7, export("spin", 0, 1)),
	section(10, code(0x03, 0x40, 0x10, 0, 0x0d, 0, 0x0b)),
)

// countWasm exports count (i32), a loop that counts its argument down to 0: loop, local.get 0, i32.const 1, i32.sub,
// local.tee 0, br_if 0 (opcodes of WebAssembly Core Specification 2.0 section 5.4). Its time is all loop iterations.
var countWasm = module(
	section(1, functype([]byte{i32}, nil)),
	section(3, []byte{0}),
	section(7, export("count", 0, 0)),
	section(10, code(0x03, 0x40, 0x20, 0, 0x41, 1, 0x6b, 0x22, 0, 0x0d, 0, 0x0b)),
)
