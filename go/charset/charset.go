// Package charset decodes text in the encodings of the WHATWG Encoding Standard (https://encoding.spec.whatwg.org/,
// the files in whatwg/), by its labels and its decoders, as streams, plus UTF-7, UTF-32 and the DOS code pages.
// Every Gear that reads declared or detected charsets decodes through it, so that one input reads the same in every
// Gear. Encoding goes through golang.org/x/text v0.45.0.
package charset

//go:generate go run ./internal/gen whatwg tables.go

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/encoding/unicode/utf32"
	"golang.org/x/text/transform"
)

type Encoding uint8

// Name is the encoding's name as whatwg/encodings.json spells it ("UTF-8", "Shift_JIS", "gb18030"), or the IANA
// registry's for the extra ones (https://www.iana.org/assignments/character-sets/).
func (e Encoding) Name() string {
	if e == 0 || e > lastEncoding {
		return ""
	}
	return names[e]
}

func (e Encoding) String() string { return e.Name() }

// Normalize trims a label as written in a file or a message: quotes and spaces dropped, lower case, and the
// RFC 2231 section 5 language suffix ("utf-8*en") cut.
func Normalize(label string) string {
	s := strings.Trim(strings.TrimSpace(label), "\"' ")
	if i := strings.IndexByte(s, '*'); i >= 0 {
		s = s[:i]
	}
	return strings.ToLower(s)
}

// Lookup gives the encoding of a label (Encoding Standard section 4.2, get an encoding), 0 when no encoding has it.
// "us-ascii" and its aliases are windows-1252 there, as the standard says.
func Lookup(label string) Encoding {
	return lookup(Normalize(label))
}

// ASCII says the label names US-ASCII (RFC 2046 section 4.1.2: the default charset of a MIME text part); Lookup
// gives windows-1252 for it, the Encoding Standard's reading.
func ASCII(label string) bool {
	switch Normalize(label) {
	case "", "us-ascii", "ascii", "ansi_x3.4-1968", "iso646-us", "us", "csascii", "iso-ir-6", "cp367", "ibm367":
		return true
	}
	return false
}

// Sniff reads a byte order mark at the start of b (Encoding Standard section 6, BOM sniff, plus the UTF-32 marks,
// checked first since FF FE 00 00 starts with the UTF-16LE mark): the encoding it names and its length; 0, 0 without
// one. A prefix too short to tell is no mark.
func Sniff(b []byte) (Encoding, int) {
	switch {
	case len(b) >= 4 && b[0] == 0xFF && b[1] == 0xFE && b[2] == 0 && b[3] == 0:
		return UTF32LE, 4
	case len(b) >= 4 && b[0] == 0 && b[1] == 0 && b[2] == 0xFE && b[3] == 0xFF:
		return UTF32BE, 4
	case len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF:
		return UTF8, 3
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		return UTF16BE, 2
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		return UTF16LE, 2
	case len(b) >= 4 && b[0] == 0x84 && b[1] == 0x31 && b[2] == 0x95 && b[3] == 0x33:
		// U+FEFF in gb18030 (GB 18030-2022), which the Encoding Standard does not sniff but writers put first.
		return GB18030, 4
	}
	return 0, 0
}

// NewDecoder gives a transformer from e to UTF-8 that turns every malformed sequence into U+FFFD as the decoder for e
// of https://encoding.spec.whatwg.org/ does, whatever the chunks it is fed. It does not strip a byte order mark: Sniff finds one. For the
// replacement encoding it gives one U+FFFD for any input, nothing for none.
func (e Encoding) NewDecoder() transform.Transformer {
	switch {
	case e == UTF8:
		return &utf8Decoder{}
	case e >= firstSingleByte && e <= lastSingleByte:
		return &singleByteDecoder{table: singleByte[int(e-firstSingleByte)*256:][:256]}
	case e.step() != nil:
		return steps{step: e.step()}
	case e == ISO2022JP:
		return &iso2022JPDecoder{}
	case e == Replacement:
		return &replacementDecoder{}
	case e == UTF16BE || e == UTF16LE:
		return &utf16Decoder{be: e == UTF16BE}
	case e == XUserDefined:
		return &xUserDefinedDecoder{}
	case e == UTF7:
		return &utf7Decoder{}
	case e == UTF32LE:
		return utf32.UTF32(utf32.LittleEndian, utf32.IgnoreBOM).NewDecoder()
	case e == UTF32BE:
		return utf32.UTF32(utf32.BigEndian, utf32.IgnoreBOM).NewDecoder()
	}
	if x := e.xtext(); x != nil {
		return x.NewDecoder()
	}
	return nil
}

func (e Encoding) step() step {
	switch e { //nolint:exhaustive // the multi-byte encodings that keep no state between characters
	case GBK, GB18030:
		return gb18030Step
	case Big5:
		return big5Step
	case EUCJP:
		return eucJPStep
	case ShiftJIS:
		return shiftJISStep
	case EUCKR:
		return eucKRStep
	}
	return nil
}

// CharLen gives the bytes the decoder for the ASCII-compatible encoding e reads as the character at the start of b
// (see ASCIICompatible), 0 when b ends inside it and atEOF is false; 1 for a byte below 0x80, which stands for itself,
// and for every byte of the single-byte encodings. A parser
// that looks for ASCII delimiters in raw bytes steps over the multi-byte encodings' characters with it, since their
// trail bytes may be ASCII values (0x5C, 0x7C in Shift_JIS, Big5 and GBK: index-jis0208.txt, index-big5.txt and
// index-gb18030.txt at https://encoding.spec.whatwg.org/). 1 for the other encodings.
func (e Encoding) CharLen(b []byte, atEOF bool) int {
	if len(b) == 0 {
		return 0
	}
	if b[0] < 0x80 {
		return 1
	}
	s := e.step()
	if e == UTF8 {
		s = utf8Step
	}
	if s == nil {
		return 1
	}
	_, _, n := s(b, atEOF)
	return n
}

// NewEncoder gives an encoder from UTF-8 to e (golang.org/x/text v0.45.0), nil for the encodings no one writes:
// replacement and UTF-7. A rune e cannot hold is an error (encoding.ErrInvalidUTF8 aside, x/text reports
// encoding.RepertoireError).
func (e Encoding) NewEncoder() *encoding.Encoder {
	switch e { //nolint:exhaustive // the rest are in xtext
	case UTF8:
		return encoding.Nop.NewEncoder()
	case UTF16BE:
		return unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewEncoder()
	case UTF16LE:
		return unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder()
	case UTF32LE:
		return utf32.UTF32(utf32.LittleEndian, utf32.IgnoreBOM).NewEncoder()
	case UTF32BE:
		return utf32.UTF32(utf32.BigEndian, utf32.IgnoreBOM).NewEncoder()
	}
	if x := e.xtext(); x != nil {
		return x.NewEncoder()
	}
	return nil
}

// BOM gives the byte order mark a writer puts first in e (U+FEFF encoded, Unicode 16.0 section 23.8), nil when e has
// none.
func (e Encoding) BOM() []byte {
	switch e { //nolint:exhaustive // only Unicode encodings and gb18030 encode U+FEFF as a mark
	case UTF8:
		return []byte{0xEF, 0xBB, 0xBF}
	case UTF16BE:
		return []byte{0xFE, 0xFF}
	case UTF16LE:
		return []byte{0xFF, 0xFE}
	case UTF32LE:
		return []byte{0xFF, 0xFE, 0, 0}
	case UTF32BE:
		return []byte{0, 0, 0xFE, 0xFF}
	case GB18030:
		return []byte{0x84, 0x31, 0x95, 0x33}
	}
	return nil
}

// ASCIICompatible says bytes 0x00 to 0x7F stand for ASCII on their own in e, so that a parser may look for ASCII
// delimiters in the raw bytes: false for UTF-16, UTF-32, UTF-7, ISO-2022-JP and replacement.
func (e Encoding) ASCIICompatible() bool {
	switch e { //nolint:exhaustive // the others are the ASCII-compatible ones
	case 0, UTF16BE, UTF16LE, UTF32LE, UTF32BE, UTF7, ISO2022JP, Replacement:
		return false
	}
	return true
}

func (e Encoding) xtext() encoding.Encoding {
	switch e { //nolint:exhaustive // x/text v0.45.0 has no replacement or UTF-7 encoder; UTF-8, UTF-16 and UTF-32 are set apart
	case IBM866:
		return charmap.CodePage866
	case ISO8859_2:
		return charmap.ISO8859_2
	case ISO8859_3:
		return charmap.ISO8859_3
	case ISO8859_4:
		return charmap.ISO8859_4
	case ISO8859_5:
		return charmap.ISO8859_5
	case ISO8859_6:
		return charmap.ISO8859_6
	case ISO8859_7:
		return charmap.ISO8859_7
	case ISO8859_8:
		return charmap.ISO8859_8
	case ISO8859_8I:
		return charmap.ISO8859_8I
	case ISO8859_10:
		return charmap.ISO8859_10
	case ISO8859_13:
		return charmap.ISO8859_13
	case ISO8859_14:
		return charmap.ISO8859_14
	case ISO8859_15:
		return charmap.ISO8859_15
	case ISO8859_16:
		return charmap.ISO8859_16
	case KOI8R:
		return charmap.KOI8R
	case KOI8U:
		return charmap.KOI8U
	case Macintosh:
		return charmap.Macintosh
	case Windows874:
		return charmap.Windows874
	case Windows1250:
		return charmap.Windows1250
	case Windows1251:
		return charmap.Windows1251
	case Windows1252:
		return charmap.Windows1252
	case Windows1253:
		return charmap.Windows1253
	case Windows1254:
		return charmap.Windows1254
	case Windows1255:
		return charmap.Windows1255
	case Windows1256:
		return charmap.Windows1256
	case Windows1257:
		return charmap.Windows1257
	case Windows1258:
		return charmap.Windows1258
	case XMacCyrillic:
		return charmap.MacintoshCyrillic
	case GBK:
		return simplifiedchinese.GBK
	case GB18030:
		return simplifiedchinese.GB18030
	case Big5:
		return traditionalchinese.Big5
	case EUCJP:
		return japanese.EUCJP
	case ISO2022JP:
		return japanese.ISO2022JP
	case ShiftJIS:
		return japanese.ShiftJIS
	case EUCKR:
		return korean.EUCKR
	case XUserDefined:
		return charmap.XUserDefined
	case IBM437:
		return charmap.CodePage437
	case IBM850:
		return charmap.CodePage850
	case IBM852:
		return charmap.CodePage852
	case IBM855:
		return charmap.CodePage855
	case IBM00858:
		return charmap.CodePage858
	case IBM860:
		return charmap.CodePage860
	case IBM862:
		return charmap.CodePage862
	case IBM863:
		return charmap.CodePage863
	case IBM865:
		return charmap.CodePage865
	}
	return nil
}

type Problem uint8

const (
	Fine Problem = iota
	// Unknown: no encoding has the label, or it is the replacement encoding of https://encoding.spec.whatwg.org/#replacement; the bytes were
	// read as Fallback reads them.
	Unknown
	// Invalid: the bytes are not valid in the declared encoding; malformed sequences became U+FFFD (the error mode
	// replacement of https://encoding.spec.whatwg.org/#decode), or the bytes were valid UTF-8 under a legacy label and were read as UTF-8.
	Invalid
)

// Decode gives a complete text b declared in the charset label as UTF-8, with the rules mail software needs (RFC 2046
// section 4.1.2 for US-ASCII):
// US-ASCII text with 8-bit bytes and text of an unknown label are read as Fallback reads them; UTF-8 under a legacy
// label (Mislabeled) is read as UTF-8; a leading byte order mark is kept as U+FEFF (a message declares its charset).
func Decode(label string, b []byte) (string, Problem) {
	if ASCII(label) {
		if asciiOnly(b) {
			return string(b), Fine
		}
		s, _ := Fallback(b)
		return s, Invalid
	}
	e := Lookup(label)
	if e == 0 || e == Replacement {
		s, _ := Fallback(b)
		return s, Unknown
	}
	if e != UTF8 && Mislabeled(e, b, true) {
		return string(b), Invalid
	}
	out, _, err := transform.Bytes(e.NewDecoder(), b)
	if err != nil {
		s, _ := Fallback(b)
		return s, Invalid
	}
	if strings.Count(string(out), "\uFFFD") > strings.Count(string(b), "\uFFFD") {
		return string(out), Invalid
	}
	return string(out), Fine
}

// Fallback reads bytes of no known charset: UTF-8 when valid, else windows-1252 (the default for legacy content of
// https://html.spec.whatwg.org/multipage/parsing.html#determining-the-character-encoding); the bool says UTF-8 was taken.
func Fallback(b []byte) (string, bool) {
	if utf8.Valid(b) {
		return string(b), true
	}
	out, _, _ := transform.Bytes(Windows1252.NewDecoder(), b)
	return string(out), false
}

// Mislabeled says bytes declared in the legacy encoding e are UTF-8 (RFC 3629): valid UTF-8 (when complete is false, b may end
// inside a sequence: it is a prefix of the text) with at least two lead bytes of multi-byte sequences. Writers often
// send UTF-8 under their default legacy label, while legacy text that happens to be valid UTF-8 with two such
// sequences is rare (none of mail's 22 legacy-charset test texts, tests/cases/read-messages.json of the mail Gear).
// False for the encodings that are not ASCII-compatible and for UTF-8 itself.
func Mislabeled(e Encoding, b []byte, complete bool) bool {
	if e == UTF8 || !e.ASCIICompatible() {
		return false
	}
	if !complete {
		b = trimPartialRune(b)
	}
	if !utf8.Valid(b) {
		return false
	}
	multi := 0
	for _, c := range b {
		if c >= 0xC0 {
			multi++
		}
	}
	return multi >= 2
}

func trimPartialRune(b []byte) []byte {
	for i := 1; i <= 3 && i <= len(b); i++ {
		c := b[len(b)-i]
		if c < 0x80 {
			return b
		}
		if c >= 0xC0 {
			if !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i]
			}
			return b
		}
	}
	return b
}

func asciiOnly(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

// CodePage maps a Windows code page number (the identifiers of
// https://learn.microsoft.com/en-us/windows/win32/intl/code-page-identifiers, as MAPI's PidTagInternetCodepage
// carries them, [MS-OXPROPS]) to a label Lookup reads, "" when it has none.
func CodePage(cp int) string {
	switch cp {
	case 65001:
		return "utf-8"
	case 65000:
		return "utf-7"
	case 1200:
		return "utf-16le"
	case 1201:
		return "utf-16be"
	case 12000:
		return "utf-32le"
	case 12001:
		return "utf-32be"
	case 20127:
		return "us-ascii"
	case 932:
		return "shift_jis"
	case 936:
		return "gbk"
	case 949:
		return "euc-kr"
	case 950:
		return "big5"
	case 874:
		return "windows-874"
	case 437:
		return "ibm437"
	case 850:
		return "ibm850"
	case 852:
		return "ibm852"
	case 855:
		return "ibm855"
	case 858:
		return "ibm00858"
	case 860:
		return "ibm860"
	case 862:
		return "ibm862"
	case 863:
		return "ibm863"
	case 865:
		return "ibm865"
	case 866:
		return "ibm866"
	case 10000:
		return "macintosh"
	case 10007:
		return "x-mac-cyrillic"
	case 20866:
		return "koi8-r"
	case 21866:
		return "koi8-u"
	case 50220, 50221, 50222:
		return "iso-2022-jp"
	case 51932, 20932:
		return "euc-jp"
	case 51949:
		return "euc-kr"
	case 54936:
		return "gb18030"
	case 38598:
		return "iso-8859-8-i"
	}
	switch {
	case cp >= 1250 && cp <= 1258:
		return "windows-" + strconv.Itoa(cp)
	case cp >= 28591 && cp <= 28606:
		return "iso-8859-" + strconv.Itoa(cp-28590)
	}
	return ""
}
