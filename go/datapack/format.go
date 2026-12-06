// Package datapack reads and writes data packages: read-only tables whose rows are
// validity periods, looked up by key and date without decoding the file.
//
// Layout (little-endian):
//
//	"GEARPACK" | u32 format | u32 metaLen | meta JSON | pad to 4
//	u32 rows | u32 cols | rows × (u32 from, u32 to, cols × u32 string)
//	u32 indexes | per index: u32 name, u32 kind, u32 n, then n entries sorted by key then from:
//	  exact (kind 0): u32 key string, u32 row
//	  range (kind 1): u32 key string, u32 end string, u32 row; the key is the start of an elementary
//	  segment (the boundaries of all ranges cut the key space), so the rows of one segment are the
//	  rows whose range covers it
//	u32 blobLen | blob of strings, each a u32 length and the bytes; offset 0 is the empty string
//
// Dates are days since 1970-01-01, stored plus 2^31; a period is [from, to),
// with OpenFrom and OpenTo for no bound.
package datapack

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

const (
	kindExact = 0
	kindRange = 1
)

const (
	Format   = 1
	magic    = "GEARPACK"
	bias     = 1 << 31
	OpenFrom = -bias
	OpenTo   = bias - 1
)

type Source struct {
	File      string `json:"file"`
	URL       string `json:"url"`
	Retrieved string `json:"retrieved"`
	SHA256    string `json:"sha256"`
}

type Meta struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	License     string `json:"license"`
	Attribution string `json:"attribution,omitempty"`
	Snapshot    bool   `json:"snapshot,omitempty"`
	// Updates is how often the source publishes, an ISO 8601 duration (Stale); empty when it does not publish
	// on a schedule.
	Updates string `json:"updates,omitempty"`
	// Covers is the last date the source says its content is valid for, when it says so (2026-12-31).
	Covers  string              `json:"covers,omitempty"`
	Sources []Source            `json:"sources"`
	Columns []string            `json:"columns"`
	Keys    map[string][]string `json:"keys"`
	Ranges  map[string]Range    `json:"ranges,omitempty"`
}

type Range struct {
	Encoding string `json:"encoding"`
	Start    string `json:"start"`
	End      string `json:"end"`
}

type Pack struct {
	Meta    Meta
	rows    []byte
	stride  int
	nrows   int
	indexes map[string]index
	blob    []byte
	columns map[string]int
	decode  map[int]func([]byte) string
	mapped  *mapping
}

type index struct {
	entries []byte
	n       int
	stride  int
	enc     string
}

func Day(t time.Time) int64 {
	return t.UTC().Unix() / 86400
}

func DayTime(d int64) time.Time {
	return time.Unix(d*86400, 0).UTC()
}

var errCorrupt = errors.New("data package is corrupt")

type reader struct {
	b   []byte
	off int
	err error
}

func (r *reader) u32() int {
	if r.err != nil || r.off+4 > len(r.b) {
		r.err = errCorrupt
		return 0
	}
	v := binary.LittleEndian.Uint32(r.b[r.off:])
	r.off += 4
	return int(v)
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || r.off+n > len(r.b) {
		r.err = errCorrupt
		return nil
	}
	s := r.b[r.off : r.off+n]
	r.off += n
	return s
}

func Parse(b []byte) (*Pack, error) {
	if !bytes.HasPrefix(b, []byte(magic)) {
		return nil, errCorrupt
	}
	r := &reader{b: b, off: len(magic)}
	if f := r.u32(); r.err == nil && f != Format {
		return nil, fmt.Errorf("data package format %d, this Gear reads %d", f, Format)
	}
	p := &Pack{indexes: map[string]index{}, columns: map[string]int{}, decode: map[int]func([]byte) string{}}
	metaJSON := r.take(r.u32())
	if r.err != nil {
		return nil, r.err
	}
	if err := json.Unmarshal(metaJSON, &p.Meta); err != nil {
		return nil, fmt.Errorf("data package meta: %w", err)
	}
	r.take((4 - r.off%4) % 4)
	p.nrows = r.u32()
	cols := r.u32()
	if r.err == nil && cols != len(p.Meta.Columns) {
		return nil, errCorrupt
	}
	for i, c := range p.Meta.Columns {
		p.columns[c] = i
	}
	p.stride = 8 + 4*cols
	p.rows = r.take(p.nrows * p.stride)
	type rawIndex struct {
		name int
		ix   index
	}
	nidx := r.u32()
	var raws []rawIndex
	for i := 0; i < nidx && r.err == nil; i++ {
		name := r.u32()
		stride := 8
		if r.u32() == kindRange {
			stride = 12
		}
		n := r.u32()
		raws = append(raws, rawIndex{name, index{entries: r.take(n * stride), n: n, stride: stride}})
	}
	p.blob = r.take(r.u32())
	if r.err != nil {
		return nil, r.err
	}
	for _, ri := range raws {
		name := string(p.str(ri.name))
		rg, isRange := p.Meta.Ranges[name]
		if isRange != (ri.ix.stride == 12) {
			return nil, errCorrupt
		}
		if isRange {
			e, ok := encodingOf(rg.Encoding)
			start, okS := p.columns[rg.Start]
			end, okE := p.columns[rg.End]
			if !ok || !okS || !okE {
				return nil, fmt.Errorf("data package: range index %s: unknown key encoding %q or columns", name, rg.Encoding)
			}
			p.decode[start], p.decode[end] = e.decode, e.decode
		}
		ri.ix.enc = rg.Encoding
		p.indexes[name] = ri.ix
	}
	return p, nil
}

func (p *Pack) u32(b []byte, off int) int {
	return int(binary.LittleEndian.Uint32(b[off:]))
}

func (p *Pack) str(off int) []byte {
	if off+4 > len(p.blob) {
		return nil
	}
	n := p.u32(p.blob, off)
	if n > len(p.blob)-off-4 {
		return nil
	}
	return p.blob[off+4 : off+4+n]
}

func (p *Pack) Rows() int { return p.nrows }

func (p *Pack) Period(row int) (from, to int64) {
	o := row * p.stride
	return int64(p.u32(p.rows, o)) - bias, int64(p.u32(p.rows, o+4)) - bias
}

func (p *Pack) Value(row int, col string) string {
	c, ok := p.columns[col]
	if !ok {
		return ""
	}
	v := p.str(p.u32(p.rows, row*p.stride+8+4*c))
	if d, ok := p.decode[c]; ok && len(v) > 0 {
		return d(v)
	}
	return string(v)
}

func (p *Pack) HasIndex(name string) bool {
	_, ok := p.indexes[name]
	return ok
}

func (p *Pack) Find(name, key string, buf []int) []int {
	ix, ok := p.indexes[name]
	if !ok {
		return buf
	}
	keyAt := func(i int) []byte { return p.str(p.u32(ix.entries, i*ix.stride)) }
	if ix.enc == "" {
		lo := sort.Search(ix.n, func(i int) bool { return string(keyAt(i)) >= key })
		for i := lo; i < ix.n && string(keyAt(i)) == key; i++ {
			buf = append(buf, p.u32(ix.entries, i*ix.stride+4))
		}
		return buf
	}
	enc, _ := encodingOf(ix.enc)
	k, ok := enc.encode(key)
	if !ok {
		return buf
	}
	hi := sort.Search(ix.n, func(i int) bool { return string(keyAt(i)) > k })
	if hi == 0 {
		return buf
	}
	seg := keyAt(hi - 1)
	lo := hi - 1
	for lo > 0 && bytes.Equal(keyAt(lo-1), seg) {
		lo--
	}
	for i := lo; i < hi; i++ {
		if string(p.str(p.u32(ix.entries, i*ix.stride+4))) >= k {
			buf = append(buf, p.u32(ix.entries, i*ix.stride+8))
		}
	}
	return buf
}
