// DBCS: mixed EBCDIC code pages, shift-out/shift-in and the ideographic fields
// of the 5494 Functions Reference (SC30-3533), appendix A.

package kalium5250

import (
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// DBCSState tells which half of a double-byte character a cell holds.
type DBCSState uint8

// A double-byte character occupies two cells: the lead cell holds the rune and
// the trail cell is blank.
const (
	SingleByte DBCSState = iota
	DBCSLead
	DBCSTrail
)

// DisplayText is Text without the second cell of each double-byte character.
func (s Screen) DisplayText() string {
	var b strings.Builder
	for i, c := range s.Cells {
		if i > 0 && i%s.Cols == 0 {
			b.WriteByte('\n')
		}
		if c.DBCS != DBCSTrail {
			b.WriteRune(c.Rune)
		}
	}
	return b.String()
}

const (
	shiftOut = 0x0e
	shiftIn  = 0x0f
)

// Ideographic field types (FCW X'82xx').
const (
	dbcsNone   = iota // alphanumeric
	dbcsOnly          // double-byte characters between SO and SI
	dbcsPure          // graphic: double-byte characters without SO and SI
	dbcsEither        // alphanumeric or double-byte, chosen at entry
	dbcsOpen          // both, separated by SO and SI
)

type mixedPage struct {
	chars  [65536]rune
	encode map[rune]uint16
}

// mixed expands a generated table of 5-byte entries: host code, rune, and 0 for
// a round trip mapping.
func mixed(table string) *mixedPage {
	p := &mixedPage{encode: make(map[rune]uint16)}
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

func (p *mixedPage) decode(b uint16) rune {
	if b == 0 || b == 0x4040 {
		return ' '
	}
	if r := p.chars[b]; r != 0 && !unicode.IsControl(r) {
		return r
	}
	return utf8.RuneError
}

// ccsid describes a mixed code page: its table and the values that name it to
// the host.
type ccsid struct {
	page                        func() *mixedPage
	keyboard, codePage, charSet string
	printer                     byte // IBMIGCFEAT language
}

func lazy(table string) func() *mixedPage {
	return sync.OnceValue(func() *mixedPage { return mixed(table) })
}

var (
	page930, page939   = lazy(table930), lazy(table939)
	page933, page935   = lazy(table933), lazy(table935)
	page937, page1399  = lazy(table937), lazy(table1399)
	page1364, page1388 = lazy(table1364), lazy(table1388)
)

var ccsids = map[int]ccsid{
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

// pairs marks the double-byte characters of the buffer. It returns nil for a
// single-byte session.
func (s *screen) pairs() []DBCSState {
	if s.page == nil {
		return nil
	}
	out := make([]DBCSState, len(s.buf))
	var pure []*field
	for i := range s.fields {
		if s.fields[i].dbcs == dbcsPure {
			pure = append(pure, &s.fields[i])
		}
	}
	shifted, extended, end := false, false, 0
	for i := 0; i < len(s.buf); i++ {
		for len(pure) > 0 && pure[0].start <= i {
			end = pure[0].end()
			pure = pure[1:]
		}
		if s.ext != nil && s.ext[i] != 0 {
			extended = s.ext[i] == 0x81
		}
		switch b := s.buf[i]; {
		case isAttr(b):
			shifted = false
		case b == shiftOut:
			shifted = true
		case b == shiftIn:
			shifted = false
		case (shifted || extended || i < end) && i+1 < len(s.buf) && !isAttr(s.buf[i+1]) && s.buf[i+1] != shiftIn:
			out[i], out[i+1] = DBCSLead, DBCSTrail
			i++
		}
	}
	return out
}

// skipTrail keeps the cursor off the second half of a double-byte character.
func (s *screen) skipTrail(d direction) {
	p := s.pairs()
	if p == nil || p[s.cursor] != DBCSTrail {
		return
	}
	if d == dirRight {
		s.step(dirRight)
	} else {
		s.step(dirLeft)
	}
}

// doubleMode reports whether the field now takes only double-byte characters.
func (s *screen) doubleMode(f *field) bool {
	return f.dbcs == dbcsOnly || f.dbcs == dbcsPure || f.dbcs == dbcsEither && s.buf[f.start] == shiftOut
}

// region is the part of a double-byte field that holds characters.
func (f *field) region() (lo, hi int) {
	if f.dbcs == dbcsPure {
		return f.start, f.start + f.length&^1
	}
	return f.start + 1, f.end() - 1
}

// entry is where the cursor goes when it enters the field.
func (s *screen) entry(f *field) int {
	if s.doubleMode(f) && f.dbcs != dbcsPure {
		return f.start + 1
	}
	return f.start
}

// clearField nulls a field, keeping the shift characters its type requires.
func (s *screen) clearField(f *field) {
	shifted := f.dbcs == dbcsOnly || f.dbcs == dbcsEither && s.buf[f.start] == shiftOut
	clear(s.buf[f.start:f.end()])
	if shifted {
		s.buf[f.start], s.buf[f.end()-1] = shiftOut, shiftIn
	}
}

// shifted reports whether the position p of an open field is behind a shift-out.
func (s *screen) shifted(f *field, p int) bool {
	in := false
	for i := f.start; i < p; i++ {
		switch s.buf[i] {
		case shiftOut:
			in = true
		case shiftIn:
			in = false
		}
	}
	return in
}

// paired reports whether an open field's shift characters are well formed.
func (s *screen) paired(f *field) bool {
	in, n := false, 0
	for _, b := range s.buf[f.start:f.end()] {
		switch {
		case b == shiftOut:
			if in {
				return false
			}
			in, n = true, 0
		case b == shiftIn:
			if !in || n%2 != 0 {
				return false
			}
			in = false
		default:
			n++
		}
	}
	return !in
}

func (s *screen) notDouble() error {
	s.lock = LockDBCS
	return ErrDBCS
}

func (s *screen) overflow() error {
	s.lock = LockOverflow
	return ErrOverflow
}

// roomFor reports whether n positions before end are free to be shifted out.
func (s *screen) roomFor(end, n int) bool {
	return n <= end-s.cursor && !slices.ContainsFunc(s.buf[end-n:end], func(b byte) bool { return b != 0 && b != 0x40 })
}

// putCode types one character of a mixed code page.
func (s *screen) putCode(f *field, code uint16) error {
	wide := code > 0xff
	if f.dbcs == dbcsEither && s.cursor <= s.entry(f) &&
		!slices.ContainsFunc(s.buf[f.start:f.end()], func(b byte) bool { return b != 0 && b != 0x40 && b != shiftOut && b != shiftIn }) &&
		wide != s.doubleMode(f) {
		// The mode of an empty either field follows its first character.
		clear(s.buf[f.start:f.end()])
		s.cursor = f.start
		if wide {
			s.buf[f.start], s.buf[f.end()-1] = shiftOut, shiftIn
			s.cursor++
		}
	}
	switch {
	case s.doubleMode(f):
		if !wide {
			return s.notDouble()
		}
		return s.putDouble(f, code)
	case f.dbcs == dbcsOpen:
		return s.putOpen(f, code)
	case wide:
		return s.notDouble()
	}
	return s.put(f, byte(code))
}

// aligned moves the cursor to the start of a character of a double-byte field.
func (s *screen) aligned(f *field) (lo, hi int) {
	lo, hi = f.region()
	s.cursor = max(s.cursor, lo)
	s.cursor -= (s.cursor - lo) % 2
	return lo, hi
}

func (s *screen) putDouble(f *field, code uint16) error {
	_, hi := s.aligned(f)
	if s.cursor+2 > hi {
		return s.refuse()
	}
	if s.insert {
		if !s.roomFor(hi, 2) {
			return s.overflow()
		}
		copy(s.buf[s.cursor+2:hi], s.buf[s.cursor:])
	}
	s.buf[s.cursor], s.buf[s.cursor+1] = byte(code>>8), byte(code)
	s.typed(f, s.cursor+2, hi)
	return nil
}

// typed records an edit that ends just before next, in a field ending at end.
func (s *screen) typed(f *field, next, end int) {
	f.ffw |= ffwMDT
	s.autoEnter = f.ffw&ffwAutoEnter != 0 && next >= end
	f.unexited = f.needsExit() && next < end
	if next < end {
		s.cursor = next
	} else {
		s.tab()
	}
}

func (s *screen) putOpen(f *field, code uint16) error {
	p, in := s.cursor, s.shifted(f, s.cursor)
	switch {
	case s.buf[p] == shiftOut && !in && code > 0xff:
		p, in = p+1, true
	case !in && code > 0xff && p > f.start && s.buf[p-1] == shiftIn:
		p, in = p-1, true
	case s.buf[p] == shiftIn && in && code <= 0xff:
		p, in = p+1, false
	}
	var seq []byte
	insert, next := 0, 0
	switch {
	case code <= 0xff:
		if in {
			return s.notDouble()
		}
		seq, insert, next = []byte{byte(code)}, 1, p+1
	case in && s.buf[p] == shiftIn:
		seq, insert, next = []byte{byte(code >> 8), byte(code), shiftIn}, 2, p+2
	case in:
		seq, insert, next = []byte{byte(code >> 8), byte(code)}, 2, p+2
	default:
		// The cursor stays on the SI, so that the next character extends the run.
		seq, insert, next = []byte{shiftOut, byte(code >> 8), byte(code), shiftIn}, 4, p+3
	}
	if p+len(seq) > f.end() {
		return s.overflow()
	}
	old, from := slices.Clone(s.buf[f.start:f.end()]), s.cursor
	s.cursor = p
	if s.insert {
		if !s.roomFor(f.end(), insert) {
			s.cursor = from
			return s.overflow()
		}
		copy(s.buf[p+insert:f.end()], s.buf[p:])
	}
	copy(s.buf[p:], seq)
	if !s.paired(f) {
		copy(s.buf[f.start:], old)
		s.cursor = from
		return s.overflow()
	}
	s.typed(f, next, f.end())
	return nil
}

// remove shifts n positions out of [p, end).
func (s *screen) remove(p, end, n int) {
	n = min(n, end-p)
	copy(s.buf[p:end], s.buf[p+n:end])
	clear(s.buf[end-n : end])
}

func (s *screen) deleteDBCS(f *field) {
	p, end := s.cursor, f.end()
	switch {
	case s.doubleMode(f):
		_, end = s.aligned(f)
		s.remove(s.cursor, end, 2)
	case s.buf[p] == shiftOut && p+1 < end && s.buf[p+1] == shiftIn:
		s.remove(p, end, 2)
	case s.buf[p] == shiftOut || s.buf[p] == shiftIn:
		return
	case s.shifted(f, p):
		s.remove(p, end, 2)
		if p > f.start && s.buf[p-1] == shiftOut && s.buf[p] == shiftIn {
			s.cursor--
			s.remove(p-1, end, 2)
		}
	default:
		s.remove(p, end, 1)
	}
	f.ffw |= ffwMDT
	f.unexited = f.needsExit()
}

func (s *screen) backspaceDBCS(f *field) {
	if s.doubleMode(f) {
		lo, _ := s.aligned(f)
		if s.cursor > lo {
			s.cursor -= 2
			s.deleteDBCS(f)
		}
		return
	}
	q := s.cursor - 1
	if q >= f.start && (s.buf[q] == shiftIn || s.buf[q] == shiftOut) {
		q--
	}
	if q < f.start {
		return
	}
	if s.shifted(f, q+1) && s.buf[q] != shiftOut {
		q--
	}
	s.cursor = q
	s.deleteDBCS(f)
}

func (s *screen) eraseDBCS(f *field) {
	switch {
	case s.doubleMode(f):
		_, hi := s.aligned(f)
		if s.cursor < hi {
			clear(s.buf[s.cursor:hi])
		}
	case s.shifted(f, s.cursor):
		p := s.cursor
		if s.buf[p-1] == shiftOut {
			p--
			clear(s.buf[p:f.end()])
		} else {
			clear(s.buf[p:f.end()])
			s.buf[p] = shiftIn
		}
	default:
		clear(s.buf[s.cursor:f.end()])
	}
	f.ffw |= ffwMDT
	f.unexited = f.needsExit()
}

// exitDBCS is Field Exit: double-byte fields right-adjust with blanks.
func (s *screen) exitDBCS(f *field) {
	if s.doubleMode(f) {
		lo, hi := s.aligned(f)
		n := min(s.cursor, hi) - lo
		s.eraseDBCS(f)
		if a := f.ffw & ffwAdjust; a == adjustZero || a == adjustBlank {
			data := s.buf[lo:hi]
			copy(data[len(data)-n:], data[:n])
			for i := range len(data) - n {
				data[i] = 0x40
			}
		}
	} else {
		s.eraseDBCS(f)
	}
	f.unexited = false
	s.tab()
}
