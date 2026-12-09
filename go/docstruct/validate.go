package docstruct

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (d *Document) Validate() error {
	switch d.Unit {
	case "", Point, Pixel:
	default:
		return fmt.Errorf("/unit: %q is not pt or px", d.Unit)
	}
	if len(d.Pages) > MaxItems {
		return fmt.Errorf("/pages: more than %d pages", MaxItems)
	}
	for i := range d.Pages {
		if err := d.Pages[i].Validate(); err != nil {
			return fmt.Errorf("/pages/%d: %w", i, err)
		}
	}
	if len(d.Elements) > MaxItems {
		return fmt.Errorf("/elements: more than %d elements", MaxItems)
	}
	v := validator{pages: len(d.Pages)}
	return v.list(d.Elements, "elements")
}

func (e *Element) Validate() error {
	v := validator{root: 1}
	if err := v.element(e); err != nil {
		if len(v.path) == 0 {
			return err
		}
		return fmt.Errorf("%s: %w", v.pointer(), err)
	}
	return nil
}

func (p *Page) Validate() error {
	if !(p.Width > 0) || !(p.Height > 0) || math.IsInf(p.Width, 0) || math.IsInf(p.Height, 0) {
		return fmt.Errorf("page size %gx%g is not positive and finite", p.Width, p.Height)
	}
	return nil
}

func (b *Box) Validate() error {
	for _, c := range [4]float64{b.X0, b.Y0, b.X1, b.Y1} {
		if math.IsNaN(c) || math.IsInf(c, 0) {
			return errors.New("box corner is not finite")
		}
	}
	if b.X0 > b.X1 || b.Y0 > b.Y1 {
		return fmt.Errorf("box (%g, %g, %g, %g) has x0 > x1 or y0 > y1", b.X0, b.Y0, b.X1, b.Y1)
	}
	return nil
}

func (s *Span) Validate() error {
	switch {
	case s.Element != "" && utf8.RuneCountInString(s.Element) > MaxID:
		return fmt.Errorf("span element is longer than %d code points", MaxID)
	case s.Start < 0 || s.End < s.Start:
		return fmt.Errorf("span %d..%d is not 0 <= start <= end", s.Start, s.End)
	case s.Page < 0:
		return fmt.Errorf("span page %d is not 1 or more", s.Page)
	}
	if s.Box != nil {
		return s.Box.Validate()
	}
	return nil
}

type validator struct {
	root  int
	pages int
	path  []step
	ids   map[string]struct{}
}

type step struct {
	list  string
	index int
}

func (v *validator) pointer() string {
	var b strings.Builder
	for _, s := range v.path {
		b.WriteByte('/')
		b.WriteString(s.list)
		b.WriteByte('/')
		b.WriteString(strconv.Itoa(s.index))
	}
	return b.String()
}

func (v *validator) list(elems []Element, name string) error {
	for i := range elems {
		v.path = append(v.path, step{name, i})
		if err := v.element(&elems[i]); err != nil {
			return fmt.Errorf("%s: %w", v.pointer(), err)
		}
		v.path = v.path[:len(v.path)-1]
	}
	return nil
}

func (v *validator) element(e *Element) error {
	if v.root+len(v.path) > MaxDepth {
		return fmt.Errorf("elements nest more than %d levels deep", MaxDepth)
	}
	if err := checkType(e.Type); err != nil {
		return err
	}
	if e.ID != "" {
		if utf8.RuneCountInString(e.ID) > MaxID {
			return fmt.Errorf("id is longer than %d code points", MaxID)
		}
		if v.ids == nil {
			v.ids = make(map[string]struct{})
		}
		if _, dup := v.ids[e.ID]; dup {
			return fmt.Errorf("id %q is not unique", e.ID)
		}
		v.ids[e.ID] = struct{}{}
	}
	if len(e.Text) > MaxText && utf8.RuneCountInString(e.Text) > MaxText {
		return fmt.Errorf("text is longer than %d code points", MaxText)
	}
	if e.Text != "" && len(e.Children) > 0 {
		return errors.New("an element has text or children, not both")
	}
	if e.Level != 0 {
		if e.Type != Heading && e.Type != ListItem {
			return fmt.Errorf("level is only for %s and %s, not %s", Heading, ListItem, e.Type)
		}
		if e.Level < 1 || e.Level > MaxLevel {
			return fmt.Errorf("level %d is not 1 to %d", e.Level, MaxLevel)
		}
	}
	if e.Page < 0 || (v.pages > 0 && e.Page > v.pages) {
		return fmt.Errorf("page %d is not 1 to the number of pages", e.Page)
	}
	if e.Box != nil {
		if err := e.Box.Validate(); err != nil {
			return err
		}
	}
	if e.RowSpan != 0 || e.ColSpan != 0 {
		if e.Type != Cell {
			return fmt.Errorf("row_span and col_span are only for %s, not %s", Cell, e.Type)
		}
		if e.RowSpan < 0 || e.RowSpan > MaxCellSpan || e.ColSpan < 0 || e.ColSpan > MaxCellSpan {
			return fmt.Errorf("row_span %d or col_span %d is not 1 to %d", e.RowSpan, e.ColSpan, MaxCellSpan)
		}
	}
	if len(e.Children) > MaxItems {
		return fmt.Errorf("more than %d children", MaxItems)
	}
	for i := range e.Children {
		v.path = append(v.path, step{"children", i})
		if err := v.element(&e.Children[i]); err != nil {
			return err
		}
		v.path = v.path[:len(v.path)-1]
	}
	return nil
}

func checkType(t string) error {
	if t == "" || len(t) > MaxType || t[0] < 'a' || t[0] > 'z' {
		return fmt.Errorf("type %q is not 1 to %d of a-z, 0-9 and _ starting with a letter", t, MaxType)
	}
	for i := 1; i < len(t); i++ {
		if c := t[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return fmt.Errorf("type %q is not 1 to %d of a-z, 0-9 and _ starting with a letter", t, MaxType)
		}
	}
	return nil
}
