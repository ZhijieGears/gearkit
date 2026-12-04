package datapack

import "net/netip"

// encodings turn the text of a range index's key into bytes that order like
// the keys. "ip" keeps IPv4 and IPv6 apart (one family byte, then the 4 or 16
// address bytes), because sources cover the IPv6 space with ranges such as
// ::/3 that hold the IPv4-mapped addresses; an IPv4-mapped IPv6 address
// (RFC 4291 section 2.5.5.2) stands for its IPv4 address.
var encodings = map[string]func(string) (string, bool){
	"ip": func(s string) (string, bool) {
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
}
