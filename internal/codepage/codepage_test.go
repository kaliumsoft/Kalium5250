package codepage

import (
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func TestSingleBytePages(t *testing.T) {
	for ccsid, page := range SingleByte {
		cp := page()
		if _, ok := Announced(cp); !ok {
			t.Errorf("%d: not announced", ccsid)
		}
		// Invariant characters, which the Query reply and sign-on rely on.
		for _, r := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 .,-+" {
			b, ok := cp.EncodeRune(r)
			if want, _ := charmap.CodePage037.EncodeRune(r); !ok || b != want || cp.DecodeByte(b) != r {
				t.Errorf("%d: %q is %#x", ccsid, r, b)
			}
		}
	}
	for _, c := range []struct {
		ccsid int
		b     byte
		r     rune
	}{{273, 0xb5, '@'}, {285, 0x5b, '£'}, {424, 0x41, 'א'}, {870, 0xb1, 'Ą'}, {875, 0x41, 'Α'},
		{1025, 0xb9, 'А'}, {1141, 0x9f, '€'}, {1148, 0x9f, '€'}, {500, 0x4a, '['}} {
		p := SingleByte[c.ccsid]()
		if b, ok := p.EncodeRune(c.r); p.DecodeByte(c.b) != c.r || !ok || b != c.b {
			t.Errorf("%d: %#x is %q, %q encodes as %#x", c.ccsid, c.b, p.DecodeByte(c.b), c.r, b)
		}
	}
}

func TestDBCSTables(t *testing.T) {
	for id, c := range Mixed {
		p := c.Page()
		if code, _ := p.EncodeRune('A'); p.Decode(code) != 'A' || code > 0xff {
			t.Error(id, "A")
		}
		if code, _ := p.EncodeRune('　'); code != 0x4040 && code <= 0xff {
			t.Error(id, "no double-byte space")
		}
	}
}
