// Package kalium5250 is a TN5250 client (RFC 1205, RFC 4777) for 5250 midrange sessions.
package kalium5250

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"golang.org/x/text/encoding/charmap"
)

// Config describes a connection.
type Config struct {
	// Address is host:port. It is not dialed when Conn is set, but still
	// supplies the TLS server name.
	Address string
	// TLS enables TLS. Certificates are verified unless the caller's config
	// says otherwise.
	TLS *tls.Config
	// Model is the 5250 model: 0 (24x80, the default) or 1 (also 27x132).
	Model int
	// DeviceName optionally requests a specific virtual device.
	DeviceName string
	// TerminalType overrides the terminal identity chosen from Model.
	TerminalType string
	// CodePage is the host EBCDIC code page. The default is charmap.CodePage037.
	CodePage *charmap.Charmap
	// Conn is an already-open connection to use. Dial takes ownership of it.
	Conn net.Conn
	// Debug logs negotiation and host records to stderr.
	Debug bool
}

var models = []struct{ terminalType, device string }{
	{"IBM-3179-2", "3179002"},
	{"IBM-3477-FC", "3477000"},
}

// Session is a connected 5250 terminal. All methods are safe for concurrent use.
type Session struct {
	conn      net.Conn
	br        *bufio.Reader
	updates   chan struct{}
	ready     chan struct{}
	done      chan struct{}
	readyOnce sync.Once
	debug     bool

	terminalType, device string

	wmu sync.Mutex // serializes writes to conn

	mu     sync.Mutex // guards the following
	term   terminal
	closed bool
	err    error

	us, them [256]bool // Telnet options, owned by the reader goroutine
}

const nameChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-#$@"

func validName(s string, max int) bool {
	return len(s) <= max && strings.Trim(s, nameChars) == ""
}

// Dial connects and waits for the first screen record. ctx bounds only Dial.
func Dial(ctx context.Context, cfg Config) (*Session, error) {
	conn := cfg.Conn
	fail := func(err error) (*Session, error) {
		if conn != nil {
			conn.Close()
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, err
	}
	if cfg.CodePage == nil {
		cfg.CodePage = charmap.CodePage037
	}
	if cfg.Model < 0 || cfg.Model >= len(models) {
		return fail(fmt.Errorf("kalium5250: unsupported model %d", cfg.Model))
	}
	if !validName(cfg.DeviceName, 10) {
		return fail(errors.New("kalium5250: invalid device name"))
	}
	if !validName(cfg.TerminalType, 40) {
		return fail(errors.New("kalium5250: invalid terminal type"))
	}
	if conn == nil {
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", cfg.Address)
		if err != nil {
			return fail(err)
		}
		conn = c
	}
	if cfg.TLS != nil {
		tc := cfg.TLS.Clone()
		if tc.ServerName == "" {
			if host, _, err := net.SplitHostPort(cfg.Address); err == nil {
				tc.ServerName = host
			}
		}
		t := tls.Client(conn, tc)
		if err := t.HandshakeContext(ctx); err != nil {
			return fail(err)
		}
		conn = t
	}
	m := models[cfg.Model]
	s := &Session{
		conn:         conn,
		br:           bufio.NewReader(conn),
		updates:      make(chan struct{}, 1),
		ready:        make(chan struct{}),
		done:         make(chan struct{}),
		debug:        cfg.Debug,
		terminalType: m.terminalType,
		device:       strings.ToUpper(cfg.DeviceName),
		term:         terminal{screen: newScreen(cfg.CodePage), device: m.device},
	}
	if cfg.TerminalType != "" {
		s.terminalType = cfg.TerminalType
	}
	go s.run()
	select {
	case <-s.ready:
		return s, nil
	case <-s.done:
		return fail(fmt.Errorf("kalium5250: negotiation failed: %w", s.Err()))
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	}
}

func (s *Session) run() {
	err := s.read()
	s.mu.Lock()
	if s.closed {
		err = ErrClosed
	}
	s.closed, s.err = true, err
	s.mu.Unlock()
	s.conn.Close()
	close(s.done)
	s.changed()
}

func (s *Session) changed() {
	select {
	case s.updates <- struct{}{}:
	default:
	}
}

// Updates receives a value after the screen or session state changes.
func (s *Session) Updates() <-chan struct{} { return s.updates }

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err returns why the session ended: nil while connected, ErrClosed after Close.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close disconnects.
func (s *Session) Close() error {
	s.mu.Lock()
	closed := s.closed
	s.closed = true
	s.mu.Unlock()
	if closed {
		return nil
	}
	return s.conn.Close()
}

// Snapshot returns a copy of the screen.
func (s *Session) Snapshot() Screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.term.snapshot()
}

// do runs a local keyboard action.
func (s *Session) do(f func(*screen) error) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	err := f(s.term.screen)
	s.mu.Unlock()
	s.changed()
	return err
}

// unlocked runs a local action that needs an unlocked keyboard.
func (s *Session) unlocked(f func(*screen)) error {
	return s.do(func(sc *screen) error {
		if sc.lock != Unlocked {
			return ErrLocked
		}
		f(sc)
		return nil
	})
}

// Type enters text at the cursor.
func (s *Session) Type(text string) error {
	autoEnter := false
	err := s.do(func(sc *screen) error {
		f := sc.fieldAt(sc.cursor)
		err := sc.enterText(text)
		autoEnter = err == nil && sc.autoEnter(f)
		return err
	})
	if autoEnter {
		return s.Enter()
	}
	return err
}

// Backspace removes the character before the cursor within the field.
func (s *Session) Backspace() error { return s.do((*screen).backspace) }

// Delete removes the character under the cursor, shifting the field left.
func (s *Session) Delete() error { return s.do((*screen).delete) }

// EraseEOF erases from the cursor to the end of the field.
func (s *Session) EraseEOF() error { return s.do((*screen).eraseEOF) }

// EraseInput erases all input fields.
func (s *Session) EraseInput() error { return s.unlocked((*screen).eraseInput) }

// FieldExit completes the field and moves to the next one.
func (s *Session) FieldExit() error {
	return s.do(func(sc *screen) error { return sc.fieldExit(false) })
}

// FieldMinus is FieldExit for a negative number.
func (s *Session) FieldMinus() error {
	return s.do(func(sc *screen) error { return sc.fieldExit(true) })
}

// Dup fills the rest of the field with the duplicate marker.
func (s *Session) Dup() error { return s.do((*screen).dup) }

// Tab moves to the next input field.
func (s *Session) Tab() error { return s.unlocked((*screen).tab) }

// BackTab moves to the start of this or the previous input field.
func (s *Session) BackTab() error { return s.unlocked((*screen).backTab) }

// Home moves to the first input field.
func (s *Session) Home() error { return s.unlocked((*screen).home) }

// Newline moves to the first input position of a following line.
func (s *Session) Newline() error { return s.unlocked((*screen).newline) }

// Up moves the cursor up, wrapping.
func (s *Session) Up() error { return s.unlocked(func(sc *screen) { sc.move(-sc.cols) }) }

// Down moves the cursor down, wrapping.
func (s *Session) Down() error { return s.unlocked(func(sc *screen) { sc.move(sc.cols) }) }

// Left moves the cursor left, wrapping.
func (s *Session) Left() error { return s.unlocked(func(sc *screen) { sc.move(-1) }) }

// Right moves the cursor right, wrapping.
func (s *Session) Right() error { return s.unlocked(func(sc *screen) { sc.move(1) }) }

// SetCursor moves to a zero-based row and column.
func (s *Session) SetCursor(row, col int) error {
	return s.do(func(sc *screen) error { return sc.setCursor(row, col) })
}

// Insert toggles insert mode.
func (s *Session) Insert() error { return s.unlocked(func(sc *screen) { sc.insert = !sc.insert }) }

// Reset clears an operator or host error and leaves insert mode.
func (s *Session) Reset() error {
	return s.do(func(sc *screen) error { sc.reset(); return nil })
}

// attention sends an AID key with the data the outstanding read asks for.
func (s *Session) attention(aid byte, check bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	sc := s.term.screen
	if sc.lock != Unlocked {
		s.mu.Unlock()
		return ErrLocked
	}
	if check && !sc.masked(aid) {
		if err := sc.checkMandatory(); err != nil {
			s.mu.Unlock()
			s.changed()
			return err
		}
	}
	data := s.term.fieldData(s.term.read, aid)
	sc.lock, sc.insert = LockSystem, false
	s.term.read = 0
	s.mu.Unlock()
	s.changed()
	return s.send(0, opPutGet, data)
}

// Enter sends the Enter key.
func (s *Session) Enter() error { return s.attention(aidEnter, true) }

// Clear sends the Clear key.
func (s *Session) Clear() error { return s.attention(aidClear, false) }

// Help sends the Help key.
func (s *Session) Help() error { return s.attention(aidHelp, false) }

// Print sends the Print key.
func (s *Session) Print() error { return s.attention(aidPrint, false) }

// PageUp sends the Roll Down key.
func (s *Session) PageUp() error { return s.attention(aidPageUp, true) }

// PageDown sends the Roll Up key.
func (s *Session) PageDown() error { return s.attention(aidPageDown, true) }

// PF sends command function key 1 to 24.
func (s *Session) PF(n int) error {
	if n < 1 || n > len(pfAIDs) {
		return ErrRange
	}
	return s.attention(pfAIDs[n-1], true)
}

// PA sends program attention key 1 to 3.
func (s *Session) PA(n int) error {
	if n < 1 || n > len(paAIDs) {
		return ErrRange
	}
	return s.attention(paAIDs[n-1], false)
}

// Attn sends the attention signal. It works while the keyboard is locked.
func (s *Session) Attn() error { return s.send(flagAttention, opNone, nil) }

// SysReq sends the system request signal. It works while the keyboard is locked.
func (s *Session) SysReq() error { return s.send(flagSystemRequest, opNone, nil) }
