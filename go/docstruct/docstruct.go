// Package docstruct is the document structure that Gears exchange: the Go types of the contract fragment
// contract/docstruct.yaml at the root of gearkit, which defines every field and rule. The types implement ogen's
// json.Marshaler and json.Unmarshaler, so a Gear's contract that references the fragment uses them in its
// generated code (x-ogen-type); decoding a Document, Element, Page, Box or Span also validates it against the
// fragment's rules. A Gear copies the fragment next to its contract with cmd/fragment.
package docstruct

import (
	_ "embed"
)

// Fragment is contract/docstruct.yaml, the language-neutral definition, as of this version of the module.
//
//go:generate cp ../../contract/docstruct.yaml docstruct.yaml
//go:embed docstruct.yaml
var Fragment []byte

const (
	Point = "pt"
	Pixel = "px"
)

const (
	Title      = "title"
	Heading    = "heading"
	Paragraph  = "paragraph"
	ListItem   = "list_item"
	Code       = "code"
	Formula    = "formula"
	Caption    = "caption"
	Footnote   = "footnote"
	PageHeader = "page_header"
	PageFooter = "page_footer"
	Table      = "table"
	Row        = "row"
	Cell       = "cell"
	Figure     = "figure"
	Group      = "group"
)

const (
	MaxDepth    = 64
	MaxItems    = 1_000_000
	MaxText     = 4_000_000
	MaxID       = 1000
	MaxType     = 64
	MaxLevel    = 9
	MaxCellSpan = 1_000_000
)

type Document struct {
	Unit     string    `json:"unit,omitempty"`
	Pages    []Page    `json:"pages,omitempty"`
	Elements []Element `json:"elements"`
}

type Page struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type Element struct {
	Type     string    `json:"type"`
	ID       string    `json:"id,omitempty"`
	Text     string    `json:"text,omitempty"`
	Level    int       `json:"level,omitempty"`
	Page     int       `json:"page,omitempty"`
	Box      *Box      `json:"box,omitempty"`
	RowSpan  int       `json:"row_span,omitempty"`
	ColSpan  int       `json:"col_span,omitempty"`
	Children []Element `json:"children,omitempty"`
}

type Box struct {
	X0 float64 `json:"x0"`
	Y0 float64 `json:"y0"`
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
}

type Span struct {
	Element string `json:"element,omitempty"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
	Page    int    `json:"page,omitempty"`
	Box     *Box   `json:"box,omitempty"`
}
