// Single-byte host code pages. x/text has 37, 1047 and 1140; the others are
// generated from Unicode ICU mappings by docs/gen_sbcs.py.

package codepage

import (
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// codePages is the KBDTYPE, CODEPAGE and CHARSET announced for the x/text code
// pages. Generated tables carry their own.
var codePages = map[Page]announcement{
	charmap.CodePage037:  {"USB", "37", "697"},
	charmap.CodePage1047: {"USB", "1047", "697"},
	charmap.CodePage1140: {"USB", "1140", "695"},
}

// Page converts single-byte host text; *charmap.Charmap is one.
type Page interface {
	DecodeByte(byte) rune
	EncodeRune(rune) (byte, bool)
}

// announcement is the KBDTYPE, CODEPAGE and CHARSET that name a code page.
type announcement [3]string

type tablePage struct {
	names  announcement
	chars  []rune // 256, utf8.RuneError where unassigned
	encode map[rune]byte
}

func (p *tablePage) DecodeByte(b byte) rune { return p.chars[b] }

func (p *tablePage) EncodeRune(r rune) (byte, bool) {
	b, ok := p.encode[r]
	return b, ok
}

func Announced(cp Page) (announcement, bool) {
	if p, ok := cp.(*tablePage); ok {
		return p.names, true
	}
	a, ok := codePages[cp]
	return a, ok
}

func table(chars, keyboard, number, charSet string) func() Page {
	return sync.OnceValue(func() Page {
		p := &tablePage{announcement{keyboard, number, charSet}, []rune(chars), make(map[rune]byte, 256)}
		for b, r := range p.chars {
			if r != utf8.RuneError {
				p.encode[r] = byte(b)
			}
		}
		return p
	})
}

func builtin(c *charmap.Charmap) func() Page { return func() Page { return c } }

// The keyboard types are one of those the host lists for each code page.
// Confirmed against tn5250j: the values of 37, 273 to 297, 424, 500, 870 to 875,
// 1025, 1026 and 1141. Those of 1112 and 1142 to 1149 are from memory.
var SingleByte = map[int]func() Page{
	37:   builtin(charmap.CodePage037),
	273:  table(table273, "AGB", "273", "697"),
	277:  table(table277, "DMB", "277", "697"),
	278:  table(table278, "FNB", "278", "697"),
	280:  table(table280, "ITB", "280", "697"),
	284:  table(table284, "SPB", "284", "697"),
	285:  table(table285, "UKB", "285", "697"),
	297:  table(table297, "FAB", "297", "697"),
	424:  table(table424, "NCB", "424", "941"),
	500:  table(table500, "USI", "500", "697"),
	870:  table(table870, "PLB", "870", "959"),
	871:  table(table871, "ICB", "871", "697"),
	875:  table(table875, "GNB", "875", "925"),
	1025: table(table1025, "RUB", "1025", "1150"),
	1026: table(table1026, "TRB", "1026", "1152"),
	1047: builtin(charmap.CodePage1047),
	1112: table(table1112, "LTB", "1112", "1305"),
	1140: builtin(charmap.CodePage1140),
	1141: table(table1141, "AGB", "1141", "695"),
	1142: table(table1142, "DMB", "1142", "695"),
	1143: table(table1143, "FNB", "1143", "695"),
	1144: table(table1144, "ITB", "1144", "695"),
	1145: table(table1145, "SPB", "1145", "695"),
	1146: table(table1146, "UKB", "1146", "695"),
	1147: table(table1147, "FAB", "1147", "695"),
	1148: table(table1148, "USI", "1148", "695"),
	1149: table(table1149, "ICB", "1149", "695"),
}
