package datapack

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
)

type Row struct {
	From, To int64
	Values   map[string]string
}

var errTooLarge = errors.New("data package too large for its format")

type writer struct {
	b   bytes.Buffer
	err error
}

func (w *writer) append32(b []byte, v int) []byte {
	if v < 0 || v > math.MaxUint32 {
		w.err = errTooLarge
		return b
	}
	return binary.LittleEndian.AppendUint32(b, uint32(v))
}

func (w *writer) u32(v int) {
	w.b.Write(w.append32(nil, v))
}

func (w *writer) day(d int64) {
	if d < OpenFrom || d > OpenTo {
		w.err = fmt.Errorf("day %d out of range", d)
		return
	}
	w.u32(int(d + bias))
}

func Build(meta Meta, rows []Row) ([]byte, error) {
	if err := checkUpdates(meta.Version, meta.Updates, meta.Covers); err != nil {
		return nil, err
	}
	cols := map[string]bool{}
	for _, c := range meta.Columns {
		cols[c] = true
	}
	for _, r := range rows {
		if r.From >= r.To {
			return nil, fmt.Errorf("row %v: empty period", r.Values)
		}
		if meta.Snapshot && (r.From != OpenFrom || r.To != OpenTo) {
			return nil, fmt.Errorf("row %v: a snapshot has no periods", r.Values)
		}
		for c := range r.Values {
			if !cols[c] {
				return nil, fmt.Errorf("row %v: column %q not in meta", r.Values, c)
			}
		}
	}
	indexes := map[string][]entry{}
	encoded := map[string]func(string) (string, bool){}
	for name, rg := range meta.Ranges {
		es, err := segments(name, rg, cols, rows)
		if err != nil {
			return nil, err
		}
		indexes[name] = es
		for _, c := range []string{rg.Start, rg.End} {
			if _, ok := encoded[c]; ok {
				return nil, fmt.Errorf("column %q is in two range indexes", c)
			}
			enc, _ := encodingOf(rg.Encoding)
			encoded[c] = enc.encode
		}
	}
	w := &writer{}
	blob := []byte{0, 0, 0, 0}
	offsets := map[string]int{"": 0}
	intern := func(s string) int {
		if o, ok := offsets[s]; ok {
			return o
		}
		o := len(blob)
		blob = w.append32(blob, len(s))
		blob = append(blob, s...)
		offsets[s] = o
		return o
	}
	w.b.WriteString(magic)
	w.u32(Format)
	mj, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	w.u32(len(mj))
	w.b.Write(mj)
	w.b.Write(make([]byte, (4-w.b.Len()%4)%4))
	w.u32(len(rows))
	w.u32(len(meta.Columns))
	for _, r := range rows {
		w.day(r.From)
		w.day(r.To)
		for _, c := range meta.Columns {
			v := r.Values[c]
			if e, ok := encoded[c]; ok && v != "" {
				v, _ = e(v)
			}
			w.u32(intern(v))
		}
	}
	for name, kc := range meta.Keys {
		if _, ok := meta.Ranges[name]; ok {
			return nil, fmt.Errorf("index %q is both exact and range", name)
		}
		for _, c := range kc {
			if !cols[c] {
				return nil, fmt.Errorf("index %q: column %q not in meta", name, c)
			}
		}
		var es []entry
		for i, r := range rows {
			seen := map[string]bool{}
			for _, c := range kc {
				if v := r.Values[c]; v != "" && !seen[v] {
					seen[v] = true
					es = append(es, entry{key: v, row: i})
				}
			}
		}
		indexes[name] = es
	}
	names := make([]string, 0, len(indexes))
	for name := range indexes {
		names = append(names, name)
	}
	sort.Strings(names)
	w.u32(len(names))
	for _, name := range names {
		es := indexes[name]
		sort.SliceStable(es, func(i, j int) bool {
			if es[i].key != es[j].key {
				return es[i].key < es[j].key
			}
			return rows[es[i].row].From < rows[es[j].row].From
		})
		for i := 1; i < len(es); i++ {
			a, c := rows[es[i-1].row], rows[es[i].row]
			if es[i].key == es[i-1].key && a.To > c.From {
				return nil, fmt.Errorf("index %q: periods of %q overlap: %v and %v", name, es[i].key, a.Values, c.Values)
			}
		}
		_, isRange := meta.Ranges[name]
		w.u32(intern(name))
		if isRange {
			w.u32(kindRange)
		} else {
			w.u32(kindExact)
		}
		w.u32(len(es))
		for _, e := range es {
			w.u32(intern(e.key))
			if isRange {
				w.u32(intern(e.end))
			}
			w.u32(e.row)
		}
	}
	w.u32(len(blob))
	w.b.Write(blob)
	if w.err != nil {
		return nil, w.err
	}
	return w.b.Bytes(), nil
}

type entry struct {
	key, end string
	row      int
}

func segments(name string, rg Range, cols map[string]bool, rows []Row) ([]entry, error) {
	e, ok := encodingOf(rg.Encoding)
	encode := e.encode
	if !ok {
		return nil, fmt.Errorf("range index %q: unknown key encoding %q", name, rg.Encoding)
	}
	if !cols[rg.Start] || !cols[rg.End] {
		return nil, fmt.Errorf("range index %q: columns %q and %q must be in meta", name, rg.Start, rg.End)
	}
	type span struct {
		start, end string
		row        int
	}
	var spans []span
	cut := map[string]bool{}
	for i, r := range rows {
		if r.Values[rg.Start] == "" && r.Values[rg.End] == "" {
			continue
		}
		a, okA := encode(r.Values[rg.Start])
		b, okB := encode(r.Values[rg.End])
		if !okA || !okB || a > b || len(a) != len(b) {
			return nil, fmt.Errorf("range index %q: row %v has no valid range", name, r.Values)
		}
		spans = append(spans, span{a, b, i})
		cut[a] = true
		if n, ok := after(b); ok {
			cut[n] = true
		}
	}
	bounds := make([]string, 0, len(cut))
	for k := range cut {
		bounds = append(bounds, k)
	}
	sort.Strings(bounds)
	var out []entry
	for _, sp := range spans {
		for i := sort.SearchStrings(bounds, sp.start); i < len(bounds) && bounds[i] <= sp.end; i++ {
			out = append(out, entry{bounds[i], sp.end, sp.row})
		}
	}
	return out, nil
}

func after(k string) (string, bool) {
	b := []byte(k)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b), true
		}
		b[i] = 0
	}
	return "", false
}
