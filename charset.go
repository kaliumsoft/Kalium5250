package kalium5250

import "golang.org/x/text/encoding/charmap"

// encode translates a Unicode rune to a cell holding an EBCDIC byte in the
// given code page. Returns false when the rune cannot be encoded.
func encode(r rune, cp *charmap.Charmap) (cell, bool) {
	if b, ok := cp.EncodeRune(r); ok && b >= 0x40 {
		return cell{ch: b}, true
	}
	return cell{}, false
}

// decode translates a cell's EBCDIC byte to a Unicode rune using the code page.
func decode(c cell, cp *charmap.Charmap) rune {
	if c.ch == 0 || c.ch < 0x40 {
		return ' '
	}
	if r := cp.DecodeByte(c.ch); r != 0 {
		return r
	}
	return ' '
}

var _ = charmap.CodePage037 // reserved; screen picks the code page at construction
