package charset

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"

	"golang.org/x/text/transform"
)

func decode(t *testing.T, e Encoding, b []byte) string {
	t.Helper()
	out, _, err := transform.Bytes(e.NewDecoder(), b)
	if err != nil {
		t.Fatalf("%s % X: %v", e, b, err)
	}
	return string(out)
}

func TestTablesAreCurrent(t *testing.T) {
	out := filepath.Join(t.TempDir(), "tables.go")
	if b, err := exec.Command("go", "run", "./internal/gen", "whatwg", out).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("tables.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("tables.go is not what internal/gen writes from whatwg/: run go generate ./charset/...")
	}
}

func TestEveryLabel(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("whatwg", "encodings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var groups []struct {
		Encodings []struct {
			Name   string   `json:"name"`
			Labels []string `json:"labels"`
		} `json:"encodings"`
	}
	if err := json.Unmarshal(raw, &groups); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, g := range groups {
		for _, e := range g.Encodings {
			n++
			for _, l := range e.Labels {
				if got := Lookup(" " + strings.ToUpper(l) + " "); got.Name() != e.Name {
					t.Errorf("Lookup(%q) = %q, want %q", l, got.Name(), e.Name)
				}
			}
		}
	}
	if n != 40 {
		t.Errorf("%d encodings in the standard", n)
	}
	for label, want := range map[string]Encoding{"\"utf-8*en\"": UTF8, "cp936": GBK, "cp932": ShiftJIS, "utf-7": UTF7, "cp850": IBM850, "utf-32": UTF32LE, "nope": 0, "": 0} {
		if got := Lookup(label); got != want {
			t.Errorf("Lookup(%q) = %v, want %v", label, got, want)
		}
	}
}

func readIndex(t *testing.T, name string) map[int]rune {
	t.Helper()
	f, err := os.Open(filepath.Join("whatwg", "index-"+name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	idx := map[int]rune{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "#") || strings.TrimSpace(l) == "" {
			continue
		}
		fs := strings.Fields(l)
		p, _ := strconv.Atoi(fs[0])
		c, _ := strconv.ParseUint(strings.TrimPrefix(fs[1], "0x"), 16, 32)
		idx[p] = rune(c)
	}
	return idx
}

// Every byte of every single-byte encoding decodes as its index (go/charset/whatwg/encodings.json lists them) says, and bytes it has no code point for are U+FFFD.
func TestSingleByteIndexes(t *testing.T) {
	for e := firstSingleByte; e <= lastSingleByte; e++ {
		name := strings.ToLower(e.Name())
		if e == ISO8859_8I {
			name = "iso-8859-8"
		}
		idx := readIndex(t, name)
		for b := range 256 {
			want := string(rune(b))
			if b >= 0x80 {
				want = "\uFFFD"
				if c, ok := idx[b-0x80]; ok {
					want = string(c)
				}
			}
			if got := decode(t, e, []byte{byte(b)}); got != want {
				t.Errorf("%s %02X: %q, want %q", e, b, got, want)
			}
		}
	}
}

func checkPairs(t *testing.T, e Encoding, idx map[int]rune, pointer func(lead, trail int) int, leads, trails [][2]int, special func(p int) (string, bool)) {
	t.Helper()
	bad := 0
	for _, lr := range leads {
		for lead := lr[0]; lead <= lr[1]; lead++ {
			for _, tr := range trails {
				for trail := tr[0]; trail <= tr[1]; trail++ {
					p := pointer(lead, trail)
					want := ""
					if s, ok := special(p); ok {
						want = s
					} else if c, ok := idx[p]; ok {
						want = string(c)
					} else {
						want = "\uFFFD"
						if trail < 0x80 {
							want += string(rune(trail))
						}
					}
					if got := decode(t, e, []byte{byte(lead), byte(trail)}); got != want {
						if bad++; bad < 10 {
							t.Errorf("%s %02X %02X (pointer %d): %q, want %q", e, lead, trail, p, got, want)
						}
					}
				}
			}
		}
	}
	if bad > 0 {
		t.Errorf("%s: %d pairs differ from the index", e, bad)
	}
}

func none(int) (string, bool) { return "", false }

func TestMultiByteIndexes(t *testing.T) {
	gb := readIndex(t, "gb18030")
	gbPointer := func(lead, trail int) int {
		off := 0x40
		if trail >= 0x7F {
			off = 0x41
		}
		return (lead-0x81)*190 + trail - off
	}
	gbTrails := [][2]int{{0x40, 0x7E}, {0x80, 0xFE}}
	for _, e := range []Encoding{GBK, GB18030} {
		checkPairs(t, e, gb, gbPointer, [][2]int{{0x81, 0xFE}}, gbTrails, none)
	}
	big5 := readIndex(t, "big5")
	checkPairs(t, Big5, big5, func(lead, trail int) int {
		off := 0x40
		if trail >= 0x7F {
			off = 0x62
		}
		return (lead-0x81)*157 + trail - off
	}, [][2]int{{0x81, 0xFE}}, [][2]int{{0x40, 0x7E}, {0xA1, 0xFE}}, func(p int) (string, bool) {
		s, ok := map[int]string{1133: "\u00CA\u0304", 1135: "\u00CA\u030C", 1164: "\u00EA\u0304", 1166: "\u00EA\u030C"}[p]
		return s, ok
	})
	kr := readIndex(t, "euc-kr")
	checkPairs(t, EUCKR, kr, func(lead, trail int) int { return (lead-0x81)*190 + trail - 0x41 },
		[][2]int{{0x81, 0xFE}}, [][2]int{{0x41, 0xFE}}, none)
	jis := readIndex(t, "jis0208")
	checkPairs(t, ShiftJIS, jis, func(lead, trail int) int {
		off, leadOff := 0x40, 0x81
		if trail >= 0x7F {
			off = 0x41
		}
		if lead >= 0xA0 {
			leadOff = 0xC1
		}
		return (lead-leadOff)*188 + trail - off
	}, [][2]int{{0x81, 0x9F}, {0xE0, 0xFC}}, [][2]int{{0x40, 0x7E}, {0x80, 0xFC}}, func(p int) (string, bool) {
		if p >= 8836 && p <= 10715 {
			return string(rune(0xE000 - 8836 + p)), true
		}
		return "", false
	})
	checkPairs(t, EUCJP, jis, func(lead, trail int) int { return (lead-0xA1)*94 + trail - 0xA1 },
		[][2]int{{0xA1, 0xFE}}, [][2]int{{0xA1, 0xFE}}, none)
	jis0212 := readIndex(t, "jis0212")
	bad := 0
	for lead := 0xA1; lead <= 0xFE; lead++ {
		for trail := 0xA1; trail <= 0xFE; trail++ {
			want := "\uFFFD"
			if c, ok := jis0212[(lead-0xA1)*94+trail-0xA1]; ok {
				want = string(c)
			}
			if got := decode(t, EUCJP, []byte{0x8F, byte(lead), byte(trail)}); got != want && bad < 10 {
				bad++
				t.Errorf("EUC-JP 8F %02X %02X: %q, want %q", lead, trail, got, want)
			}
		}
	}
	bad = 0
	for lead := 0x21; lead <= 0x7E; lead++ {
		for trail := 0x21; trail <= 0x7E; trail++ {
			want := "\uFFFD"
			if c, ok := jis[(lead-0x21)*94+trail-0x21]; ok {
				want = string(c)
			}
			if got := decode(t, ISO2022JP, []byte{0x1B, 0x24, 0x42, byte(lead), byte(trail)}); got != want && bad < 10 {
				bad++
				t.Errorf("ISO-2022-JP ESC $ B %02X %02X: %q, want %q", lead, trail, got, want)
			}
		}
	}
}

// The four-byte sequences of gb18030 at the start of every range of go/charset/whatwg/index-gb18030-ranges.txt, one before the
// next, and the ones the standard handles on their own.
func TestGB18030Ranges(t *testing.T) {
	ranges := readIndex(t, "gb18030-ranges")
	seq := func(p int) []byte {
		return []byte{byte(p/12600 + 0x81), byte(p/1260%10 + 0x30), byte(p/10%126 + 0x81), byte(p%10 + 0x30)}
	}
	for p, c := range ranges {
		want := string(c)
		if p == 7457 {
			want = "\uE7C7"
		}
		if got := decode(t, GB18030, seq(p)); got != want {
			t.Errorf("pointer %d: %q, want %q", p, got, want)
		}
	}
	for p, want := range map[int]string{39419: "\uFFFF", 39420: "\uFFFD", 189000: "\U00010000", 1237575: "\U0010FFFF", 1237576: "\uFFFD"} {
		if got := decode(t, GB18030, seq(p)); got != want {
			t.Errorf("pointer %d: %q, want %q", p, got, want)
		}
	}
}

// Malformed input, from the algorithms of https://encoding.spec.whatwg.org/ in the sections named.
func TestMalformed(t *testing.T) {
	for _, c := range []struct {
		e    Encoding
		in   string
		want string
	}{
		// Section 8.1.1: one U+FFFD per maximal subpart.
		{UTF8, "\xE2\x82A", "\uFFFDA"},
		{UTF8, "\xF0\x80\x80", "\uFFFD\uFFFD\uFFFD"},
		{UTF8, "\xED\xA0\x80", "\uFFFD\uFFFD\uFFFD"},
		{UTF8, "\xF4\x8F\xBF\xBF\xF4\x90", "\U0010FFFF\uFFFD\uFFFD"},
		{UTF8, "a\xF0\x9F\x98", "a\uFFFD"},
		// Section 10.2.1: a non-digit fourth byte restores the second, third and fourth.
		{GB18030, "\x81\x30\x81A", "\uFFFD0\u4E04"},
		{GB18030, "\x81\x30\x81\x20", "\uFFFD0\uFFFD "},
		{GB18030, "\x81\x30", "\uFFFD"},
		{GB18030, "\x81\x7F", "\uFFFD\x7F"},
		{GB18030, "\x80\xFF", "\u20AC\uFFFD"},
		{GB18030, "\xA6\xD9\xA8\xBC\xFE\x59 \x81\x35\xF4\x37", "\uFE10\u1E3F\u9FB4 \uE7C7"},
		{GBK, "\xAA\xA1\xF8\xA1\xA1\x40", "\uE000\uE234\uE4C6"},
		// Section 11.1.1, 14.1.1: an ASCII trail byte is restored.
		{Big5, "\x88\x62\x88\x64", "\u00CA\u0304\u00CA\u030C"},
		{Big5, "\x81A", "\uFFFDA"},
		{Big5, "\x81", "\uFFFD"},
		{EUCKR, "\xC9A", "\uFFFDA"},
		// Section 13.3.1: the user-defined area, half-width katakana, 0x80.
		{ShiftJIS, "\x82\xA0\xF0\x40\xF9\xFC\xB1\x80", "\u3042\uE000\uE757\uFF71\u0080"},
		{ShiftJIS, "\xA0\xFD", "\uFFFD\uFFFD"},
		// Section 13.1.1.
		{EUCJP, "\x8E\xB1\x8F\xA1A", "\uFF71\uFFFDA"},
		{EUCJP, "\x8F", "\uFFFD"},
		// Section 13.2.1: two escapes in a row are an error; an unknown escape is restored; a trail at the end is an error.
		{ISO2022JP, "\x1B(B\x1B(Ja\\~", "\uFFFDa\u00A5\u203E"},
		{ISO2022JP, "\x1B(Xa", "\uFFFD(Xa"},
		{ISO2022JP, "\x1B$B\x30", "\uFFFD"},
		{ISO2022JP, "\x1B(I\x31\x0E", "\uFF71\uFFFD"},
		{ISO2022JP, "\x1B$B\x30\x1B(Ba", "\uFFFDa"},
		// Section 14.2.1: unpaired surrogates and an odd byte.
		{UTF16LE, "\x00\xD8A\x00", "\uFFFDA"},
		{UTF16BE, "\xDC\x00\x00A\x00", "\uFFFDA\uFFFD"},
		{UTF16BE, "\xD8\x3D\xDE\x00", "\U0001F600"},
		{XUserDefined, "a\x80\xFF", "a\uF780\uF7FF"},
		{Replacement, "abc", "\uFFFD"},
		{Replacement, "", ""},
		// RFC 2152.
		{UTF7, "Hi Mom -+Jjo--!", "Hi Mom -\u263A-!"},
		{UTF7, "A+ImIDkQ.", "A\u2262\u0391."},
		{UTF7, "+-1 +2D3eAA-", "+1 \U0001F600"},
		{UTF7, "+AB-x\xC3", "\uFFFDx\uFFFD"},
	} {
		if got := decode(t, c.e, []byte(c.in)); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.e, c.in, got, c.want)
		}
	}
}

// A decoder fed one byte at a time (transform.Reader of golang.org/x/text v0.45.0 over iotest.OneByteReader) gives what it gives for the whole input, for text and for noise.
func TestStreamingMatchesWhole(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for e := Encoding(1); e <= lastEncoding; e++ {
		for range 50 {
			b := make([]byte, rng.IntN(64))
			for i := range b {
				switch rng.IntN(4) {
				case 0:
					b[i] = byte(rng.IntN(0x80))
				case 1:
					b[i] = "\x1B$(BJ@+-"[rng.IntN(8)]
				default:
					b[i] = byte(rng.IntN(256))
				}
			}
			whole := decode(t, e, b)
			got, err := io.ReadAll(transform.NewReader(iotest.OneByteReader(bytes.NewReader(b)), e.NewDecoder()))
			if err != nil || string(got) != whole {
				t.Fatalf("%s % X: one byte at a time %q %v, whole %q", e, b, got, err, whole)
			}
			if !utf8.ValidString(whole) {
				t.Fatalf("%s % X: invalid UTF-8 %q", e, b, whole)
			}
		}
	}
}

// Cutting the bytes of an ASCII-compatible encoding at CharLen's boundaries and decoding each piece on its own gives
// the whole input's text (what a parser of raw bytes relies on, ./README.md section 字符集).
func TestCharLen(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for e := Encoding(1); e <= lastEncoding; e++ {
		if !e.ASCIICompatible() {
			continue
		}
		for range 200 {
			b := make([]byte, rng.IntN(32))
			for i := range b {
				b[i] = byte(rng.IntN(256))
				if rng.IntN(3) == 0 {
					b[i] = "\\|,\"0@~"[rng.IntN(7)]
				}
			}
			var pieces strings.Builder
			for i := 0; i < len(b); {
				n := e.CharLen(b[i:], true)
				if n < 1 || i+n > len(b) || n > 1 && b[i] < 0x80 {
					t.Fatalf("%s % X at %d: CharLen %d", e, b, i, n)
				}
				pieces.WriteString(decode(t, e, b[i:i+n]))
				i += n
			}
			if whole := decode(t, e, b); pieces.String() != whole {
				t.Fatalf("%s % X: pieces %q, whole %q", e, b, pieces.String(), whole)
			}
		}
	}
	if ShiftJIS.CharLen([]byte{0x83}, false) != 0 || ShiftJIS.CharLen([]byte{0x83, 0x5C}, false) != 2 {
		t.Error("Shift_JIS CharLen")
	}
}

// What every encoder writes decodes back to the text (the round trip of golang.org/x/text v0.45.0 encoders through the
// standard's decoders).
func TestEncodersRoundTrip(t *testing.T) {
	texts := map[Encoding]string{
		UTF8: "naïve 日本 😀", GBK: "季度报告", GB18030: "季度报告𠀀", Big5: "季度報告", ShiftJIS: "会議の議事録",
		EUCJP: "会議の議事録", ISO2022JP: "会議の議事録", EUCKR: "분기 보고서", Windows1251: "Отчёт", KOI8R: "Отчёт",
		Windows1252: "Café €", ISO8859_2: "Łódź", UTF16LE: "季度😀", UTF16BE: "季度😀", UTF32LE: "季度😀", IBM850: "Café",
	}
	for e, s := range texts {
		enc := e.NewEncoder()
		if enc == nil {
			t.Fatalf("%s: no encoder", e)
		}
		b, err := enc.Bytes([]byte(s))
		if err != nil {
			t.Fatalf("%s: %v", e, err)
		}
		if got := decode(t, e, b); got != s {
			t.Errorf("%s: %q back as %q", e, s, got)
		}
	}
	if UTF7.NewEncoder() != nil || Replacement.NewEncoder() != nil {
		t.Error("an encoder for UTF-7 or replacement")
	}
}

func TestSniff(t *testing.T) {
	for in, want := range map[string]Encoding{
		"\xEF\xBB\xBFa": UTF8, "\xFE\xFFa": UTF16BE, "\xFF\xFEa\x00": UTF16LE, "\xFF\xFE\x00\x00": UTF32LE,
		"\x00\x00\xFE\xFF": UTF32BE, "\x84\x31\x95\x33": GB18030, "\xEF\xBB": 0, "abc": 0,
	} {
		if got, n := Sniff([]byte(in)); got != want || got != 0 && n != len(got.BOM()) {
			t.Errorf("Sniff(% X) = %v %d, want %v", in, got, n, want)
		}
	}
}

// Decode keeps mail's rules (RFC 2046 section 4.1.2): US-ASCII with 8-bit bytes, unknown labels and UTF-8 under a legacy label.
func TestDecode(t *testing.T) {
	for _, c := range []struct {
		label, in, want string
		problem         Problem
	}{
		{"us-ascii", "plain", "plain", Fine},
		{"us-ascii", "caf\xE9", "café", Invalid},
		{"", "caf\xC3\xA9", "café", Invalid},
		{"x-unknown", "caf\xE9", "café", Unknown},
		{"iso-2022-kr", "abc", "abc", Unknown},
		{"iso-8859-1", "caf\xE9", "café", Fine},
		{"gbk", "季度", "季度", Invalid},
		{"gbk", "\xBC\xBE\xB6\xC8", "季度", Fine},
		{"utf-8", "caf\xE9", "caf\uFFFD", Invalid},
		{"shift_jis", "\x82", "\uFFFD", Invalid},
	} {
		got, p := Decode(c.label, []byte(c.in))
		if got != c.want || p != c.problem {
			t.Errorf("Decode(%q, %q) = %q %d, want %q %d", c.label, c.in, got, p, c.want, c.problem)
		}
	}
	if !Mislabeled(Windows1252, []byte("季度\xE6"), false) || Mislabeled(Windows1252, []byte("季度\xE6"), true) {
		t.Error("Mislabeled on a prefix")
	}
	if CodePage(936) != "gbk" || CodePage(28605) != "iso-8859-15" || CodePage(1) != "" {
		t.Error("CodePage")
	}
}
