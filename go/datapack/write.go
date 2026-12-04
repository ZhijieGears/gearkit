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
	cols := map[string]bool{}
	for _, c := range meta.Columns {
		cols[c] = true
	}
	for _, r := range rows {
		if r.From >= r.To {
			return nil, fmt.Errorf("row %v: empty period", r.Values)
		}
		for c := range r.Values {
			if !cols[c] {
				return nil, fmt.Errorf("row %v: column %q not in meta", r.Values, c)
			}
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
			w.u32(intern(r.Values[c]))
		}
	}
	names := make([]string, 0, len(meta.Keys))
	for name, kc := range meta.Keys {
		for _, c := range kc {
			if !cols[c] {
				return nil, fmt.Errorf("index %q: column %q not in meta", name, c)
			}
		}
		names = append(names, name)
	}
	sort.Strings(names)
	w.u32(len(names))
	for _, name := range names {
		type entry struct {
			key string
			row int
		}
		var es []entry
		for i, r := range rows {
			seen := map[string]bool{}
			for _, c := range meta.Keys[name] {
				if v := r.Values[c]; v != "" && !seen[v] {
					seen[v] = true
					es = append(es, entry{v, i})
				}
			}
		}
		sort.SliceStable(es, func(i, j int) bool {
			if es[i].key != es[j].key {
				return es[i].key < es[j].key
			}
			return rows[es[i].row].From < rows[es[j].row].From
		})
		for i := 1; i < len(es); i++ {
			a, c := rows[es[i-1].row], rows[es[i].row]
			if es[i].key == es[i-1].key && a.To > c.From {
				return nil, fmt.Errorf("index %q: periods of %q overlap", name, es[i].key)
			}
		}
		w.u32(intern(name))
		w.u32(len(es))
		for _, e := range es {
			w.u32(intern(e.key))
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
