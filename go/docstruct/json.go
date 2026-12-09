package docstruct

import (
	"errors"
	"fmt"

	"github.com/go-faster/jx"
)

func (d *Document) Encode(e *jx.Encoder) {
	e.ObjStart()
	if d.Unit != "" {
		e.FieldStart("unit")
		e.Str(d.Unit)
	}
	if len(d.Pages) > 0 {
		e.FieldStart("pages")
		e.ArrStart()
		for i := range d.Pages {
			d.Pages[i].Encode(e)
		}
		e.ArrEnd()
	}
	e.FieldStart("elements")
	encodeElements(e, d.Elements)
	e.ObjEnd()
}

func (d *Document) Decode(dec *jx.Decoder) error {
	*d = Document{}
	var hasElements bool
	err := dec.ObjBytes(func(dec *jx.Decoder, key []byte) error {
		var err error
		switch string(key) {
		case "unit":
			d.Unit, err = dec.Str()
		case "pages":
			err = dec.Arr(func(dec *jx.Decoder) error {
				var p Page
				if err := p.decode(dec); err != nil {
					return err
				}
				d.Pages = append(d.Pages, p)
				return nil
			})
		case "elements":
			hasElements = true
			d.Elements, err = decodeElements(dec, 1)
		default:
			err = dec.Skip()
		}
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("document: %w", err)
	}
	if !hasElements {
		return errors.New("document: elements is required")
	}
	return d.Validate()
}

func (p *Page) Encode(e *jx.Encoder) {
	e.ObjStart()
	e.FieldStart("width")
	e.Float64(p.Width)
	e.FieldStart("height")
	e.Float64(p.Height)
	e.ObjEnd()
}

func (p *Page) Decode(d *jx.Decoder) error {
	if err := p.decode(d); err != nil {
		return err
	}
	return p.Validate()
}

func (p *Page) decode(d *jx.Decoder) error {
	*p = Page{}
	var w, h bool
	err := d.ObjBytes(func(d *jx.Decoder, key []byte) error {
		var err error
		switch string(key) {
		case "width":
			w = true
			p.Width, err = d.Float64()
		case "height":
			h = true
			p.Height, err = d.Float64()
		default:
			err = d.Skip()
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("page: %w", err)
	}
	if !w || !h {
		return errors.New("page: width and height are required")
	}
	return nil
}

func (el *Element) Encode(e *jx.Encoder) {
	e.ObjStart()
	e.FieldStart("type")
	e.Str(el.Type)
	if el.ID != "" {
		e.FieldStart("id")
		e.Str(el.ID)
	}
	if el.Text != "" {
		e.FieldStart("text")
		e.Str(el.Text)
	}
	if el.Level != 0 {
		e.FieldStart("level")
		e.Int(el.Level)
	}
	if el.Page != 0 {
		e.FieldStart("page")
		e.Int(el.Page)
	}
	if el.Box != nil {
		e.FieldStart("box")
		el.Box.Encode(e)
	}
	if el.RowSpan != 0 {
		e.FieldStart("row_span")
		e.Int(el.RowSpan)
	}
	if el.ColSpan != 0 {
		e.FieldStart("col_span")
		e.Int(el.ColSpan)
	}
	if len(el.Children) > 0 {
		e.FieldStart("children")
		encodeElements(e, el.Children)
	}
	e.ObjEnd()
}

func (el *Element) Decode(d *jx.Decoder) error {
	if err := el.decode(d, 1); err != nil {
		return err
	}
	return el.Validate()
}

func encodeElements(e *jx.Encoder, elems []Element) {
	e.ArrStart()
	for i := range elems {
		elems[i].Encode(e)
	}
	e.ArrEnd()
}

func decodeElements(d *jx.Decoder, level int) ([]Element, error) {
	if level > MaxDepth {
		return nil, fmt.Errorf("elements nest more than %d levels deep", MaxDepth)
	}
	var out []Element
	i := 0
	err := d.Arr(func(d *jx.Decoder) error {
		out = append(out, Element{})
		if err := out[len(out)-1].decode(d, level); err != nil {
			return fmt.Errorf("%d: %w", i, err)
		}
		i++
		return nil
	})
	return out, err
}

func (el *Element) decode(d *jx.Decoder, level int) error {
	*el = Element{}
	var hasType bool
	var zero string
	err := d.ObjBytes(func(d *jx.Decoder, key []byte) error {
		var err error
		k := string(key)
		switch k {
		case "type":
			hasType = true
			el.Type, err = d.Str()
		case "id":
			el.ID, err = d.Str()
			if err == nil && el.ID == "" {
				zero = k
			}
		case "text":
			el.Text, err = d.Str()
		case "level", "page", "row_span", "col_span":
			var n int
			n, err = d.Int()
			if err == nil && n == 0 {
				zero = k
			}
			switch k {
			case "level":
				el.Level = n
			case "page":
				el.Page = n
			case "row_span":
				el.RowSpan = n
			default:
				el.ColSpan = n
			}
		case "box":
			el.Box = new(Box)
			err = el.Box.decode(d)
		case "children":
			el.Children, err = decodeElements(d, level+1)
		default:
			err = d.Skip()
		}
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		return nil
	})
	switch {
	case err != nil:
		return err
	case !hasType:
		return errors.New("type is required")
	case zero == "id":
		return errors.New("id: empty")
	case zero != "":
		return fmt.Errorf("%s: 0 is not 1 or more", zero)
	}
	return nil
}

func (b *Box) Encode(e *jx.Encoder) {
	e.ObjStart()
	e.FieldStart("x0")
	e.Float64(b.X0)
	e.FieldStart("y0")
	e.Float64(b.Y0)
	e.FieldStart("x1")
	e.Float64(b.X1)
	e.FieldStart("y1")
	e.Float64(b.Y1)
	e.ObjEnd()
}

func (b *Box) Decode(d *jx.Decoder) error {
	if err := b.decode(d); err != nil {
		return err
	}
	return b.Validate()
}

func (b *Box) decode(d *jx.Decoder) error {
	*b = Box{}
	var seen uint8
	err := d.ObjBytes(func(d *jx.Decoder, key []byte) error {
		var err error
		switch string(key) {
		case "x0":
			seen |= 1
			b.X0, err = d.Float64()
		case "y0":
			seen |= 2
			b.Y0, err = d.Float64()
		case "x1":
			seen |= 4
			b.X1, err = d.Float64()
		case "y1":
			seen |= 8
			b.Y1, err = d.Float64()
		default:
			err = d.Skip()
		}
		return err
	})
	if err != nil {
		return err
	}
	if seen != 15 {
		return errors.New("x0, y0, x1 and y1 are required")
	}
	return nil
}

func (s *Span) Encode(e *jx.Encoder) {
	e.ObjStart()
	if s.Element != "" {
		e.FieldStart("element")
		e.Str(s.Element)
	}
	e.FieldStart("start")
	e.Int(s.Start)
	e.FieldStart("end")
	e.Int(s.End)
	if s.Page != 0 {
		e.FieldStart("page")
		e.Int(s.Page)
	}
	if s.Box != nil {
		e.FieldStart("box")
		s.Box.Encode(e)
	}
	e.ObjEnd()
}

func (s *Span) Decode(d *jx.Decoder) error {
	*s = Span{}
	var start, end, page, element bool
	err := d.ObjBytes(func(d *jx.Decoder, key []byte) error {
		var err error
		switch string(key) {
		case "element":
			element = true
			s.Element, err = d.Str()
		case "start":
			start = true
			s.Start, err = d.Int()
		case "end":
			end = true
			s.End, err = d.Int()
		case "page":
			page = true
			s.Page, err = d.Int()
		case "box":
			s.Box = new(Box)
			err = s.Box.decode(d)
		default:
			err = d.Skip()
		}
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("span: %w", err)
	}
	switch {
	case !start || !end:
		return errors.New("span: start and end are required")
	case page && s.Page == 0:
		return errors.New("span: page 0 is not 1 or more")
	case element && s.Element == "":
		return errors.New("span: element is empty")
	}
	return s.Validate()
}
