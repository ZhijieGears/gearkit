package charset

import (
	"unicode/utf8"

	"golang.org/x/text/transform"
)

// The decoders follow the Encoding Standard's algorithms (https://encoding.spec.whatwg.org/, the sections named on
// each). Where the standard restores bytes to the stream, a decoder looks ahead instead and consumes only the bytes the
// standard does not restore, so that most decoders keep no state between calls; at the end of a chunk that may hold
// an unfinished sequence they ask for more (transform.ErrShortSrc). Each step writes at most room bytes, checked
// before it changes any state.
const room = 8

const replacementChar = utf8.RuneError

func put(dst []byte, n int, r rune) int {
	if r < utf8.RuneSelf {
		dst[n] = byte(r) //nolint:gosec // r < utf8.RuneSelf (0x80)
		return n + 1
	}
	return n + utf8.EncodeRune(dst[n:], r)
}

// indexAt reads pointer p of an index table (tables.go), 0 when the index has no code point there.
func indexAt(table string, first, width, p int) rune {
	i := (p - first) * width
	if p < first || i+width > len(table) {
		return 0
	}
	if width == 3 {
		return rune(table[i])<<16 | rune(table[i+1])<<8 | rune(table[i+2])
	}
	return rune(table[i])<<8 | rune(table[i+1])
}

// utf8Decoder is section 8.1.1, UTF-8 decoder: one U+FFFD for each maximal subpart of a malformed sequence.
type utf8Decoder struct{ transform.NopResetter }

func (utf8Decoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if c < 0x80 {
			dst[nDst] = c
			nDst++
			nSrc++
			continue
		}
		need, lo, hi := 0, byte(0x80), byte(0xBF)
		switch {
		case c >= 0xC2 && c <= 0xDF:
			need = 1
		case c == 0xE0:
			need, lo = 2, 0xA0
		case c == 0xED:
			need, hi = 2, 0x9F
		case c >= 0xE1 && c <= 0xEF:
			need = 2
		case c == 0xF0:
			need, lo = 3, 0x90
		case c == 0xF4:
			need, hi = 3, 0x8F
		case c >= 0xF1 && c <= 0xF3:
			need = 3
		default:
			nDst = put(dst, nDst, replacementChar)
			nSrc++
			continue
		}
		i, ok := 1, true
		for ; i <= need; i++ {
			if nSrc+i >= len(src) {
				if !atEOF {
					return nDst, nSrc, transform.ErrShortSrc
				}
				ok = false
				break
			}
			b := src[nSrc+i]
			if i == 1 && (b < lo || b > hi) || i > 1 && (b < 0x80 || b > 0xBF) {
				ok = false
				break
			}
		}
		if !ok {
			nDst = put(dst, nDst, replacementChar)
			nSrc += i
			continue
		}
		nDst += copy(dst[nDst:], src[nSrc:nSrc+need+1])
		nSrc += need + 1
	}
	return nDst, nSrc, nil
}

// singleByteDecoder is section 9.1, single-byte decoder.
type singleByteDecoder struct {
	transform.NopResetter
	table string
}

func (d *singleByteDecoder) Transform(dst, src []byte, _ bool) (nDst, nSrc int, err error) {
	for ; nSrc < len(src); nSrc++ {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if c < 0x80 {
			dst[nDst] = c
			nDst++
			continue
		}
		i := int(c-0x80) * 2
		r := rune(d.table[i])<<8 | rune(d.table[i+1])
		if r == 0 {
			r = replacementChar
		}
		nDst = put(dst, nDst, r)
	}
	return nDst, nSrc, nil
}

// shortOrEnd handles a sequence cut by the end of src: more is asked for, or at the end of the input it is one
// error (end-of-queue with a pending lead in the decoders of https://encoding.spec.whatwg.org/).
func shortOrEnd(dst []byte, nDst, nSrc, rest int, atEOF bool) (int, int, error) {
	if !atEOF {
		return nDst, nSrc, transform.ErrShortSrc
	}
	return put(dst, nDst, replacementChar), nSrc + rest, nil
}

// errorRestoringASCII is the error after a lead byte in the decoders of https://encoding.spec.whatwg.org/: the trail byte is restored when it
// is ASCII and consumed otherwise.
func errorRestoringASCII(dst []byte, nDst, nSrc int, trail byte) (int, int) {
	if trail < 0x80 {
		return put(dst, nDst, replacementChar), nSrc + 1
	}
	return put(dst, nDst, replacementChar), nSrc + 2
}

// gb18030Decoder is section 10.2.1, gb18030 decoder, which is also GBK's.
type gb18030Decoder struct{ transform.NopResetter }

func (gb18030Decoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		switch {
		case c < 0x80:
			dst[nDst] = c
			nDst++
			nSrc++
			continue
		case c == 0x80:
			nDst = put(dst, nDst, 0x20AC)
			nSrc++
			continue
		case c == 0xFF:
			nDst = put(dst, nDst, replacementChar)
			nSrc++
			continue
		}
		if nSrc+1 >= len(src) {
			if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, len(src)-nSrc, atEOF); err != nil {
				return nDst, nSrc, err
			}
			continue
		}
		b := src[nSrc+1]
		if b >= 0x30 && b <= 0x39 {
			if nSrc+2 >= len(src) {
				if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, len(src)-nSrc, atEOF); err != nil {
					return nDst, nSrc, err
				}
				continue
			}
			t := src[nSrc+2]
			if t < 0x81 || t > 0xFE {
				nDst = put(dst, nDst, replacementChar)
				nSrc++
				continue
			}
			if nSrc+3 >= len(src) {
				if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, len(src)-nSrc, atEOF); err != nil {
					return nDst, nSrc, err
				}
				continue
			}
			f := src[nSrc+3]
			if f < 0x30 || f > 0x39 {
				nDst = put(dst, nDst, replacementChar)
				nSrc++
				continue
			}
			p := (int(c)-0x81)*12600 + (int(b)-0x30)*1260 + (int(t)-0x81)*10 + int(f) - 0x30
			r := gb18030RangesCodePoint(p)
			if r < 0 {
				r = replacementChar
			}
			nDst = put(dst, nDst, r)
			nSrc += 4
			continue
		}
		var r rune
		if b >= 0x40 && b <= 0x7E || b >= 0x80 && b <= 0xFE {
			off := 0x40
			if b >= 0x7F {
				off = 0x41
			}
			r = indexAt(gb18030Index, gb18030IndexFirst, gb18030IndexWidth, (int(c)-0x81)*190+int(b)-off)
		}
		if r == 0 {
			nDst, nSrc = errorRestoringASCII(dst, nDst, nSrc, b)
			continue
		}
		nDst = put(dst, nDst, r)
		nSrc += 2
	}
	return nDst, nSrc, nil
}

// gb18030RangesCodePoint is section 5.1, index gb18030 ranges code point; -1 for null.
func gb18030RangesCodePoint(p int) rune {
	if p > 39419 && p < 189000 || p > 1237575 {
		return -1
	}
	if p == 7457 {
		return 0xE7C7
	}
	if p >= 189000 {
		return rune(0x10000 + p - 189000)
	}
	n := len(gb18030Ranges) / 8
	lo, hi := 0, n-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if rangePointer(mid) <= p {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	i := lo * 8
	cp := rune(gb18030Ranges[i+4])<<24 | rune(gb18030Ranges[i+5])<<16 | rune(gb18030Ranges[i+6])<<8 | rune(gb18030Ranges[i+7])
	return cp + rune(p-rangePointer(lo)) //nolint:gosec // p <= 1237575 here (index gb18030 ranges code point)
}

func rangePointer(k int) int {
	i := k * 8
	return int(gb18030Ranges[i])<<24 | int(gb18030Ranges[i+1])<<16 | int(gb18030Ranges[i+2])<<8 | int(gb18030Ranges[i+3])
}

// big5Decoder is section 11.1.1, Big5 decoder.
type big5Decoder struct{ transform.NopResetter }

func (big5Decoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if c < 0x80 {
			dst[nDst] = c
			nDst++
			nSrc++
			continue
		}
		if c == 0x80 || c == 0xFF {
			nDst = put(dst, nDst, replacementChar)
			nSrc++
			continue
		}
		if nSrc+1 >= len(src) {
			if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, 1, atEOF); err != nil {
				return nDst, nSrc, err
			}
			continue
		}
		b := src[nSrc+1]
		p := -1
		if b >= 0x40 && b <= 0x7E || b >= 0xA1 && b <= 0xFE {
			off := 0x40
			if b >= 0x7F {
				off = 0x62
			}
			p = (int(c)-0x81)*157 + int(b) - off
		}
		var r, r2 rune
		switch p {
		case 1133:
			r, r2 = 0x00CA, 0x0304
		case 1135:
			r, r2 = 0x00CA, 0x030C
		case 1164:
			r, r2 = 0x00EA, 0x0304
		case 1166:
			r, r2 = 0x00EA, 0x030C
		case -1:
		default:
			r = indexAt(big5Index, big5IndexFirst, big5IndexWidth, p)
		}
		if r == 0 {
			nDst, nSrc = errorRestoringASCII(dst, nDst, nSrc, b)
			continue
		}
		nDst = put(dst, nDst, r)
		if r2 != 0 {
			nDst = put(dst, nDst, r2)
		}
		nSrc += 2
	}
	return nDst, nSrc, nil
}

// eucKRDecoder is section 14.1.1, EUC-KR decoder.
type eucKRDecoder struct{ transform.NopResetter }

func (eucKRDecoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if c < 0x80 {
			dst[nDst] = c
			nDst++
			nSrc++
			continue
		}
		if c == 0x80 || c == 0xFF {
			nDst = put(dst, nDst, replacementChar)
			nSrc++
			continue
		}
		if nSrc+1 >= len(src) {
			if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, 1, atEOF); err != nil {
				return nDst, nSrc, err
			}
			continue
		}
		b := src[nSrc+1]
		var r rune
		if b >= 0x41 && b <= 0xFE {
			r = indexAt(eucKRIndex, eucKRIndexFirst, eucKRIndexWidth, (int(c)-0x81)*190+int(b)-0x41)
		}
		if r == 0 {
			nDst, nSrc = errorRestoringASCII(dst, nDst, nSrc, b)
			continue
		}
		nDst = put(dst, nDst, r)
		nSrc += 2
	}
	return nDst, nSrc, nil
}

// shiftJISDecoder is section 13.3.1, Shift_JIS decoder.
type shiftJISDecoder struct{ transform.NopResetter }

func (shiftJISDecoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		switch {
		case c <= 0x80:
			nDst = put(dst, nDst, rune(c))
			nSrc++
			continue
		case c >= 0xA1 && c <= 0xDF:
			nDst = put(dst, nDst, 0xFF61-0xA1+rune(c))
			nSrc++
			continue
		case c == 0xA0 || c >= 0xFD:
			nDst = put(dst, nDst, replacementChar)
			nSrc++
			continue
		}
		if nSrc+1 >= len(src) {
			if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, 1, atEOF); err != nil {
				return nDst, nSrc, err
			}
			continue
		}
		b := src[nSrc+1]
		var r rune
		if b >= 0x40 && b <= 0x7E || b >= 0x80 && b <= 0xFC {
			off, leadOff := 0x40, 0x81
			if b >= 0x7F {
				off = 0x41
			}
			if c >= 0xA0 {
				leadOff = 0xC1
			}
			p := (int(c)-leadOff)*188 + int(b) - off
			if p >= 8836 && p <= 10715 {
				r = rune(0xE000 - 8836 + p)
			} else {
				r = indexAt(jis0208Index, jis0208IndexFirst, jis0208IndexWidth, p)
			}
		}
		if r == 0 {
			nDst, nSrc = errorRestoringASCII(dst, nDst, nSrc, b)
			continue
		}
		nDst = put(dst, nDst, r)
		nSrc += 2
	}
	return nDst, nSrc, nil
}

// eucJPDecoder is section 13.1.1, EUC-JP decoder.
type eucJPDecoder struct{ transform.NopResetter }

func inA1FE(b byte) bool { return b >= 0xA1 && b <= 0xFE }

func (eucJPDecoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if c < 0x80 {
			dst[nDst] = c
			nDst++
			nSrc++
			continue
		}
		if c != 0x8E && c != 0x8F && !inA1FE(c) {
			nDst = put(dst, nDst, replacementChar)
			nSrc++
			continue
		}
		if nSrc+1 >= len(src) {
			if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, 1, atEOF); err != nil {
				return nDst, nSrc, err
			}
			continue
		}
		b := src[nSrc+1]
		switch {
		case c == 0x8E && b >= 0xA1 && b <= 0xDF:
			nDst = put(dst, nDst, 0xFF61-0xA1+rune(b))
			nSrc += 2
			continue
		case c == 0x8F && inA1FE(b):
			if nSrc+2 >= len(src) {
				if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, 2, atEOF); err != nil {
					return nDst, nSrc, err
				}
				continue
			}
			t := src[nSrc+2]
			var r rune
			if inA1FE(t) {
				r = indexAt(jis0212Index, jis0212IndexFirst, jis0212IndexWidth, (int(b)-0xA1)*94+int(t)-0xA1)
			}
			switch {
			case r != 0:
				nDst = put(dst, nDst, r)
				nSrc += 3
			case t < 0x80:
				nDst = put(dst, nDst, replacementChar)
				nSrc += 2
			default:
				nDst = put(dst, nDst, replacementChar)
				nSrc += 3
			}
			continue
		}
		var r rune
		if inA1FE(c) && inA1FE(b) {
			r = indexAt(jis0208Index, jis0208IndexFirst, jis0208IndexWidth, (int(c)-0xA1)*94+int(b)-0xA1)
		}
		if r == 0 {
			nDst, nSrc = errorRestoringASCII(dst, nDst, nSrc, b)
			continue
		}
		nDst = put(dst, nDst, r)
		nSrc += 2
	}
	return nDst, nSrc, nil
}

// iso2022JPDecoder is section 13.2.1, ISO-2022-JP decoder.
type iso2022JPDecoder struct {
	state, out jpState
	output     bool
	lead       byte
}

type jpState uint8

const (
	jpASCII jpState = iota
	jpRoman
	jpKatakana
	jpLead
	jpTrail
)

func (d *iso2022JPDecoder) Reset() { *d = iso2022JPDecoder{} }

func (d *iso2022JPDecoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if c == 0x1B {
			if d.state == jpTrail {
				// Trail byte state, 0x1B: escape start, error.
				d.state = jpLead
				nDst = put(dst, nDst, replacementChar)
				continue
			}
			if nSrc+2 >= len(src) && !atEOF {
				return nDst, nSrc, transform.ErrShortSrc
			}
			next := jpState(255)
			if nSrc+2 < len(src) {
				x, y := src[nSrc+1], src[nSrc+2]
				switch {
				case x == 0x28 && y == 0x42:
					next = jpASCII
				case x == 0x28 && y == 0x4A:
					next = jpRoman
				case x == 0x28 && y == 0x49:
					next = jpKatakana
				case x == 0x24 && (y == 0x40 || y == 0x42):
					next = jpLead
				}
			}
			if next == 255 {
				d.output = false
				d.state = d.out
				nDst = put(dst, nDst, replacementChar)
				nSrc++
				continue
			}
			d.state, d.out = next, next
			if d.output {
				nDst = put(dst, nDst, replacementChar)
			}
			d.output = true
			nSrc += 3
			continue
		}
		r := rune(-1)
		switch d.state {
		case jpASCII:
			if c <= 0x7F && c != 0x0E && c != 0x0F {
				r = rune(c)
			}
		case jpRoman:
			switch {
			case c == 0x5C:
				r = 0xA5
			case c == 0x7E:
				r = 0x203E
			case c <= 0x7F && c != 0x0E && c != 0x0F:
				r = rune(c)
			}
		case jpKatakana:
			if c >= 0x21 && c <= 0x5F {
				r = 0xFF61 - 0x21 + rune(c)
			}
		case jpLead:
			if c >= 0x21 && c <= 0x7E {
				d.output = false
				d.lead = c
				d.state = jpTrail
				nSrc++
				continue
			}
		case jpTrail:
			d.state = jpLead
			if c >= 0x21 && c <= 0x7E {
				if cp := indexAt(jis0208Index, jis0208IndexFirst, jis0208IndexWidth, (int(d.lead)-0x21)*94+int(c)-0x21); cp != 0 {
					r = cp
				}
			}
		}
		d.output = false
		if r < 0 {
			r = replacementChar
		}
		nDst = put(dst, nDst, r)
		nSrc++
	}
	if atEOF && d.state == jpTrail {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		d.state = jpLead
		nDst = put(dst, nDst, replacementChar)
	}
	return nDst, nSrc, nil
}

// utf16Decoder is section 14.2.1, shared UTF-16 decoder.
type utf16Decoder struct {
	transform.NopResetter
	be bool
}

func (d *utf16Decoder) unit(b []byte) rune {
	if d.be {
		return rune(b[0])<<8 | rune(b[1])
	}
	return rune(b[1])<<8 | rune(b[0])
}

func (d *utf16Decoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		if nSrc+1 >= len(src) {
			if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, 1, atEOF); err != nil {
				return nDst, nSrc, err
			}
			continue
		}
		u := d.unit(src[nSrc:])
		switch {
		case u >= 0xD800 && u <= 0xDBFF:
			if nSrc+3 >= len(src) {
				if nDst, nSrc, err = shortOrEnd(dst, nDst, nSrc, len(src)-nSrc, atEOF); err != nil {
					return nDst, nSrc, err
				}
				continue
			}
			v := d.unit(src[nSrc+2:])
			if v >= 0xDC00 && v <= 0xDFFF {
				nDst = put(dst, nDst, 0x10000+(u-0xD800)<<10+(v-0xDC00))
				nSrc += 4
				continue
			}
			nDst = put(dst, nDst, replacementChar)
			nSrc += 2
		case u >= 0xDC00 && u <= 0xDFFF:
			nDst = put(dst, nDst, replacementChar)
			nSrc += 2
		default:
			nDst = put(dst, nDst, u)
			nSrc += 2
		}
	}
	return nDst, nSrc, nil
}

// xUserDefinedDecoder is section 15.3.1, x-user-defined decoder.
type xUserDefinedDecoder struct{ transform.NopResetter }

func (xUserDefinedDecoder) Transform(dst, src []byte, _ bool) (nDst, nSrc int, err error) {
	for ; nSrc < len(src); nSrc++ {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if c < 0x80 {
			dst[nDst] = c
			nDst++
			continue
		}
		nDst = put(dst, nDst, 0xF780+rune(c)-0x80)
	}
	return nDst, nSrc, nil
}

// replacementDecoder is section 14.1.1, replacement decoder: one error for a non-empty input.
type replacementDecoder struct{ done bool }

func (d *replacementDecoder) Reset() { d.done = false }

func (d *replacementDecoder) Transform(dst, src []byte, _ bool) (nDst, nSrc int, err error) {
	if len(src) == 0 || d.done {
		return 0, len(src), nil
	}
	if len(dst) < room {
		return 0, 0, transform.ErrShortDst
	}
	d.done = true
	return put(dst, 0, replacementChar), len(src), nil
}

// utf7Decoder reads UTF-7 (RFC 2152): "+" starts modified base64 of UTF-16, ended by any character outside base64
// ("-" is absorbed); "+-" is "+". Bytes above 0x7F, unpaired surrogates and non-zero bits left at the end of a
// base64 run are malformed and give U+FFFD.
type utf7Decoder struct {
	b64        bool
	bits       uint32
	nbits      uint32
	highSurrog rune
}

func (d *utf7Decoder) Reset() { *d = utf7Decoder{} }

func base64Value(c byte) (uint32, bool) {
	switch {
	case c >= 'A' && c <= 'Z':
		return uint32(c - 'A'), true
	case c >= 'a' && c <= 'z':
		return uint32(c-'a') + 26, true
	case c >= '0' && c <= '9':
		return uint32(c-'0') + 52, true
	case c == '+':
		return 62, true
	case c == '/':
		return 63, true
	}
	return 0, false
}

// endRun closes a base64 run: leftover bits or a pending high surrogate are malformed (RFC 2152).
func (d *utf7Decoder) endRun(dst []byte, n int) int {
	if d.bits != 0 || d.highSurrog != 0 {
		n = put(dst, n, replacementChar)
	}
	d.b64, d.bits, d.nbits, d.highSurrog = false, 0, 0, 0
	return n
}

func (d *utf7Decoder) unit(dst []byte, n int, u rune) int {
	if d.highSurrog != 0 {
		hi := d.highSurrog
		d.highSurrog = 0
		if u >= 0xDC00 && u <= 0xDFFF {
			return put(dst, n, 0x10000+(hi-0xD800)<<10+(u-0xDC00))
		}
		n = put(dst, n, replacementChar)
	}
	switch {
	case u >= 0xD800 && u <= 0xDBFF:
		d.highSurrog = u
		return n
	case u >= 0xDC00 && u <= 0xDFFF:
		return put(dst, n, replacementChar)
	}
	return put(dst, n, u)
}

func (d *utf7Decoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		c := src[nSrc]
		if d.b64 {
			if v, ok := base64Value(c); ok {
				d.bits = d.bits<<6 | v
				d.nbits += 6
				if d.nbits >= 16 {
					d.nbits -= 16
					nDst = d.unit(dst, nDst, rune(d.bits>>d.nbits)) //nolint:gosec // 16 bits: bits holds at most 21 (RFC 2152 modified base64)
					d.bits &= 1<<d.nbits - 1
				}
				nSrc++
				continue
			}
			nDst = d.endRun(dst, nDst)
			if c == '-' {
				nSrc++
			}
			continue
		}
		switch {
		case c >= 0x80:
			nDst = put(dst, nDst, replacementChar)
		case c == '+':
			if nSrc+1 >= len(src) {
				if !atEOF {
					return nDst, nSrc, transform.ErrShortSrc
				}
				nSrc++
				continue
			}
			if src[nSrc+1] == '-' {
				nDst = put(dst, nDst, '+')
				nSrc += 2
				continue
			}
			d.b64 = true
		default:
			dst[nDst] = c
			nDst++
		}
		nSrc++
	}
	if atEOF && d.b64 {
		if len(dst)-nDst < room {
			return nDst, nSrc, transform.ErrShortDst
		}
		nDst = d.endRun(dst, nDst)
	}
	return nDst, nSrc, nil
}
