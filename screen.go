package kalium5250

import (
	"slices"
	"strings"

	"github.com/kaliumsoft/Kalium5250/internal/codepage"
)

// Color is a 5250 display color.
type Color uint8

// Colors selected by the 5250 display attributes.
const (
	ColorGreen Color = iota
	ColorWhite
	ColorRed
	ColorBlue
	ColorPink
	ColorTurquoise
	ColorYellow
)

// Cell is one screen position.
type Cell struct {
	Rune  rune // never a control character; ' ' for nulls, attributes and hidden text
	Color Color

	Reverse, Underline, Blink, Hidden bool

	Attribute bool // the position holds a display attribute
	Input     bool // the position is inside an input field
	DBCS      DBCSState
}

// Lock is the keyboard state.
type Lock uint8

// Keyboard states. All but Unlocked and LockSystem are cleared by Reset.
const (
	Unlocked      Lock = iota
	LockSystem         // waiting for the host
	LockHost           // the host reported an operator error
	LockProtected      // input into a protected position
	LockNumeric        // non-numeric input into a numeric field
	LockOverflow       // no room to insert
	LockMandatory      // a mandatory field is empty or not filled
	LockFieldExit      // a right-adjusted field was left without Field Exit
	LockDBCS           // a single-byte character in a double-byte position, or the reverse
)

func (l Lock) String() string {
	return [...]string{"ready", "wait", "host error", "protected", "numeric only", "no room", "mandatory field", "field exit needed", "wrong character width"}[l]
}

// Screen is a snapshot of the display.
type Screen struct {
	Rows, Cols     int
	Cells          []Cell // row-major, Rows*Cols
	Cursor         int    // index into Cells
	Lock           Lock
	Insert         bool // insert mode is on
	MessageWaiting bool
	Alarms         uint64 // increments each time the host sounds the alarm

	// Constructs of an enhanced session (Config.Enhanced). They are also drawn
	// into Cells.
	Windows    []Window // in creation order
	Selections []Selection
	ScrollBars []ScrollBar
}

// At returns the cell at a zero-based row and column.
func (s Screen) At(row, col int) Cell { return s.Cells[row*s.Cols+col] }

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

// Field format word bits (first byte high, second byte low).
const (
	ffwBypass         = 0x2000
	ffwDup            = 0x1000
	ffwMDT            = 0x0800
	ffwShift          = 0x0700
	ffwAutoEnter      = 0x0080
	ffwMonocase       = 0x0020
	ffwMandatoryEnter = 0x0008
	ffwAdjust         = 0x0007
)

// Shift/edit values of ffwShift.
const (
	shiftAlphaOnly     = 0x0100
	shiftNumeric       = 0x0200
	shiftNumericOnly   = 0x0300
	shiftDigitsOnly    = 0x0500
	shiftIO            = 0x0600
	shiftSignedNumeric = 0x0700
)

const (
	adjustZero      = 5
	adjustBlank     = 6
	adjustMandatory = 7
)

// field is one entry of the format table. start is the first data position;
// the leading display attribute is just before it.
type field struct {
	start, length int
	ffw           uint16
	unexited      bool // edited, and still waiting for Field Exit to adjust it

	// From field control words.
	dbcs      uint8 // ideographic field type
	cont      uint8 // continued field segment: contFirst, contLast, contMiddle
	next      uint8 // cursor progression: number of the next input field
	highlight uint8 // attribute while the cursor is in the field
}

func (f *field) end() int       { return f.start + f.length } // exclusive
func (f *field) input() bool    { return f.ffw&ffwBypass == 0 }
func (f *field) modified() bool { return f.ffw&ffwMDT != 0 }
func (f *field) signed() bool   { return f.ffw&ffwShift == shiftSignedNumeric }

// typingEnd is end without the sign position, which only Field Minus writes.
func (f *field) typingEnd() int {
	if f.signed() {
		return f.end() - 1
	}
	return f.end()
}

// needsExit reports whether Field Exit is what aligns the field's content.
func (f *field) needsExit() bool {
	a := f.ffw & ffwAdjust
	return f.signed() || a == adjustZero || a == adjustBlank
}

type screen struct {
	cp         codepage.Page
	rows, cols int
	buf        []byte // EBCDIC; 0x20-0x3f are display attributes
	fields     []field
	cursor     int
	lock       Lock
	insert     bool
	autoEnter  bool // typing filled an auto-enter field
	message    bool
	alarms     uint64

	errorRow  int     // zero-based, -1 for the last row
	pfMask    [3]byte // command keys that send no field data
	savedLine []byte  // line replaced by a host error message
	errorAt   int

	page       *codepage.MixedPage // nil for a single-byte session
	ext        []byte              // extended ideographic attributes, nil until used
	enhanced   bool
	windows    []window
	selections []selection
	bars       []scrollBar
}

func newScreen(cp codepage.Page) *screen {
	s := &screen{cp: cp, lock: LockSystem}
	s.resize(24, 80)
	return s
}

func (s *screen) resize(rows, cols int) {
	s.rows, s.cols = rows, cols
	s.buf = make([]byte, rows*cols)
	s.clearFormat()
	s.windows, s.ext = nil, nil
	s.cursor, s.insert = 0, false
}

func (s *screen) clearFormat() {
	s.fields, s.savedLine = nil, nil
	s.selections, s.bars = nil, nil
	s.errorRow, s.pfMask = -1, [3]byte{}
}

func isAttr(b byte) bool { return b >= 0x20 && b <= 0x3f }

// fieldAt returns the field containing p, or nil.
func (s *screen) fieldAt(p int) *field {
	for i := range s.fields {
		if f := &s.fields[i]; p >= f.start && p < f.end() {
			return f
		}
	}
	return nil
}

func (s *screen) addField(f field) {
	for i := range s.fields {
		if s.fields[i].start == f.start {
			// Control words are ignored when an entry is modified.
			old := s.fields[i]
			f.dbcs, f.cont, f.next, f.highlight = old.dbcs, old.cont, old.next, old.highlight
			s.fields[i] = f
			return
		}
	}
	i, _ := slices.BinarySearchFunc(s.fields, f.start, func(f field, p int) int { return f.start - p })
	s.fields = slices.Insert(s.fields, i, f)
}

// inputFields returns the unprotected fields in screen order.
func (s *screen) inputFields() (out []*field) {
	for i := range s.fields {
		if s.fields[i].input() {
			out = append(out, &s.fields[i])
		}
	}
	return out
}

// stop is a place Tab goes to: an input field or a selection field.
type stop struct {
	at, end, land int
	selection     *selection
}

func (s *screen) stops() (out []stop) {
	for _, f := range s.inputFields() {
		if f.cont == contLast || f.cont == contMiddle {
			continue
		}
		out = append(out, stop{at: f.start, end: f.end(), land: s.entry(f)})
	}
	for i := range s.selections {
		f := &s.selections[i]
		p := f.first()
		if f.find(p) < 0 {
			continue // no choice takes the cursor
		}
		out = append(out, stop{at: p, end: p + 1, land: p, selection: f})
	}
	slices.SortStableFunc(out, func(a, b stop) int { return a.at - b.at })
	return out
}

// reference is the position Tab and BackTab count from.
func (s *screen) reference(stops []stop) int {
	for _, t := range stops {
		if t.selection != nil && t.selection.find(s.cursor) >= 0 || t.selection == nil && s.cursor >= t.at && s.cursor < t.end {
			return t.at
		}
	}
	return s.cursor
}

func (s *screen) home() {
	if in := s.stops(); len(in) > 0 {
		s.cursor = in[0].land
		return
	}
	s.cursor = 0
}

// attribute fills in the appearance selected by display attribute a.
func attribute(a byte, c *Cell) {
	n := a & 0x1f
	switch {
	case n&0x07 == 0x07:
		c.Hidden = true
		return
	case n < 8:
		c.Color = [8]Color{ColorGreen, ColorGreen, ColorWhite, ColorWhite, ColorGreen, ColorGreen, ColorWhite}[n]
		c.Reverse, c.Underline = n&1 != 0, n&4 != 0
	case n < 16:
		c.Color = ColorRed
		c.Reverse = n&1 != 0
		c.Blink = n == 0x0a || n == 0x0b || n == 0x0e
		c.Underline = n >= 0x0c
	case n < 24:
		c.Color = [8]Color{ColorTurquoise, ColorTurquoise, ColorYellow, ColorYellow, ColorTurquoise, ColorTurquoise, ColorYellow}[n-16]
		c.Reverse, c.Underline = n&1 != 0, n >= 0x14
	default:
		c.Color = [8]Color{ColorPink, ColorPink, ColorBlue, ColorBlue, ColorPink, ColorPink, ColorBlue}[n-24]
		c.Reverse, c.Underline = n&1 != 0, n >= 0x1c
	}
}

func (s *screen) decode(b byte) rune {
	if b < 0x40 || b == 0xff {
		return ' '
	}
	var r rune
	if s.page != nil {
		r = s.page.Decode(uint16(b))
	} else {
		r = s.cp.DecodeByte(b)
	}
	if r >= ' ' && (r < 0x7f || r >= 0xa0) {
		return r
	}
	return ' '
}

func (s *screen) snapshot() Screen {
	out := Screen{Rows: s.rows, Cols: s.cols, Cells: make([]Cell, len(s.buf)), Cursor: s.cursor,
		Lock: s.lock, Insert: s.insert, MessageWaiting: s.message, Alarms: s.alarms}
	attr := byte(0x20)
	pairs := s.pairs()
	for i, b := range s.buf {
		c := &out.Cells[i]
		if isAttr(b) {
			attr = b
			c.Rune, c.Attribute = ' ', true
			continue
		}
		attribute(attr, c)
		c.Rune = ' '
		if !c.Hidden {
			c.Rune = s.decode(b)
		}
		switch b { // Dup and Field Mark markers
		case 0x1c:
			c.Rune = '*'
		case 0x1e:
			c.Rune = ';'
		}
		if pairs == nil {
			continue
		}
		switch c.DBCS = pairs[i]; c.DBCS {
		case DBCSLead:
			c.Rune = ' '
			if code := uint16(b)<<8 | uint16(s.buf[i+1]); code == 0x1c1c {
				c.Rune = '*'
			} else if !c.Hidden {
				c.Rune = s.page.Decode(code)
			}
		case DBCSTrail:
			c.Rune = ' '
		}
	}
	for _, f := range s.inputFields() {
		for p := f.start; p < f.end(); p++ {
			out.Cells[p].Input = true
		}
		if f.highlight != 0 && s.cursor >= f.start && s.cursor < f.end() {
			for p := f.start; p < f.end(); p++ {
				repaint(&out.Cells[p], f.highlight)
			}
		}
	}
	s.snapshotGUI(&out)
	return out
}
