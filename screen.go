package kalium5250

import (
	"strings"
	"time"

	"golang.org/x/text/encoding/charmap"
)

// Color is a 5250 extended color.
type Color uint8

// Extended colors. ColorDefault means the host did not choose one.
const (
	ColorDefault Color = iota
	ColorGreen
	ColorWhite
	ColorRed
	ColorBlue
	ColorPink
	ColorTurquoise
	ColorYellow
)

// Highlight is a 5250 extended highlighting value.
type Highlight uint8

// Highlighting values.
const (
	HighlightNone Highlight = iota
	HighlightBlink
	HighlightReverse
	HighlightUnderline
)

// Cell is one screen position.
type Cell struct {
	Rune       rune // never a control character; ' ' for nulls, attributes and hidden text
	Color      Color
	Background Color
	Highlight  Highlight
	Underline  bool

	FieldStart  bool // the position holds a field attribute
	Protected   bool
	Numeric     bool
	Hidden      bool
	Intensified bool
	Modified    bool
}

// Lock is the keyboard state.
type Lock uint8

// Keyboard states.
const (
	Unlocked Lock = iota
	LockSystem      // waiting for the host
	LockProtected   // operator error: input into a protected position (Reset clears)
	LockNumeric     // operator error: non-numeric input into a numeric field (Reset clears)
	LockOverflow    // operator error: no room to insert (Reset clears)
	LockInput       // a queued key could not be applied (Reset clears)
	LockValidation  // field exit or entry failed
)

// Screen is a snapshot of the display.
type Screen struct {
	Rows, Cols int
	Cells      []Cell // row-major, Rows*Cols
	Cursor     int    // index into Cells
	Formatted  bool   // any field attribute present in the buffer
	Lock       Lock
	Insert     bool // insert mode is on
}

// At returns the cell at a zero-based row and column.
func (s Screen) At(row, col int) Cell { return s.Cells[row*s.Cols+col] }

func (s Screen) validGrid() bool {
	return s.Cols > 0 && s.Rows > 0 && len(s.Cells)%s.Cols == 0 && len(s.Cells)/s.Cols == s.Rows
}

// Text returns the screen as Rows lines separated by newlines.
func (s Screen) Text() string {
	var b strings.Builder
	for i, c := range s.Cells {
		if i > 0 && i%s.Cols == 0 {
			b.WriteByte('\n')
		}
		b.WriteRune(c.Rune)
	}
	return b.String()
}

// Field attribute bits (5250). Bit 7 is always set on a field attribute byte.
const (
	faAttribute = 0x80 // marks this byte as a field attribute
	faProtected = 0x40
	faMDT       = 0x20
	faDisplay   = 0x10 // 0 = non-display (hidden)
	faIntense   = 0x08
	faColorMask = 0x07
)

// cell is a buffer position. On a field attribute, fg/bg/hl describe the field.
type cell struct {
	ch   byte // EBCDIC
	isFA bool
	fa   byte
	fg, bg, hl byte // raw extended attribute values, 0 = default
}

type screen struct {
	cp      *charmap.Charmap
	buf     []cell
	rows, cols int
	cursor  int
	lock    Lock
	aid     byte
	insert  bool
	alarms  uint64
	formatted bool
	dirty   bool // unformatted buffer modified by local input
}

var modelSizes = map[int][2]int{0: {24, 80}, 1: {27, 132}}

func newScreen(cp *charmap.Charmap) *screen {
	s := &screen{cp: cp, aid: aidNone, lock: LockSystem}
	s.rows, s.cols = 24, 80
	s.buf = make([]cell, s.rows*s.cols)
	return s
}

func (s *screen) inc(p int) int { return (p + 1) % len(s.buf) }
func (s *screen) dec(p int) int { return (p + len(s.buf) - 1) % len(s.buf) }

// field returns the position of the attribute governing p, wrapping, or -1 if unformatted.
func (s *screen) field(p int) int {
	for range s.buf {
		if s.buf[p].isFA {
			return p
		}
		p = s.dec(p)
	}
	return -1
}

func (s *screen) protected(p int) bool {
	f := s.field(p)
	return f >= 0 && (f == p || s.buf[f].fa&faProtected != 0)
}

func (s *screen) isInputStart(p int) bool {
	c := s.buf[p]
	return c.isFA && c.fa&faProtected == 0 && !s.buf[s.inc(p)].isFA
}

// firstInput returns the position of the first unprotected field whose
// attribute is at or after from, wrapping, or 0 if there is none.
func (s *screen) firstInput(from int) int {
	p := from
	for range s.buf {
		if s.isInputStart(p) {
			return s.inc(p)
		}
		p = s.inc(p)
	}
	return 0
}

// eraseUnprotected nulls unprotected positions from start up to stop, wrapping
// (start == stop means the whole buffer), in one pass.
func (s *screen) eraseUnprotected(start, stop int) {
	f := s.field(start)
	prot := f >= 0 && s.buf[f].fa&faProtected != 0
	p := start
	for {
		if c := s.buf[p]; c.isFA {
			prot = c.fa&faProtected != 0
		} else if !prot {
			s.buf[p] = cell{}
		}
		if p = s.inc(p); p == stop {
			return
		}
	}
}

func (s *screen) eraseAll() {
	clear(s.buf)
	s.cursor = 0
	s.formatted = false
	s.lock, s.aid = Unlocked, aidNone
}

func (s *screen) resetMDT(unprotectedOnly bool) {
	s.dirty = false
	for i := range s.buf {
		if c := &s.buf[i]; c.isFA && (!unprotectedOnly || c.fa&faProtected == 0) {
			c.fa &^= faMDT
		}
	}
}

func (s *screen) decode(c cell) rune {
	return decode(c, s.cp)
}

func colorOf(v byte) Color {
	switch v & 0x07 {
	case 1:
		return ColorGreen
	case 2:
		return ColorWhite
	case 3:
		return ColorRed
	case 4:
		return ColorBlue
	case 5:
		return ColorPink
	case 6:
		return ColorTurquoise
	case 7:
		return ColorYellow
	}
	return ColorDefault
}

func highlightOf(v byte) Highlight {
	switch v & 0x08 {
	case 0x08:
		return HighlightUnderline
	}
	return HighlightNone
}

func pick(a, b byte) byte {
	if a != 0 {
		return a
	}
	return b
}

func (s *screen) snapshot() Screen {
	out := Screen{Rows: s.rows, Cols: s.cols, Cells: make([]Cell, len(s.buf)), Cursor: s.cursor, Lock: s.lock, Insert: s.insert}
	out.Formatted = s.formatted
	var fa cell
	for i, c := range s.buf {
		if c.isFA {
			fa = c
		}
		o := &out.Cells[i]
		o.Rune = ' '
		o.Color = colorOf(pick(c.fg, fa.fg))
		o.Background = colorOf(pick(c.bg, fa.bg))
		o.Highlight = highlightOf(pick(c.hl, fa.hl))
		o.FieldStart = c.isFA
		if out.Formatted {
			o.Protected = fa.fa&faProtected != 0
			o.Hidden = fa.fa&faDisplay == 0
			o.Intensified = fa.fa&faIntense != 0
			o.Modified = fa.fa&faMDT != 0
		}
		if !c.isFA && !o.Hidden {
			o.Rune = s.decode(c)
		}
	}
	return out
}

var _ = time.Time{} // reserved
