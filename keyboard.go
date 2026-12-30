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
		b, ok := s.cp.EncodeRune(r)
		if !ok || b < 0x40 {
			return ErrUnmappable
		}
		if err := s.put(f, b); err != nil {
			return err
		}
		if s.autoEnter {
			break
		}
	}
	return nil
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
	} else {
		s.tab()
	}
	return nil
}

func (s *screen) delete() error {
	f, err := s.editable()
	if err != nil {
		return err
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
	clear(s.buf[s.cursor:f.end()])
	f.ffw |= ffwMDT
	f.unexited = f.needsExit()
	return nil
}

// fieldExit erases from the cursor, right-adjusts as the field asks, sets the
// sign of a signed field and moves to the next field.
func (s *screen) fieldExit(minus bool) error {
	f, err := s.editable()
	if err != nil {
		return err
	}
	signed := f.signed()
	if minus && !signed && f.ffw&ffwShift != shiftNumericOnly {
		s.lock = LockNumeric
		return ErrNumeric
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
	for p := s.cursor; p < f.end(); p++ {
		s.buf[p] = 0x1c
	}
	f.ffw |= ffwMDT
	f.unexited = false
	s.tab()
	return nil
}

func (s *screen) eraseInput() {
	for _, f := range s.inputFields() {
		clear(s.buf[f.start:f.end()])
		f.ffw &^= ffwMDT
		f.unexited = false
	}
	s.home()
}

func (s *screen) tab() {
	in := s.inputFields()
	for _, f := range in {
		if f.start > s.cursor {
			s.cursor = f.start
			return
		}
	}
	s.home()
}

func (s *screen) backTab() {
	in := s.inputFields()
	for _, f := range slices.Backward(in) {
		if f.start < s.cursor {
			s.cursor = f.start
			return
		}
	}
	if len(in) > 0 {
		s.cursor = in[len(in)-1].start
	}
}

// newline moves to the first input position on or after the next line.
func (s *screen) newline() {
	p := (s.cursor/s.cols + 1) % s.rows * s.cols
	for _, f := range s.inputFields() {
		if f.end() > p {
			s.cursor = max(p, f.start)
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
	s.cursor = row*s.cols + col
	return nil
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
			missing = slices.Contains(s.buf[f.start:f.end()], 0)
		}
		if missing {
			s.cursor, s.lock = f.start, LockMandatory
			return ErrMandatory
		}
	}
	return nil
}
