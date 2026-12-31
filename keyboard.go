package kalium5250

import (
	"bytes"
	"slices"
	"unicode"
)

// Attention identifier (AID) bytes.
const (
	aidEnter    = 0xf1
	aidHelp     = 0xf3
	aidPageUp   = 0xf4
	aidPageDown = 0xf5
	aidPrint    = 0xf6
	aidClear    = 0xbd
	aidLeft     = 0xd9 // Roll Left; confirmed against tn5250j
	aidRight    = 0xda // Roll Right
)

var pfAIDs = [24]byte{0x31, 0x32, 0x33, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3a, 0x3b, 0x3c,
	0xb1, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xbb, 0xbc}

var paAIDs = [3]byte{0x6c, 0x6e, 0x6b}

// editable returns the field under the cursor, locking the keyboard with an
// operator error if there is none.
func (s *screen) editable() (*field, error) {
	if s.lock != Unlocked {
		return nil, ErrLocked
	}
	f := s.fieldAt(s.cursor)
	if f == nil || !f.input() {
		s.lock = LockProtected
		return nil, ErrProtected
	}
	return f, nil
}

func allowed(ffw uint16, r rune) bool {
	switch ffw & ffwShift {
	case shiftAlphaOnly:
		return unicode.IsLetter(r) || r == ' ' || r == ',' || r == '.' || r == '-'
	case shiftNumericOnly:
		return r >= '0' && r <= '9' || r == ' ' || r == ',' || r == '.' || r == '-' || r == '+'
	case shiftDigitsOnly, shiftSignedNumeric:
		return r >= '0' && r <= '9'
	case shiftIO:
		return false
	}
	return true
}

// enterText stops early, with autoEnter set, when it fills an auto-enter field.
func (s *screen) enterText(text string) error {
	s.autoEnter = false
	for _, r := range text {
		if sel, i := s.choiceAt(s.cursor); sel != nil && s.lock == Unlocked {
			if err := s.selectionKey(sel, i, r); err != nil {
				return err
			}
			if s.autoEnter {
				break
			}
			continue
		}
		if err := s.typeRune(r); err != nil {
			return err
		}
		if s.autoEnter {
			break
		}
	}
	return nil
}

// typeRune enters one character into the field under the cursor.
func (s *screen) typeRune(r rune) error {
	f, err := s.editable()
	if err != nil {
		return err
	}
	if !allowed(f.ffw, r) {
		s.lock = LockNumeric
		return ErrNumeric
	}
	if f.ffw&ffwMonocase != 0 {
		r = unicode.ToUpper(r)
	}
	if s.page != nil {
		code, ok := s.page.EncodeRune(r)
		if !ok || code < 0x40 {
			return ErrUnmappable
		}
		err = s.putCode(f, code)
	} else {
		b, ok := s.cp.EncodeRune(r)
		if !ok || b < 0x40 {
			return ErrUnmappable
		}
		err = s.put(f, b)
	}
	return err
}

// paste is enterText without Enter; see Session.Paste.
func (s *screen) paste(text string) (n int, err error) {
	s.autoEnter = false
	filled := map[int]bool{} // starts of the fields this paste has left
	done := false
	for _, r := range text {
		if done {
			return n, ErrProtected
		}
		f, from := s.fieldAt(s.cursor), s.cursor
		if err := s.typeRune(r); err != nil {
			return n, err
		}
		n++
		if g := s.fieldAt(s.cursor); g != f || s.cursor <= from {
			filled[f.start] = true
			// Going backwards is a wrap, unless cursor progression asked.
			done = g == nil || filled[g.start] || f.next == 0 && s.cursor <= from
		}
	}
	s.autoEnter = false
	return n, nil
}

// put stores one byte at the cursor and advances.
func (s *screen) put(f *field, b byte) error {
	end := f.typingEnd()
	if s.cursor >= end {
		s.lock = LockProtected
		return ErrProtected
	}
	if s.insert {
		last := s.buf[end-1]
		if last != 0 && last != 0x40 {
			s.lock = LockOverflow
			return ErrOverflow
		}
		copy(s.buf[s.cursor+1:end], s.buf[s.cursor:])
	}
	s.buf[s.cursor] = b
	f.ffw |= ffwMDT
	s.autoEnter = f.ffw&ffwAutoEnter != 0 && s.cursor+1 >= end
	// A field filled to its last position needs no adjusting.
	f.unexited = f.needsExit() && s.cursor+1 < end
	if s.cursor+1 < end {
		s.cursor++
	} else if next := s.segment(f); next != nil {
		s.cursor = next.start
	} else {
		s.tab()
	}
	return nil
}

// segment returns the segment that follows f in a continued field, or nil.
func (s *screen) segment(f *field) *field {
	if f.cont != contFirst && f.cont != contMiddle {
		return nil
	}
	for i := range s.fields {
		if g := &s.fields[i]; g.start > f.start && g.input() && (g.cont == contLast || g.cont == contMiddle) {
			return g
		}
	}
	return nil
}

// eraseSegments nulls the rest of a continued field.
func (s *screen) eraseSegments(f *field) {
	for g := s.segment(f); g != nil; g = s.segment(g) {
		clear(s.buf[g.start:g.end()])
		g.ffw |= ffwMDT
	}
}

// wideEdit reports whether editing f has to respect double-byte characters.
func (s *screen) wideEdit(f *field) bool { return f.dbcs == dbcsOpen || s.doubleMode(f) }

// onChoice returns the selection field under the cursor if keys can act on it.
func (s *screen) onChoice() (*selection, int) {
	if s.lock != Unlocked {
		return nil, -1
	}
	return s.choiceAt(s.cursor)
}

// delete sets autoEnter when deselecting a choice sends Enter.
func (s *screen) delete() error {
	s.autoEnter = false
	if f, i := s.onChoice(); f != nil {
		if f.choices[i].state == choiceSelected {
			s.set(f, i, false)
		}
		return nil
	}
	f, err := s.editable()
	if err != nil {
		return err
	}
	if s.wideEdit(f) {
		s.deleteDBCS(f)
		return nil
	}
	if end := f.typingEnd(); s.cursor < end {
		copy(s.buf[s.cursor:end], s.buf[s.cursor+1:end])
		s.buf[end-1] = 0
	}
	f.ffw |= ffwMDT
	f.unexited = f.needsExit()
	return nil
}

func (s *screen) backspace() error {
	f, err := s.editable()
	if err != nil {
		return err
	}
	if s.wideEdit(f) {
		s.backspaceDBCS(f)
		return nil
	}
	if s.cursor == f.start {
		return nil
	}
	s.cursor--
	return s.delete()
}

func (s *screen) eraseEOF() error {
	f, err := s.editable()
	if err != nil {
		return err
	}
	if s.wideEdit(f) {
		s.eraseDBCS(f)
		return nil
	}
	clear(s.buf[s.cursor:f.end()])
	s.eraseSegments(f)
	f.ffw |= ffwMDT
	f.unexited = f.needsExit()
	return nil
}

// fieldExit erases from the cursor, right-adjusts as the field asks, sets the
// sign of a signed field and moves to the next field.
func (s *screen) fieldExit(minus bool) error {
	if f, _ := s.onChoice(); f != nil {
		s.tab()
		return nil
	}
	f, err := s.editable()
	if err != nil {
		return err
	}
	signed := f.signed()
	if minus && !signed && f.ffw&ffwShift != shiftNumericOnly {
		s.lock = LockNumeric
		return ErrNumeric
	}
	if s.wideEdit(f) && !minus {
		s.exitDBCS(f)
		return nil
	}
	n := s.cursor - f.start // characters entered
	data := s.buf[f.start:f.end()]
	sign := 0
	if signed {
		sign = 1
		n = min(n, len(data)-1)
	}
	// A numeric-only field carries its minus in the zone of the last digit.
	zoned := minus && !signed
	if zoned && (n == 0 || data[n-1] < 0xf0 || data[n-1] > 0xf9) {
		s.lock = LockNumeric
		return ErrNumeric
	}
	clear(data[n:])
	s.eraseSegments(f)
	adjust := f.ffw & ffwAdjust
	last := n - 1 // position of the last character once adjusted
	if signed || adjust == adjustZero || adjust == adjustBlank {
		fill := byte(0x40)
		if adjust == adjustZero {
			fill = 0xf0
		}
		width := len(data) - sign
		last = width - 1
		copy(data[width-n:width], data[:n])
		for i := range width - n {
			data[i] = fill
		}
	}
	switch {
	case zoned:
		data[last] = data[last]&0x0f | 0xd0
	case minus:
		data[len(data)-1] = 0x60
	}
	f.unexited = false
	f.ffw |= ffwMDT
	s.tab()
	return nil
}

// dup fills the rest of the field with the Dup marker.
func (s *screen) dup() error {
	f, err := s.editable()
	if err != nil {
		return err
	}
	if f.ffw&ffwDup == 0 {
		s.lock = LockProtected
		return ErrProtected
	}
	from, to := s.cursor, f.end()
	switch {
	case s.doubleMode(f):
		_, to = s.aligned(f)
		from = s.cursor
	case f.dbcs == dbcsOpen && s.cursor != f.start:
		s.lock = LockProtected
		return ErrProtected
	}
	for p := from; p < to; p++ {
		s.buf[p] = 0x1c
	}
	f.ffw |= ffwMDT
	f.unexited = false
	s.tab()
	return nil
}

func (s *screen) eraseInput() {
	for _, f := range s.inputFields() {
		s.clearField(f)
		f.ffw &^= ffwMDT
		f.unexited = false
	}
	for i := range s.selections {
		if f := &s.selections[i]; f.mdt {
			for j := range f.choices {
				if f.choices[j].state == choiceSelected {
					f.choices[j].state = choiceAvailable
				}
			}
			s.drawSelection(f)
		}
	}
	s.home()
}

func (s *screen) tab() {
	in := s.inputFields()
	if f := s.fieldAt(s.cursor); f != nil && f.next > 0 && int(f.next) <= len(in) {
		s.cursor = s.entry(in[f.next-1])
		return
	}
	stops := s.stops()
	ref := s.reference(stops)
	for _, t := range stops {
		if t.at > ref {
			s.cursor = t.land
			return
		}
	}
	s.home()
}

func (s *screen) backTab() {
	in := s.inputFields()
	if f := s.fieldAt(s.cursor); f != nil && s.cursor == s.entry(f) {
		for _, g := range in { // cursor progression, backwards
			if n := int(g.next); n > 0 && n <= len(in) && in[n-1] == f {
				s.cursor = s.entry(g)
				return
			}
		}
	}
	stops := s.stops()
	ref := s.cursor
	if f, _ := s.choiceAt(s.cursor); f != nil {
		ref = f.first()
	}
	for _, t := range slices.Backward(stops) {
		if t.land < ref {
			s.cursor = t.land
			return
		}
	}
	if len(stops) > 0 {
		s.cursor = stops[len(stops)-1].land
	}
}

// newline moves to the first input position on or after the next line.
func (s *screen) newline() {
	p := (s.cursor/s.cols + 1) % s.rows * s.cols
	for _, t := range s.stops() {
		if t.end > p {
			s.cursor = max(p, t.land)
			return
		}
	}
	s.home()
}

func (s *screen) move(delta int) {
	s.cursor = (s.cursor + delta + len(s.buf)) % len(s.buf)
}

func (s *screen) setCursor(row, col int) error {
	if row < 0 || row >= s.rows || col < 0 || col >= s.cols {
		return ErrRange
	}
	w, from := s.restriction(), s.cursor
	s.cursor = row*s.cols + col
	if w != nil && s.restriction() != w {
		s.cursor = from
		return ErrRange
	}
	if p := s.pairs(); p != nil && p[s.cursor] == DBCSTrail {
		s.cursor--
	}
	if f, i := s.choiceAt(s.cursor); f != nil {
		s.cursor = f.choices[i].at
	}
	return nil
}

// word moves to the next (step 1) or previous (step -1) start of a word.
func (s *screen) word(step int) {
	cells := s.snapshot().Cells
	blank := func(i int) bool { return cells[i].Rune == ' ' && cells[i].DBCS != DBCSTrail }
	w, from, n := s.restriction(), s.cursor, len(cells)
	for i := 1; i < n; i++ {
		p := ((from+step*i)%n + n) % n
		if blank(p) || p%s.cols != 0 && !blank(p-1) {
			continue
		}
		if s.cursor = p; w == nil || s.restriction() == w {
			return
		}
	}
	s.cursor = from
}

func (s *screen) reset() {
	if s.lock == LockSystem {
		return
	}
	if s.savedLine != nil {
		copy(s.buf[s.errorAt:], s.savedLine)
		s.savedLine = nil
	}
	s.lock, s.insert = Unlocked, false
}

// checkFields rejects Enter while a field is unfinished.
func (s *screen) checkFields() error {
	for _, f := range s.inputFields() {
		if f.unexited {
			// Just after the content, so that Field Exit keeps it.
			data := s.buf[f.start:f.typingEnd()]
			n := len(bytes.TrimRight(data, "\x00"))
			s.cursor, s.lock = f.start+min(n, f.length-1), LockFieldExit
			return ErrFieldExit
		}
		missing := f.ffw&ffwMandatoryEnter != 0 && !f.modified()
		if f.ffw&ffwAdjust == adjustMandatory && f.modified() {
			data := s.buf[f.start:f.end()]
			if s.doubleMode(f) {
				lo, hi := f.region()
				data = s.buf[lo:hi]
			}
			missing = slices.Contains(data, 0)
		}
		if missing {
			s.cursor, s.lock = f.start, LockMandatory
			return ErrMandatory
		}
	}
	return nil
}
