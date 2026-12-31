// Enhanced (GUI) 5250: the WDSF structured fields for windows, selection fields
// and scroll bars, from the 5494 Functions Reference (SC30-3533), chapter 15.
// The constructs are drawn into the display buffer, as the 5494 does on a
// non-programmable workstation.

package kalium5250

import (
	"encoding/binary"
	"slices"
	"unicode"
	"unicode/utf8"
)

// Window is a window created by the host. Row and Col (zero-based) and Rows and
// Cols describe the inside of the border.
type Window struct {
	Row, Col, Rows, Cols int
	Restricted, PullDown bool // Restricted keeps the cursor inside
	Title, Footer        string
}

// SelectionKind is the type of a selection field.
type SelectionKind uint8

// Selection field types.
const (
	MenuBar                SelectionKind = 0x01
	SingleChoice           SelectionKind = 0x11 // radio buttons
	MultipleChoice         SelectionKind = 0x12 // check boxes
	SingleChoiceList       SelectionKind = 0x21
	MultipleChoiceList     SelectionKind = 0x22
	SingleChoicePullDown   SelectionKind = 0x31
	MultipleChoicePullDown SelectionKind = 0x32
	PushButtons            SelectionKind = 0x41
	PullDownPushButtons    SelectionKind = 0x51
)

// Multiple reports whether more than one choice can be selected.
func (k SelectionKind) Multiple() bool { return k&0x0f == 2 }

// Choice is one choice of a selection field. Row and Col are where the cursor
// goes to be on it, and Width is the length of the choice on screen.
type Choice struct {
	Row, Col, Width       int
	Text                  string
	Mnemonic              rune // 0 if none
	Selected, Unavailable bool
	Cursor                bool // the cursor is on this choice
}

// Selection is a selection field. To use it, move the cursor to a choice
// (arrows, Tab or SetCursor) and Type a space or its mnemonic, or press Enter in
// an auto-enter field.
type Selection struct {
	Kind      SelectionKind
	Row, Col  int // of the first choice
	AutoEnter bool
	Choices   []Choice
}

// ScrollBar is a scroll bar. Total and Position describe the scrolled data.
type ScrollBar struct {
	Row, Col, Length int
	Horizontal       bool
	Total, Position  int
}

// Limits on what an untrusted host can make us keep. 256 is the 5494's format
// table size.
const (
	maxConstructs = 128
	maxChoices    = 256
)

// WDSF structured field types.
const (
	sfSelection    = 0x50
	sfWindow       = 0x51
	sfUnrestrict   = 0x52
	sfScrollBar    = 0x53
	sfRemoveSelect = 0x58
	sfRemoveWindow = 0x59
	sfRemoveBar    = 0x5b
	sfRemoveAll    = 0x5f
)

// Choice states, as in flag byte 1 of the choice text minor structure.
const (
	choiceAvailable = iota
	choiceSelected
	choiceUnavailable
)

// Numeric and mnemonic selection techniques.
const (
	techUnderscored = 1
	techMnemonic    = 2
	techSingleDigit = 4
	techDoubleDigit = 5
)

type window struct {
	addr, depth, width   int // addr is the upper left attribute
	restrict, pullDown   bool
	title, footer        []byte
	restrictionWithdrawn bool
}

type choice struct {
	at, width      int // first text position and length; width 0 is a null choice
	state, flags   byte
	aid            byte
	body, text     []byte // as drawn, and without numbers and push button characters
	number         int    // for numeric selection, -1 if none
	mnemonic       rune
	mnemonicOffset int // within body, -1 if none
}

type barStyle struct {
	ends, shaft          byte // attributes
	top, bottom, bg, box byte // characters
}

type selection struct {
	addr                  int
	kind                  SelectionKind
	indicator, technique  byte
	autoEnter             byte // 0 no, 1 on select, 2 also on deselect, 3 not numeric
	autoSelect, mdt       bool
	noExit, clearOnUnlock bool
	country               byte
	rows, cols            int
	digit                 int // first digit of a double-digit number, or -1
	choices               []choice

	lead, cursorAttr  [3]byte // indexed by choice state
	indAttr, indUnav  byte
	indEmpty, indFull byte

	scroll     bool
	total, pos int
	barAt      int
	bar        barStyle
}

type scrollBar struct {
	addr, length    int
	horizontal, mdt bool
	total, pos      int
	style           barStyle
}

func (v *choice) selectable() bool { return v.width > 0 && v.flags&0x80 == 0 }

// find returns the index of the choice covering p, or -1.
func (f *selection) find(p int) int {
	for i := range f.choices {
		if c := &f.choices[i]; c.selectable() && p >= c.at && p < c.at+c.width {
			return i
		}
	}
	return -1
}

// first returns the position of the first choice that takes the cursor.
func (f *selection) first() int {
	for i := range f.choices {
		if f.choices[i].selectable() {
			return f.choices[i].at
		}
	}
	return f.addr
}

// choiceAt returns the selection field and choice at p.
func (s *screen) choiceAt(p int) (*selection, int) {
	for i := range s.selections {
		if j := s.selections[i].find(p); j >= 0 {
			return &s.selections[i], j
		}
	}
	return nil, -1
}

// draw stores a byte if p is on the screen.
func (s *screen) draw(p int, b byte) {
	if p >= 0 && p < len(s.buf) {
		s.buf[p] = b
		if s.ext != nil {
			s.ext[p] = 0
		}
	}
}

// or returns b unless it is zero, which selects the default.
func or(b, def byte) byte {
	if b == 0 {
		return def
	}
	return b
}

func attrOr(b, def byte) byte {
	if !isAttr(b) {
		return def
	}
	return b
}

// minors calls f for each minor structure. Its argument includes the length byte.
func minors(b []byte, f func(m []byte)) error {
	for len(b) > 0 {
		n := int(b[0])
		if n < 2 || n > len(b) {
			return errData
		}
		f(b[:n])
		b = b[n:]
	}
	return nil
}

// at returns m[i], or 0 if the structure ends before it.
func at(m []byte, i int) byte {
	if i < len(m) {
		return m[i]
	}
	return 0
}

// structuredOrder handles the structured field of a WDSF order: class, type and
// parameters. addr is the current display address.
func (s *screen) structuredOrder(b []byte, addr int) (newInput bool, err error) {
	if len(b) < 2 || b[0] != 0xd9 {
		return false, nil
	}
	p := b[2:]
	switch b[1] {
	case sfWindow:
		return false, s.createWindow(p, addr)
	case sfUnrestrict:
		for i := range s.windows {
			s.windows[i].restrictionWithdrawn = true
		}
	case sfSelection:
		return s.defineSelection(p, addr)
	case sfScrollBar:
		return false, s.defineScrollBar(p, addr)
	case sfRemoveWindow:
		s.windows = slices.DeleteFunc(s.windows, func(w window) bool { return w.addr == addr })
	case sfRemoveSelect:
		s.selections = slices.DeleteFunc(s.selections, func(f selection) bool { return f.addr == addr })
	case sfRemoveBar:
		s.bars = slices.DeleteFunc(s.bars, func(v scrollBar) bool { return v.addr == addr })
	case sfRemoveAll:
		s.windows, s.selections, s.bars = nil, nil, nil
	}
	return false, nil
}

func (s *screen) createWindow(p []byte, addr int) error {
	if len(p) < 5 {
		return errData
	}
	w := window{addr: addr, depth: int(p[3]), width: int(p[4]), restrict: p[0]&0x80 != 0, pullDown: p[0]&0x40 != 0}
	border := byte(0x3a) // blue
	chars := [8]byte{0x4b, 0x4b, 0x4b, 0x7a, 0x7a, 0x7a, 0x4b, 0x7a}
	type heading struct {
		flags, attr byte
		text        []byte
	}
	var headings []heading
	if err := minors(p[5:], func(m []byte) {
		switch m[1] {
		case 0x01: // border presentation
			border = attrOr(at(m, 4), border)
			for i := range chars {
				chars[i] = or(at(m, 5+i), chars[i])
			}
		case 0x10: // title or footer
			if len(m) > 6 && len(headings) < 2 {
				headings = append(headings, heading{m[2], at(m, 4), m[6:]})
			}
		}
	}); err != nil {
		return err
	}
	row, col := addr/s.cols, addr%s.cols
	if w.depth < 1 || w.width < 1 || row+w.depth+1 >= s.rows || col+w.width+4 >= s.cols {
		return nil // does not fit: ignored
	}
	// The attribute after the right border keeps what was in effect there.
	under := func(p int) byte {
		for ; p >= 0 && p < len(s.buf); p-- {
			if isAttr(s.buf[p]) {
				return s.buf[p]
			}
		}
		return 0x20
	}
	right := col + w.width // offset of the right border within a line
	for r := 0; r <= w.depth+1; r++ {
		line := addr + r*s.cols
		after := under(line + w.width + 5)
		s.draw(line, border)
		switch {
		case r == 0 && w.pullDown:
			s.draw(line+1, chars[3])
			s.draw(line+right-col+4, chars[4])
		case r == 0 || r == w.depth+1:
			left, mid, end := chars[0], chars[1], chars[2]
			if r > 0 {
				left, mid, end = chars[5], chars[6], chars[7]
			}
			s.draw(line+1, left)
			for i := 2; i < w.width+4; i++ {
				s.draw(line+i, mid)
			}
			s.draw(line+w.width+4, end)
		default:
			s.draw(line+1, chars[3])
			s.draw(line+2, 0x20)
			for i := 3; i < w.width+3; i++ {
				s.draw(line+i, 0)
			}
			s.draw(line+w.width+3, border)
			s.draw(line+w.width+4, chars[4])
		}
		s.draw(line+w.width+5, after)
	}
	for _, h := range headings {
		footer := h.flags&0x20 != 0
		if !footer && w.pullDown {
			continue
		}
		line, room := addr, w.width+2
		if footer {
			line += (w.depth + 1) * s.cols
		}
		attr := isAttr(h.attr)
		if attr {
			room = w.width
		}
		text := h.text[:min(len(h.text), room)]
		n := len(text)
		if attr {
			n += 2
		}
		start := 2 + (w.width+2-n)/2
		switch h.flags >> 6 {
		case 1:
			start = w.width + 4 - n
		case 2:
			start = 2
		}
		q := line + start
		if attr {
			s.draw(q, h.attr)
			q++
		}
		for i, b := range text {
			s.draw(q+i, b)
		}
		if attr {
			s.draw(q+len(text), border)
		}
		if footer {
			w.footer = slices.Clone(text)
		} else {
			w.title = slices.Clone(text)
		}
	}
	// A new window lifts the restriction of the earlier ones.
	for i := range s.windows {
		s.windows[i].restrictionWithdrawn = true
	}
	s.windows = slices.DeleteFunc(s.windows, func(o window) bool {
		return o.addr == w.addr && o.depth == w.depth && o.width == w.width
	})
	if len(s.windows) < maxConstructs {
		s.windows = append(s.windows, w)
	}
	return nil
}

func (s *screen) barStyle() barStyle {
	return barStyle{ends: 0x23, shaft: 0x23, top: 0xc1, bottom: 0xe5, bg: 0x7a, box: 0x5c}
}

// scrollStyle applies a scroll bar indicators minor structure.
func scrollStyle(b *barStyle, m []byte) {
	b.ends, b.shaft = attrOr(at(m, 4), b.ends), attrOr(at(m, 6), b.shaft)
	b.top, b.bottom = or(at(m, 7), b.top), or(at(m, 8), b.bottom)
	b.bg, b.box = or(at(m, 9), b.bg), or(at(m, 10), b.box)
}

func (s *screen) defineSelection(p []byte, addr int) (bool, error) {
	if len(p) < 16 {
		return false, errData
	}
	// p[0..2] flags, p[3] type, p[5] indicators for a display that can
	// underscore mnemonics, p[9..15] text size to country character.
	f := selection{
		addr: addr, kind: SelectionKind(p[3]), indicator: p[5] >> 4, technique: p[5] & 0x07, digit: -1,
		autoEnter: []byte{0, 1, 2, 3}[p[0]>>2&3], autoSelect: p[0]&0x02 != 0, mdt: p[0]&0x01 != 0,
		scroll: p[1]&0x80 != 0, noExit: p[1]&0x04 != 0, clearOnUnlock: p[2]&0x80 != 0,
		country: p[15], indEmpty: 0x4b, indFull: 0x61,
	}
	padSeparator := p[1]&0x40 != 0
	textSize, rows, cols, gap, sep := int(p[9]), int(p[10]), int(p[11]), int(p[12]), or(p[13], 0x4b)
	rest := p[16:]
	if f.scroll {
		if len(rest) < 8 {
			return false, errData
		}
		f.total, f.pos = int(binary.BigEndian.Uint32(rest)&0x7fffffff), int(binary.BigEndian.Uint32(rest[4:])&0x7fffffff)
		rest = rest[8:]
	}
	mouse := p[0] >> 6
	switch f.kind {
	case MenuBar, SingleChoice, MultipleChoice, SingleChoiceList, MultipleChoiceList,
		SingleChoicePullDown, MultipleChoicePullDown, PushButtons, PullDownPushButtons:
	default:
		return false, nil
	}
	menu := f.kind == MenuBar
	push := f.kind == PushButtons || f.kind == PullDownPushButtons
	if menu {
		rows = 1
	}
	if mouse == 2 || textSize < 1 || rows < 1 || cols < 1 || rows*cols > maxChoices {
		return false, nil // for displays with a mouse, or not presentable
	}
	f.rows, f.cols = rows, cols
	radio := f.indicator == 0 && !menu && !push
	numeric := f.indicator == 8 && (f.technique == techSingleDigit || f.technique == techDoubleDigit)
	digits := 0
	if numeric {
		digits = 1
		if f.technique == techDoubleDigit {
			digits = 2
		}
	}
	buttons := push && (f.indicator == 3 || f.indicator == 5)
	overlap := push && f.indicator == 5

	f.lead = [3]byte{0x20, 0x22, 0x3a}
	f.cursorAttr = [3]byte{0x21, 0x23, 0x3b}
	f.indAttr, f.indUnav = 0x20, 0x20
	if radio {
		f.lead[choiceSelected], f.cursorAttr[choiceSelected] = 0x20, 0x21
		if f.kind.Multiple() {
			f.indAttr, f.indEmpty = 0x24, 0x40
		}
	}
	if numeric {
		f.lead[choiceSelected], f.cursorAttr[choiceSelected] = 0x20, 0x21
		f.indAttr = 0x24
	}
	if buttons {
		f.indEmpty, f.indFull = 0x4c, 0x6e // < and >
	}
	f.bar = s.barStyle()

	var (
		choices    []choice
		newRow     []bool
		separator  []byte
		minorError error
	)
	if err := minors(rest, func(m []byte) {
		switch m[1] {
		case 0x01: // choice presentation attributes; bytes are mono, color pairs
			if at(m, 2)&0x40 == 0 {
				return
			}
			for i, dst := range []*byte{&f.cursorAttr[0], &f.cursorAttr[1], &f.cursorAttr[2],
				&f.lead[0], &f.lead[1], &f.lead[2], &f.indAttr, &f.indUnav} {
				*dst = attrOr(at(m, 4+2*i), *dst)
			}
		case 0x02: // choice indicators
			f.indEmpty, f.indFull = or(at(m, 3), f.indEmpty), or(at(m, 4), f.indFull)
		case 0x03:
			scrollStyle(&f.bar, m)
		case 0x09:
			separator = m
		case 0x10: // choice text
			if len(m) < 5 {
				minorError = errData
				return
			}
			if m[4]&0x40 == 0 || len(choices) >= maxChoices {
				return // for another kind of display
			}
			c := choice{state: m[2] >> 6, flags: m[3], number: -1, mnemonicOffset: -1}
			if c.state > choiceUnavailable {
				c.state = choiceUnavailable
			}
			body := m[5:]
			next := func() (byte, bool) {
				if len(body) == 0 {
					minorError = errData
					return 0, false
				}
				b := body[0]
				body = body[1:]
				return b, true
			}
			if m[2]&0x08 != 0 {
				b, ok := next()
				if !ok {
					return
				}
				if f.technique == techUnderscored || f.technique == techMnemonic {
					c.mnemonicOffset = int(b)
				}
			}
			if m[2]&0x04 != 0 {
				b, ok := next()
				if !ok {
					return
				}
				c.aid = b
			}
			var num []byte
			for range min(int(m[2]&0x03), 2) {
				b, ok := next()
				if !ok {
					return
				}
				num = append(num, b)
			}
			c.text = slices.Clone(body)
			if len(c.text) > 0 {
				if numeric && len(num) > 0 {
					n := 0
					for _, b := range num {
						if b >= 0xf0 && b <= 0xf9 {
							n = n*10 + int(b-0xf0)
							c.number = n
						}
					}
					if digits == 2 && len(num) == 1 {
						num = []byte{0x40, num[0]}
					}
					c.body = append(append(c.body, num[:min(len(num), digits)]...), sep)
					if padSeparator {
						c.body = append(c.body, 0x40)
					}
				}
				prefix := len(c.body)
				if push && f.indicator != 0x0f {
					left, right := byte(0x40), byte(0x40)
					if buttons && m[3]&0x04 == 0 {
						left, right = f.indEmpty, f.indFull
					}
					prefix++
					c.body = append(append(append(c.body, left), c.text...), right)
				} else {
					c.body = append(c.body, c.text...)
				}
				c.body = c.body[:min(len(c.body), textSize)]
				if o := c.mnemonicOffset; o >= 0 && o < len(c.text) && prefix+o < len(c.body) {
					c.mnemonic = unicode.ToLower(s.decode(c.text[o]))
					c.mnemonicOffset = prefix + o
				} else {
					c.mnemonicOffset = -1
				}
			}
			choices = append(choices, c)
			newRow = append(newRow, m[2]&0x20 != 0)
		}
	}); err != nil {
		return false, err
	}
	if minorError != nil {
		return false, minorError
	}

	// Lay the choices out in rows, left to right.
	single := rows == 1
	lead := 0
	if radio {
		lead = 2
	}
	row, x, col, right := 0, 0, 0, 0
	var placed []choice
	for i, c := range choices {
		if (menu && newRow[i] && col > 0) || (!menu && col >= cols) {
			row, x, col = row+1, 0, 0
		}
		if (menu && len(placed) >= cols) || (!menu && row >= rows) {
			break
		}
		width := textSize
		if single || menu {
			if len(c.body) == 0 {
				continue // ignored in a single row
			}
			width = len(c.body)
		}
		p := addr + row*s.cols + x // the leading attribute
		if len(c.body) > 0 {
			// The choice must be on its line, with the indicators to its left.
			room := p%s.cols + width + 1
			if p < 0 || p+width+1 >= len(s.buf) || room > s.cols || addr%s.cols < max(lead, digits+1) && (lead > 0 || digits > 0) {
				return false, nil
			}
			c.at, c.width = p+1, width
		} else {
			c.flags |= 0x80
		}
		placed = append(placed, c)
		col++
		step := lead + width + 2
		if overlap {
			step = width + 1
		}
		right = max(right, x+width+1)
		x += step
		if cols > 1 && !overlap {
			x += gap
		}
	}
	f.choices = placed
	if len(f.choices) == 0 {
		return false, nil
	}
	total := len(f.choices)
	for _, o := range s.selections {
		if o.addr != addr {
			total += len(o.choices)
		}
	}
	i := slices.IndexFunc(s.selections, func(o selection) bool { return o.addr == addr })
	if total > maxChoices || i < 0 && len(s.selections) >= maxConstructs {
		return false, nil
	}
	if f.scroll {
		f.barAt = addr + right
		if rows < 3 || f.barAt%s.cols+2 >= s.cols || f.barAt+(rows-1)*s.cols+2 >= len(s.buf) {
			f.scroll = false
		}
	}
	if i < 0 {
		s.selections = append(s.selections, f)
		i = len(s.selections) - 1
		slices.SortFunc(s.selections, func(a, b selection) int { return a.addr - b.addr })
		i = slices.IndexFunc(s.selections, func(o selection) bool { return o.addr == addr })
	} else {
		s.selections[i] = f
	}
	s.drawSelection(&s.selections[i])
	if len(separator) >= 5 {
		s.drawSeparator(separator, addr/s.cols+row+1)
	}
	return true, nil
}

// drawSeparator draws a menu bar separator: flags, start and end column,
// attributes and character.
func (s *screen) drawSeparator(m []byte, row int) {
	from, to := int(m[3])-1, int(at(m, 4))-1
	if row >= s.rows || from < 0 || to >= s.cols || from >= to {
		return
	}
	line, c := row*s.cols, or(at(m, 7), 0x60)
	for p := line + from; p <= line+to; p++ {
		s.draw(p, c)
	}
	if at(m, 2)&0x40 == 0 {
		s.draw(line+from, attrOr(at(m, 6), 0x3a))
		s.draw(line+to, 0x20)
	}
}

func (s *screen) drawSelection(f *selection) {
	selected := -1
	for i := range f.choices {
		c := &f.choices[i]
		if c.width == 0 {
			continue
		}
		s.draw(c.at-1, f.lead[c.state])
		for k := range c.width {
			b := byte(0x40)
			if k < len(c.body) {
				b = c.body[k]
			}
			s.draw(c.at+k, b)
		}
		s.draw(c.at+c.width, 0x20)
		if f.indicator == 0 && f.kind != MenuBar && f.kind != PushButtons && f.kind != PullDownPushButtons {
			attr, mark := f.indAttr, f.indEmpty
			if c.state == choiceUnavailable {
				attr = f.indUnav
			}
			if c.state == choiceSelected {
				mark = f.indFull
			}
			s.draw(c.at-3, attr)
			s.draw(c.at-2, mark)
		}
		if c.state == choiceSelected {
			selected = c.number
		}
	}
	if f.indicator == 8 && (f.technique == techSingleDigit || f.technique == techDoubleDigit) {
		n := 1
		if f.technique == techDoubleDigit {
			n = 2
		}
		s.draw(f.addr-n-1, f.indAttr)
		for i := n - 1; i >= 0; i-- {
			b := byte(0x40)
			if selected >= 0 {
				b = 0xf0 + byte(selected%10)
				if selected /= 10; selected == 0 {
					selected = -1
				}
			}
			s.draw(f.addr-n+i, b)
		}
	}
	if f.scroll {
		s.drawBar(f.barAt, f.rows, false, f.total, f.pos, f.bar)
	}
}

// drawBar draws a scroll bar whose leading attribute is at p.
func (s *screen) drawBar(p, length int, horizontal bool, total, pos int, st barStyle) {
	step, first, n := s.cols, 0, length
	if horizontal {
		step, first, n = 1, 1, length-2
	}
	arrows := n >= 5
	shaft := n
	if arrows {
		shaft = n - 2
	}
	// The slider shows the visible part of the total.
	size, start := shaft, 0
	if total > n {
		size = max(1, int(int64(shaft)*int64(n)/int64(total)))
		start = min(shaft-size, int(int64(shaft)*int64(max(pos, 0))/int64(total)))
	}
	for i := range n {
		c, attr := st.bg, st.shaft
		j := i
		if arrows {
			j--
		}
		switch {
		case arrows && i == 0:
			c, attr = st.top, st.ends
		case arrows && i == n-1:
			c, attr = st.bottom, st.ends
		case j >= start && j < start+size:
			c = st.box
		}
		q := p + (first+i)*step
		if horizontal {
			s.draw(q, c)
			continue
		}
		s.draw(q, attr)
		s.draw(q+1, c)
		s.draw(q+2, 0x20)
	}
	if horizontal {
		s.draw(p, st.ends)
		s.draw(p+length-1, 0x20)
	}
}

func (s *screen) defineScrollBar(p []byte, addr int) error {
	if len(p) < 11 {
		return errData
	}
	b := scrollBar{addr: addr, horizontal: p[0]&0x80 != 0, mdt: p[0]&0x01 != 0,
		total: int(binary.BigEndian.Uint32(p[2:]) & 0x7fffffff), pos: int(binary.BigEndian.Uint32(p[6:]) & 0x7fffffff),
		length: int(p[10]), style: s.barStyle()}
	if b.horizontal {
		b.style.top, b.style.bottom, b.style.bg = 0x4c, 0x6e, 0x60
	}
	if err := minors(p[11:], func(m []byte) {
		if m[1] == 0x03 {
			scrollStyle(&b.style, m)
		}
	}); err != nil {
		return err
	}
	if b.horizontal && (b.length < 7 || addr%s.cols+b.length > s.cols) ||
		!b.horizontal && (b.length < 3 || addr%s.cols+3 > s.cols || addr/s.cols+b.length > s.rows) {
		return nil
	}
	i := slices.IndexFunc(s.bars, func(o scrollBar) bool { return o.addr == addr })
	switch {
	case i >= 0:
		s.bars[i] = b
	case len(s.bars) < maxConstructs:
		s.bars = append(s.bars, b)
	default:
		return nil
	}
	s.drawBar(addr, b.length, b.horizontal, b.total, b.pos, b.style)
	return nil
}

// inbound is the data a selection field returns to a read.
func (f *selection) inbound() []byte {
	var out []byte
	if f.kind.Multiple() {
		out = make([]byte, f.rows*f.cols)
		for i, c := range f.choices {
			if c.state == choiceSelected && i < len(out) {
				out[i] = 0xf1
			}
		}
	} else {
		n := 0
		for i, c := range f.choices {
			if c.state == choiceSelected {
				n = 0x1f + i + 1
				break
			}
		}
		out = []byte{byte(n >> 8), byte(n)}
	}
	if f.scroll {
		out = append(out, 0, 0, 0, 0) // scroll increment: only a pointer sets it
	}
	return out
}

// set selects or deselects choice i and notes whether that sends Enter.
func (s *screen) set(f *selection, i int, on bool) {
	c := &f.choices[i]
	if on == (c.state == choiceSelected) {
		s.autoEnter = on && f.autoEnter != 0
	} else {
		if on && !f.kind.Multiple() {
			for j := range f.choices {
				if f.choices[j].state == choiceSelected {
					f.choices[j].state = choiceAvailable
				}
			}
		}
		c.state = choiceAvailable
		if on {
			c.state = choiceSelected
		}
		f.mdt = true
		s.autoEnter = f.autoEnter != 0 && (on || f.autoEnter == 2)
	}
	numeric := f.indicator == 8
	if numeric && (f.technique == techDoubleDigit || f.technique == techSingleDigit && f.autoEnter == 3) {
		s.autoEnter = false
	}
	s.drawSelection(f)
}

func (s *screen) refuse() error {
	s.lock = LockProtected
	return ErrProtected
}

// selectionKey handles a typed character on choice i of f.
func (s *screen) selectionKey(f *selection, i int, r rune) error {
	choose := func(j int, on bool) error {
		if f.choices[j].state == choiceUnavailable {
			return s.refuse()
		}
		s.cursor = f.choices[j].at
		s.set(f, j, on)
		return nil
	}
	country := f.country != 0 && r == s.decode(f.country)
	switch {
	case r == ' ':
		return choose(i, f.choices[i].state != choiceSelected)
	case r == '/' || country:
		return choose(i, true)
	}
	if f.indicator == 8 && r >= '0' && r <= '9' {
		d := int(r - '0')
		match := func(ok func(n int) bool) int {
			best := -1
			for j, c := range f.choices {
				if c.selectable() && c.number >= 0 && ok(c.number) && (best < 0 || c.number < f.choices[best].number) {
					best = j
				}
			}
			return best
		}
		if f.technique != techDoubleDigit {
			if j := match(func(n int) bool { return n == d }); j >= 0 {
				return choose(j, true)
			}
			return s.refuse()
		}
		j, first := -1, f.digit
		f.digit = -1
		if first >= 0 {
			j = match(func(n int) bool { return n == first*10+d })
		}
		if j < 0 {
			if j = match(func(n int) bool { return n == d }); j < 0 {
				j = match(func(n int) bool { return n/10 == d && n > 9 })
			}
			f.digit = d
		}
		if j < 0 {
			return s.refuse()
		}
		return choose(j, true)
	}
	for j, c := range f.choices {
		if c.selectable() && c.mnemonic != 0 && c.mnemonic == unicode.ToLower(r) {
			return choose(j, true)
		}
	}
	return s.refuse()
}

// autoSelect selects the choice under the cursor before Enter in an auto-select
// field, and returns the AID to send.
func (s *screen) autoSelect() byte {
	f, i := s.choiceAt(s.cursor)
	if f == nil || !f.autoSelect && !(f.indicator == 8) {
		return aidEnter
	}
	c := f.choices[i]
	if c.state == choiceUnavailable {
		return aidEnter
	}
	s.set(f, i, true)
	s.autoEnter = false
	if c.aid != 0 && f.autoEnter == 0 && f.autoSelect {
		return c.aid
	}
	return aidEnter
}

// unlockSelections drops the default selections of fields that ask for that.
func (s *screen) unlockSelections() {
	for i := range s.selections {
		f := &s.selections[i]
		if !f.clearOnUnlock {
			continue
		}
		for j := range f.choices {
			if f.choices[j].state == choiceSelected {
				f.choices[j].state = choiceAvailable
			}
		}
		s.drawSelection(f)
	}
}

type direction uint8

const (
	dirUp direction = iota
	dirDown
	dirLeft
	dirRight
)

// restriction returns the window that confines the cursor, or nil.
func (s *screen) restriction() *window {
	for i := len(s.windows) - 1; i >= 0; i-- {
		w := &s.windows[i]
		if !w.restrict || w.restrictionWithdrawn {
			continue
		}
		row, col := s.cursor/s.cols-w.addr/s.cols-1, s.cursor%s.cols-w.addr%s.cols-3
		if row >= 0 && row < w.depth && col >= 0 && col < w.width {
			return w
		}
		return nil
	}
	return nil
}

// step moves one position, staying inside a restricting window.
func (s *screen) step(d direction) {
	delta := [4]int{-s.cols, s.cols, -1, 1}[d]
	w := s.restriction()
	if w == nil {
		s.move(delta)
		return
	}
	top, left := w.addr/s.cols+1, w.addr%s.cols+3
	i := (s.cursor/s.cols-top)*w.width + s.cursor%s.cols - left
	switch d {
	case dirUp:
		i -= w.width
	case dirDown:
		i += w.width
	case dirLeft:
		i--
	case dirRight:
		i++
	}
	n := w.width * w.depth
	i = (i%n + n) % n
	s.cursor = (top+i/w.width)*s.cols + left + i%w.width
}

// arrow moves the cursor, between choices inside a selection field. It returns
// the AID to send when the host asked to scroll there.
func (s *screen) arrow(d direction) byte {
	f, i := s.choiceAt(s.cursor)
	if f == nil {
		s.step(d)
		s.skipTrail(d)
		if f, i := s.choiceAt(s.cursor); f != nil {
			s.cursor = f.choices[i].at
		}
		return 0
	}
	f.digit = -1
	cur := f.choices[i]
	flag := [4]byte{0x40, 0x20, 0x10, 0x08}[d]
	if cur.flags&flag != 0 {
		return [4]byte{aidPageUp, aidPageDown, aidLeft, aidRight}[d]
	}
	row, col := cur.at/s.cols, cur.at%s.cols
	best, dist := -1, 0
	for j, c := range f.choices {
		if j == i || !c.selectable() {
			continue
		}
		r, k := c.at/s.cols, c.at%s.cols
		var n int
		switch {
		case d == dirUp && k == col && r < row:
			n = row - r
		case d == dirDown && k == col && r > row:
			n = r - row
		case d == dirLeft && r == row && k < col:
			n = col - k
		case d == dirRight && r == row && k > col:
			n = k - col
		default:
			continue
		}
		if best < 0 || n < dist {
			best, dist = j, n
		}
	}
	if best >= 0 {
		s.cursor = f.choices[best].at
		return 0
	}
	if f.noExit {
		return 0
	}
	from := s.cursor
	for range len(s.buf) {
		s.step(d)
		if o, _ := s.choiceAt(s.cursor); o != f {
			if o, j := s.choiceAt(s.cursor); o != nil {
				s.cursor = o.choices[j].at
			}
			return 0
		}
	}
	s.cursor = from
	return 0
}

// text decodes a title or choice.
func (s *screen) text(b []byte) string {
	var out []byte
	wide := false
	for i := 0; i < len(b); i++ {
		switch {
		case s.page != nil && b[i] == shiftOut:
			wide = true
		case s.page != nil && b[i] == shiftIn:
			wide = false
		case wide && i+1 < len(b):
			out = utf8.AppendRune(out, s.page.Decode(uint16(b[i])<<8|uint16(b[i+1])))
			i++
		default:
			out = utf8.AppendRune(out, s.decode(b[i]))
		}
	}
	return string(out)
}

// snapshotGUI adds the constructs, the selection cursor and the mnemonics.
func (s *screen) snapshotGUI(out *Screen) {
	for _, w := range s.windows {
		out.Windows = append(out.Windows, Window{Row: w.addr/s.cols + 1, Col: w.addr%s.cols + 3,
			Rows: w.depth, Cols: w.width, Restricted: w.restrict && !w.restrictionWithdrawn,
			PullDown: w.pullDown, Title: s.text(w.title), Footer: s.text(w.footer)})
	}
	for i := range s.selections {
		f := &s.selections[i]
		v := Selection{Kind: f.kind, Row: f.first() / s.cols, Col: f.first() % s.cols, AutoEnter: f.autoEnter != 0}
		current := f.find(s.cursor)
		for j, c := range f.choices {
			if c.width == 0 {
				continue
			}
			v.Choices = append(v.Choices, Choice{Row: c.at / s.cols, Col: c.at % s.cols, Width: c.width,
				Text: s.text(c.text), Mnemonic: c.mnemonic, Selected: c.state == choiceSelected,
				Unavailable: c.state == choiceUnavailable, Cursor: j == current})
			for k := range c.width {
				cell := &out.Cells[c.at+k]
				if j == current {
					repaint(cell, f.cursorAttr[c.state])
				}
				if f.technique == techUnderscored && k == c.mnemonicOffset {
					cell.Underline = true
				}
			}
		}
		out.Selections = append(out.Selections, v)
	}
	for _, b := range s.bars {
		out.ScrollBars = append(out.ScrollBars, ScrollBar{Row: b.addr / s.cols, Col: b.addr % s.cols,
			Length: b.length, Horizontal: b.horizontal, Total: b.total, Position: b.pos})
	}
}

// repaint gives a cell the appearance of display attribute a.
func repaint(c *Cell, a byte) {
	v := Cell{Rune: c.Rune, Attribute: c.Attribute, Input: c.Input, DBCS: c.DBCS}
	attribute(a, &v)
	*c = v
}

// cloneGUI detaches a saved screen's constructs from the live ones.
func (s *screen) cloneGUI() {
	s.windows, s.bars = slices.Clone(s.windows), slices.Clone(s.bars)
	s.selections = slices.Clone(s.selections)
	for i := range s.selections {
		s.selections[i].choices = slices.Clone(s.selections[i].choices)
	}
}
