package kalium5250

import (
	"errors"
	"time"
	"unicode/utf8"
)

// key runs a screen action that may produce inbound reply data, sends it to
// the host, and waits for the keyboard restore.
func (s *Session) key(fn func(*screen) ([]byte, error), nbytes int) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.screen.lock != Unlocked {
		s.mu.Unlock()
		return ErrLocked
	}
	s.sentAt = time.Now()
	reply, err := fn(s.screen)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	if reply != nil {
		if err := s.sendData([]byte{0, 0, 0}, reply); err != nil {
			return err
		}
	}
	return nil
}

// editable reports whether the position under the cursor accepts input,
// locking the keyboard with an operator error if not.
func (s *screen) editable() error {
	if s.lock != Unlocked {
		return ErrLocked
	}
	if s.protected(s.cursor) {
		s.lock = LockProtected
		return ErrProtected
	}
	return nil
}

func (s *screen) setMDT(p int) {
	if f := s.field(p); f >= 0 {
		s.buf[f].fa |= faMDT
	}
}

// enterText types text, one rune at a time, stopping at the first error.
func (s *screen) enterText(text string) error {
	for len(text) > 0 {
		_, n := utf8.DecodeRuneInString(text)
		if err := s.editable(); err != nil {
			return err
		}
		r := rune(text[0])
		c, ok := encode(r, s.cp)
		if !ok {
			return ErrUnmappable
		}
		if err := s.putCharacter(c, true); err != nil {
			return err
		}
		text = text[n:]
	}
	return nil
}

// fieldEnd returns the positions from the cursor to the end of its field
// (to the end of the buffer if unformatted).
func (s *screen) fieldEnd() (ps []int) {
	formatted := s.field(s.cursor) >= 0
	for p := s.cursor; !s.buf[p].isFA && len(ps) < len(s.buf); p = s.inc(p) {
		ps = append(ps, p)
		if !formatted && p == len(s.buf)-1 {
			break
		}
	}
	return ps
}

// makeRoom shifts the field right from the cursor up to its first null.
func (s *screen) makeRoom() bool {
	ps := s.fieldEnd()
	if len(ps) == 0 {
		return false
	}
	last := ps[len(ps)-1]
	if s.buf[last].ch != 0 && s.buf[last].ch != 0x40 {
		return false
	}
	for i := len(ps) - 1; i > 0; i-- {
		s.buf[ps[i]] = s.buf[ps[i-1]]
	}
	return true
}

// newline moves to the first input position on or after the next line.
func (s *screen) newline() {
	p := (s.cursor/s.cols + 1) % s.rows * s.cols
	f := s.field(p)
	if f < 0 {
		s.cursor = p
		return
	}
	protected := s.buf[f].fa&faProtected != 0
	for range s.buf {
		if c := s.buf[p]; c.isFA {
			protected = c.fa&faProtected != 0
		} else if !protected {
			s.cursor = p
			return
		}
		p = s.inc(p)
	}
	s.cursor = 0
}

func (s *screen) delete() error {
	if err := s.editable(); err != nil {
		return err
	}
	ps := s.fieldEnd()
	for i, p := range ps {
		c := cell{}
		if i+1 < len(ps) {
			c = s.buf[ps[i+1]]
		}
		s.buf[p] = c
	}
	s.setMDT(s.cursor)
	return nil
}

// backspace removes the character before the cursor, stopping at the field start.
func (s *screen) backspace() error {
	if err := s.editable(); err != nil {
		return err
	}
	p := s.dec(s.cursor)
	if s.buf[p].isFA || (s.cursor == 0 && s.field(0) < 0) {
		return nil
	}
	s.cursor = p
	return s.delete()
}

func (s *screen) eraseEOF() error {
	if err := s.editable(); err != nil {
		return err
	}
	for _, p := range s.fieldEnd() {
		s.buf[p] = cell{}
	}
	s.setMDT(s.cursor)
	return nil
}

func (s *screen) eraseInput() error {
	if s.lock != Unlocked {
		return ErrLocked
	}
	s.eraseAllUnprotected()
	return nil
}

func (s *screen) eraseAllUnprotected() {
	if s.field(0) < 0 {
		clear(s.buf)
		s.cursor = 0
	} else {
		s.eraseUnprotected(0, 0)
		s.resetMDT(true)
		s.cursor = s.firstInput(len(s.buf) - 1)
	}
	s.lock, s.aid = Unlocked, aidNone
}

func (s *screen) tab() { s.cursor = s.firstInput(s.cursor) }

func (s *screen) backTab() {
	p := s.dec(s.cursor)
	for range s.buf {
		if s.isInputStart(p) && s.inc(p) != s.cursor {
			s.cursor = s.inc(p)
			return
		}
		p = s.dec(p)
	}
	s.cursor = 0
}

func (s *screen) home() { s.cursor = s.firstInput(len(s.buf) - 1) }

func (s *screen) move(delta int) {
	s.cursor = (s.cursor + delta + len(s.buf)) % len(s.buf)
	s.alignCursor()
}

func (s *screen) alignCursor() {
	if s.buf[s.cursor].isFA {
		s.cursor = s.inc(s.cursor)
	}
}

func (s *screen) setCursor(row, col int) error {
	if row < 0 || row >= s.rows || col < 0 || col >= s.cols {
		return ErrRange
	}
	s.cursor = row*s.cols + col
	s.alignCursor()
	return nil
}

// attention handles an AID key and returns the inbound data to send, nil if none.
func (s *screen) attention(aid byte) ([]byte, error) {
	if s.lock != Unlocked {
		return nil, ErrLocked
	}
	s.aid, s.lock = aid, LockSystem
	return s.readInputFields(), nil
}

func (s *screen) putCharacter(c cell, advance bool) error {
	if s.insert && !s.makeRoom() {
		s.lock = LockOverflow
		return ErrOverflow
	}
	s.buf[s.cursor] = c
	s.setMDT(s.cursor)
	if !advance {
		return nil
	}
	s.advance()
	return nil
}

func (s *screen) advance() {
	s.cursor = s.inc(s.cursor)
	if c := s.buf[s.cursor]; c.isFA {
		if c.fa&faProtected != 0 {
			s.cursor = s.firstInput(s.cursor)
		} else {
			s.cursor = s.inc(s.cursor)
		}
	}
}

func (s *screen) special(ch byte, dup bool) error {
	if err := s.editable(); err != nil {
		return err
	}
	if err := s.putCharacter(cell{ch: ch}, !dup); err != nil {
		return err
	}
	if dup {
		s.tab()
	}
	return nil
}

func (s *screen) cursorSelect() ([]byte, error) {
	if s.lock != Unlocked {
		return nil, ErrLocked
	}
	f := s.field(s.cursor)
	if f < 0 {
		return nil, ErrNotSupported
	}
	s.buf[f].fa |= faMDT
	return s.attention(aidSelect)
}

var _ = errors.New // reserved
var _ = time.Time{} // reserved
