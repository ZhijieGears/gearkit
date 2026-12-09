package docstruct

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/go-faster/jx"
	"github.com/go-faster/yaml"
	"github.com/ogen-go/ogen"
	ogenjson "github.com/ogen-go/ogen/json"
)

var (
	_ ogenjson.Marshaler   = (*Document)(nil)
	_ ogenjson.Unmarshaler = (*Document)(nil)
	_ ogenjson.Marshaler   = (*Page)(nil)
	_ ogenjson.Unmarshaler = (*Page)(nil)
	_ ogenjson.Marshaler   = (*Element)(nil)
	_ ogenjson.Unmarshaler = (*Element)(nil)
	_ ogenjson.Marshaler   = (*Box)(nil)
	_ ogenjson.Unmarshaler = (*Box)(nil)
	_ ogenjson.Marshaler   = (*Span)(nil)
	_ ogenjson.Unmarshaler = (*Span)(nil)
)

func TestFragmentIsTheRootFile(t *testing.T) {
	root, err := os.ReadFile("../../contract/docstruct.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(root, Fragment) {
		t.Fatal("go/docstruct/docstruct.yaml differs from contract/docstruct.yaml: run go generate ./docstruct/...")
	}
}

type schema struct {
	XOgenType  string             `yaml:"x-ogen-type"`
	Required   []string           `yaml:"required"`
	Properties map[string]*schema `yaml:"properties"`
	Ref        string             `yaml:"$ref"`
	Enum       []string           `yaml:"enum"`
	Extensible []string           `yaml:"x-extensible-enum"`
	MaxLength  *int               `yaml:"maxLength"`
	MaxItems   *int               `yaml:"maxItems"`
	Minimum    *float64           `yaml:"minimum"`
	Maximum    *int               `yaml:"maximum"`
	Items      *schema            `yaml:"items"`
}

func fragmentSchemas(t *testing.T) map[string]*schema {
	t.Helper()
	if _, err := ogen.Parse(Fragment); err != nil {
		t.Fatalf("the fragment is not an OpenAPI document: %v", err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]*schema `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(Fragment, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Components.Schemas
}

func TestTypesMatchFragment(t *testing.T) {
	types := map[string]reflect.Type{
		"Document": reflect.TypeFor[Document](),
		"Page":     reflect.TypeFor[Page](),
		"Element":  reflect.TypeFor[Element](),
		"Box":      reflect.TypeFor[Box](),
		"Span":     reflect.TypeFor[Span](),
	}
	schemas := fragmentSchemas(t)
	if got, want := slices.Sorted(mapKeys(schemas)), slices.Sorted(mapKeys(types)); !slices.Equal(got, want) {
		t.Fatalf("schemas %v, Go types %v", got, want)
	}
	for name, typ := range types {
		s := schemas[name]
		if want := "github.com/ZhijieGears/gearkit/go/docstruct." + name; s.XOgenType != want {
			t.Errorf("%s: x-ogen-type %q, want %q", name, s.XOgenType, want)
		}
		var props, required []string
		for f := range typ.Fields() {
			tag, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			props = append(props, tag)
			if opts != "omitempty" {
				required = append(required, tag)
			}
		}
		if got := slices.Sorted(mapKeys(s.Properties)); !slices.Equal(got, slices.Sorted(slices.Values(props))) {
			t.Errorf("%s: properties %v, Go fields %v", name, got, props)
		}
		if got := slices.Sorted(slices.Values(s.Required)); !slices.Equal(got, slices.Sorted(slices.Values(required))) {
			t.Errorf("%s: required %v, Go fields without omitempty %v", name, got, required)
		}
	}
}

func TestLimitsMatchFragment(t *testing.T) {
	s := fragmentSchemas(t)
	el := s["Element"].Properties
	checks := []struct {
		what      string
		got, want int
	}{
		{"Document.pages maxItems", *s["Document"].Properties["pages"].MaxItems, MaxItems},
		{"Document.elements maxItems", *s["Document"].Properties["elements"].MaxItems, MaxItems},
		{"Element.children maxItems", *el["children"].MaxItems, MaxItems},
		{"Element.type maxLength", *el["type"].MaxLength, MaxType},
		{"Element.id maxLength", *el["id"].MaxLength, MaxID},
		{"Span.element maxLength", *s["Span"].Properties["element"].MaxLength, MaxID},
		{"Element.text maxLength", *el["text"].MaxLength, MaxText},
		{"Element.level maximum", *el["level"].Maximum, MaxLevel},
		{"Element.row_span maximum", *el["row_span"].Maximum, MaxCellSpan},
		{"Element.col_span maximum", *el["col_span"].Maximum, MaxCellSpan},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s: fragment %d, Go %d", c.what, c.got, c.want)
		}
	}
	if got := s["Document"].Properties["unit"].Enum; !slices.Equal(got, []string{Point, Pixel}) {
		t.Errorf("units %v", got)
	}
	types := []string{Title, Heading, Paragraph, ListItem, Code, Formula, Caption, Footnote, PageHeader, PageFooter, Table, Row, Cell, Figure, Group}
	if got := el["type"].Extensible; !slices.Equal(got, types) {
		t.Errorf("element types %v, Go constants %v", got, types)
	}
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func decodeDoc(b []byte) (Document, error) {
	var d Document
	err := d.Decode(jx.DecodeBytes(b))
	return d, err
}

func encode(m interface{ Encode(*jx.Encoder) }) []byte {
	var e jx.Encoder
	m.Encode(&e)
	return e.Bytes()
}

func TestExampleRoundTrip(t *testing.T) {
	b, err := os.ReadFile("testdata/example.json")
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.TrimSpace(b)
	d, err := decodeDoc(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := encode(&d); !bytes.Equal(got, b) {
		t.Fatalf("round trip:\n got %s\nwant %s", got, b)
	}
	var std Document
	if err := json.Unmarshal(b, &std); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(std, d) {
		t.Fatalf("encoding/json reads\n%+v\nDecode reads\n%+v", std, d)
	}
	if std, err := json.Marshal(&d); err != nil || !bytes.Equal(std, b) {
		t.Fatalf("encoding/json writes %s, %v", std, err)
	}
	cell := d.Elements[6].Children[1].Children[0]
	if cell.Type != Cell || cell.Children[0].Text != "北京" || d.Elements[6].Children[0].Children[0].ColSpan != 2 {
		t.Fatalf("table read as %+v", d.Elements[6])
	}
}

func TestDecodeRejects(t *testing.T) {
	ok := `{"type":"paragraph","text":"a"}`
	cases := []struct {
		name, doc, want string
	}{
		{"elements missing", `{}`, "elements is required"},
		{"unit", `{"unit":"cm","elements":[]}`, `/unit: "cm"`},
		{"page size", `{"pages":[{"width":0,"height":1}],"elements":[]}`, "/pages/0: page size"},
		{"page size missing", `{"pages":[{"width":1}],"elements":[]}`, "width and height are required"},
		{"type missing", `{"elements":[{"text":"a"}]}`, "type is required"},
		{"type empty", `{"elements":[{"type":""}]}`, `/elements/0: type ""`},
		{"type pattern", `{"elements":[{"type":"Para"}]}`, `type "Para"`},
		{"type long", `{"elements":[{"type":"` + strings.Repeat("a", MaxType+1) + `"}]}`, "type"},
		{"id empty", `{"elements":[{"type":"paragraph","id":""}]}`, "id: empty"},
		{"id long", `{"elements":[{"type":"paragraph","id":"` + strings.Repeat("é", MaxID+1) + `"}]}`, "id is longer"},
		{"id duplicate", `{"elements":[` + ok + `,{"type":"group","children":[{"type":"paragraph","id":"x"},{"type":"paragraph","id":"x"}]}]}`, `/elements/1/children/1: id "x" is not unique`},
		{"text and children", `{"elements":[{"type":"cell","text":"a","children":[` + ok + `]}]}`, "text or children"},
		{"level zero", `{"elements":[{"type":"heading","level":0}]}`, "level: 0"},
		{"level high", `{"elements":[{"type":"heading","level":10}]}`, "level 10"},
		{"level on paragraph", `{"elements":[{"type":"paragraph","level":1}]}`, "level is only for"},
		{"page zero", `{"elements":[{"type":"paragraph","page":0}]}`, "page: 0"},
		{"page beyond pages", `{"pages":[{"width":1,"height":1}],"elements":[{"type":"paragraph","page":2}]}`, "page 2"},
		{"box order", `{"elements":[{"type":"paragraph","box":{"x0":2,"y0":0,"x1":1,"y1":1}}]}`, "x0 > x1"},
		{"box missing corner", `{"elements":[{"type":"paragraph","box":{"x0":0,"y0":0,"x1":1}}]}`, "are required"},
		{"span on paragraph", `{"elements":[{"type":"paragraph","row_span":2}]}`, "only for cell"},
		{"span zero", `{"elements":[{"type":"cell","col_span":0}]}`, "col_span: 0"},
		{"text not a string", `{"elements":[{"type":"paragraph","text":null}]}`, "text"},
		{"children not an array", `{"elements":[{"type":"group","children":{}}]}`, "children"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := decodeDoc([]byte(c.doc))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want one containing %q", err, c.want)
			}
		})
	}
}

func nested(levels int) string {
	return strings.Repeat(`{"type":"group","children":[`, levels-1) + `{"type":"paragraph","text":"a"}` + strings.Repeat(`]}`, levels-1)
}

func TestDepth(t *testing.T) {
	if _, err := decodeDoc([]byte(`{"elements":[` + nested(MaxDepth) + `]}`)); err != nil {
		t.Fatalf("%d levels: %v", MaxDepth, err)
	}
	if _, err := decodeDoc([]byte(`{"elements":[` + nested(MaxDepth+1) + `]}`)); err == nil || !strings.Contains(err.Error(), "levels deep") {
		t.Fatalf("%d levels: %v", MaxDepth+1, err)
	}
	d := Document{Elements: []Element{{Type: Paragraph, Text: "a"}}}
	for range MaxDepth {
		d.Elements = []Element{{Type: Group, Children: d.Elements}}
	}
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "levels deep") {
		t.Fatalf("Validate: %v", err)
	}
	var el Element
	if err := el.Decode(jx.DecodeStr(nested(MaxDepth))); err != nil {
		t.Fatalf("element of %d levels: %v", MaxDepth, err)
	}
	if err := el.Decode(jx.DecodeStr(nested(MaxDepth + 1))); err == nil {
		t.Fatalf("element of %d levels read", MaxDepth+1)
	}
}

func TestElementDecodePointer(t *testing.T) {
	var el Element
	err := el.Decode(jx.DecodeStr(`{"type":"table","children":[{"type":"row","children":[{"type":"cell","level":1}]}]}`))
	if err == nil || !strings.HasPrefix(err.Error(), "/children/0/children/0: level is only for") {
		t.Fatalf("error %v", err)
	}
}

func TestSpan(t *testing.T) {
	for _, in := range []string{
		`{"start":0,"end":0}`,
		`{"element":"body/2","start":3,"end":10,"page":1,"box":{"x0":0,"y0":0,"x1":1,"y1":1}}`,
		`{"element":"/elements/3/children/0","start":0,"end":1}`,
	} {
		var s Span
		if err := s.Decode(jx.DecodeStr(in)); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := string(encode(&s)); got != in {
			t.Fatalf("round trip %s, want %s", got, in)
		}
	}
	for in, want := range map[string]string{
		`{"start":0}`:                                             "start and end are required",
		`{"start":5,"end":4}`:                                     "not 0 <= start <= end",
		`{"start":-1,"end":4}`:                                    "not 0 <= start <= end",
		`{"start":0,"end":1,"page":0}`:                            "page 0",
		`{"element":"","start":0,"end":1}`:                        "element is empty",
		`{"start":0,"end":1,"box":{"x0":1}}`:                      "are required",
		`{"start":0,"end":1,"box":{"x0":1,"y0":0,"x1":0,"y1":1}}`: "x0 > x1",
	} {
		var s Span
		if err := s.Decode(jx.DecodeStr(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: error %v, want %q", in, err, want)
		}
	}
}

func TestBoxAndPage(t *testing.T) {
	var b Box
	if err := b.Decode(jx.DecodeStr(`{"x0":1,"y0":2,"x1":1,"y1":3}`)); err != nil || b != (Box{1, 2, 1, 3}) {
		t.Fatalf("box %+v, %v", b, err)
	}
	if err := b.Decode(jx.DecodeStr(`{"x0":1,"y0":3,"x1":1,"y1":2}`)); err == nil {
		t.Fatal("y0 > y1 read")
	}
	var p Page
	if err := p.Decode(jx.DecodeStr(`{"width":612,"height":792}`)); err != nil || p != (Page{612, 792}) {
		t.Fatalf("page %+v, %v", p, err)
	}
	if err := p.Decode(jx.DecodeStr(`{"width":612,"height":-1}`)); err == nil {
		t.Fatal("negative height read")
	}
}
