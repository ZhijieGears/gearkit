package datapack

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

func FromCSV(t Provided, version string, r io.Reader) ([]byte, error) {
	cr := csv.NewReader(r)
	head, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("csv header: %w", err)
	}
	want := append([]string{"valid_from", "valid_to"}, t.Columns...)
	for _, c := range want {
		if !slices.Contains(head, c) {
			return nil, fmt.Errorf("csv has no column %q", c)
		}
	}
	for _, c := range head {
		if !slices.Contains(want, c) {
			return nil, fmt.Errorf("csv column %q is not a column of %s", c, t.Name)
		}
	}
	var rows []Row
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		row := Row{From: OpenFrom, To: OpenTo, Values: map[string]string{}}
		for i, c := range head {
			v := rec[i]
			switch c {
			case "valid_from", "valid_to":
				if v == "" {
					continue
				}
				d, err := time.Parse(time.DateOnly, v)
				if err != nil {
					return nil, fmt.Errorf("line %d: %s: %w", line, c, err)
				}
				if c == "valid_from" {
					row.From = Day(d)
				} else {
					row.To = Day(d)
				}
			default:
				row.Values[c] = v
			}
		}
		rows = append(rows, row)
	}
	b, err := Build(Meta{Name: t.Name, Version: version, Columns: t.Columns, Keys: t.Keys}, rows)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", t.Name, err)
	}
	return b, nil
}
