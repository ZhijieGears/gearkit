package datapack

import "net/netip"

type encoding struct {
	encode func(string) (string, bool)
	decode func([]byte) string
}

// encodings turn the text of a range index's key into bytes that order like
// the keys, and back. "ip" keeps IPv4 and IPv6 apart (one family byte, then
// the 4 or 16 address bytes), because sources cover the IPv6 space with ranges
// such as ::/3 that hold the IPv4-mapped addresses; an IPv4-mapped IPv6 address
// (RFC 4291 section 2.5.5.2) stands for its IPv4 address. A switch, not a map:
// a package-level map is built at init (launchpad docs/platform/performance.md section 2).
func encodingOf(name string) (encoding, bool) {
	switch name {
	case "ip":
		return ipEncoding, true
	}
	return encoding{}, false
}

var ipEncoding = encoding{
	encode: func(s string) (string, bool) {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return "", false
		}
		a = a.Unmap()
		if a.Is4() {
			b := a.As4()
			return "\x04" + string(b[:]), true
		}
		b := a.As16()
		return "\x06" + string(b[:]), true
	},
	decode: func(b []byte) string {
		switch {
		case len(b) == 5 && b[0] == 4:
			return netip.AddrFrom4([4]byte(b[1:])).String()
		case len(b) == 17 && b[0] == 6:
			return netip.AddrFrom16([16]byte(b[1:])).String()
		}
		return ""
	},
}
