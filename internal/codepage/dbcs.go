package codepage

import (
	"sync"
	"unicode"
	"unicode/utf8"
)

type MixedPage struct {
	chars  [65536]rune
	encode map[rune]uint16
}

// mixed expands a generated table of 5-byte entries: host code, rune, and 0 for
// a round trip mapping.
func mixed(table string) *MixedPage {
	p := &MixedPage{encode: make(map[rune]uint16)}
	for len(table) > 0 {
		b := uint16(table[0])<<8 | uint16(table[1])
		r := rune(table[2])<<8 | rune(table[3])
		p.chars[b] = r
		if table[4] == 0 {
			p.encode[r] = b
		}
		table = table[5:]
	}
	return p
}

func (p *MixedPage) EncodeRune(r rune) (uint16, bool) {
	code, ok := p.encode[r]
	return code, ok
}

func (p *MixedPage) Decode(b uint16) rune {
	if b == 0 || b == 0x4040 {
		return ' '
	}
	if r := p.chars[b]; r != 0 && !unicode.IsControl(r) {
		return r
	}
	return utf8.RuneError
}

// CCSID describes a mixed code page: its table and the values that name it to
// the host.
type CCSID struct {
	Page                        func() *MixedPage
	Keyboard, CodePage, CharSet string
	Printer                     byte // IBMIGCFEAT language
}

func lazy(table string) func() *MixedPage {
	return sync.OnceValue(func() *MixedPage { return mixed(table) })
}

var (
	page930, page939   = lazy(table930), lazy(table939)
	page933, page935   = lazy(table933), lazy(table935)
	page937, page1399  = lazy(table937), lazy(table1399)
	page1364, page1388 = lazy(table1364), lazy(table1388)
)

var Mixed = map[int]CCSID{
	930:  {page930, "JKB", "290", "1172", 'J'},
	5026: {page930, "JKB", "290", "1172", 'J'},
	939:  {page939, "JPB", "1027", "1172", 'J'},
	5035: {page939, "JPB", "1027", "1172", 'J'},
	1399: {page1399, "JPB", "1027", "1172", 'J'},
	933:  {page933, "KOB", "833", "1173", 'K'},
	1364: {page1364, "KOB", "833", "1173", 'K'},
	935:  {page935, "RCB", "836", "1174", 'S'},
	1388: {page1388, "RCB", "836", "1174", 'S'},
	937:  {page937, "TAB", "37", "1175", 'C'},
}
