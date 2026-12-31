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
	"time"

	"github.com/kaliumsoft/Kalium5250/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

// Config describes a connection.
type Config struct {
	// Address is host:port. It is not dialed when Conn is set, but still
	// supplies the TLS server name.
	Address string
	// TLS enables TLS. Certificates are verified unless the caller's config
	// says otherwise. With StartTLS, it configures the upgrade instead.
	TLS *tls.Config
	// StartTLS requires a Telnet STARTTLS upgrade (option 46). Dial fails if
	// the host does not offer it or the handshake fails; the session never
	// continues in plaintext.
	StartTLS bool
	// Printer selects a printer session instead of a display. Model is then
	// ignored.
	Printer *PrinterConfig
	// Model is the 5250 model: 0 (24x80, the default) or 1 (also 27x132).
	Model int
	// DeviceName optionally requests a specific virtual device.
	DeviceName string
	// TerminalType overrides the terminal identity chosen from Model.
	TerminalType string
	// CodePage is the host EBCDIC code page. The default is charmap.CodePage037.
	CodePage *charmap.Charmap
	// CCSID selects the host code page by number instead of CodePage.
	// Single-byte: 37, 273, 277, 278, 280, 284, 285, 297, 424, 500, 870, 871,
	// 875, 1025, 1026, 1047, 1112, 1140 to 1149.
	// Mixed (DBCS): 930 or 5026, 939 or 5035, 1399 (Japanese), 933 or 1364
	// (Korean), 935 or 1388 (Simplified Chinese), 937 (Traditional Chinese).
	// A DBCS display is a 24x80 IBM-5555-C01 unless TerminalType says otherwise.
	CCSID int
	// KeepAlive, when positive, sends a Telnet NOP at this interval so that an
	// idle connection is not dropped. A failed write ends the session.
	KeepAlive time.Duration
	// SignOn asks the host to bypass the sign-on display. Displays only.
	SignOn *SignOnConfig
	// Enhanced advertises the enhanced (GUI) 5250 interface: the host may then
	// send windows, selection fields and scroll bars, reported in Screen.
	Enhanced bool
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
	printer              *printerState   // nil for a display
	dbcs                 *codepage.CCSID // nil for a single-byte session

	// STARTTLS state, set by Dial and then owned by the reader goroutine.
	startTLS, secure bool
	tlsConfig        *tls.Config
	tlsContext       context.Context

	// Auto sign-on, owned by the reader goroutine.
	signOn      *SignOnConfig // nil once sent, or if not asked for
	awaitSignOn bool          // credentials sent, response due

	wmu sync.Mutex // serializes writes to conn

	mu     sync.Mutex // guards the following
	term   terminal
	closed bool
	err    error
	keep   error // keep-alive write failure

	us, them [256]bool // Telnet options, owned by the reader goroutine
}

const nameChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-#$@"

func validName(s string, max int) bool {
	return len(s) <= max && strings.Trim(s, nameChars) == ""
}

// Dial connects and waits for the first screen record, or for a printer
// session the startup response (a refusal is a *StartupError). ctx bounds only Dial.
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
	var mixedCode *codepage.CCSID
	var cp codepage.Page = charmap.CodePage037
	if cfg.CodePage != nil {
		cp = cfg.CodePage
	}
	if cfg.CCSID != 0 {
		if cfg.CodePage != nil {
			return fail(errors.New("kalium5250: set CCSID or CodePage, not both"))
		}
		if c, ok := codepage.Mixed[cfg.CCSID]; ok {
			if cfg.Model != 0 && cfg.TerminalType == "" && cfg.Printer == nil {
				return fail(errors.New("kalium5250: a DBCS display is model 0"))
			}
			mixedCode = &c
		} else if page, ok := codepage.SingleByte[cfg.CCSID]; ok {
			cp = page()
		} else {
			return fail(fmt.Errorf("kalium5250: unsupported CCSID %d", cfg.CCSID))
		}
	}
	if cfg.KeepAlive < 0 {
		return fail(errors.New("kalium5250: negative keep-alive interval"))
	}
	var signOn *SignOnConfig
	if cfg.SignOn != nil {
		if cfg.Printer != nil {
			return fail(errors.New("kalium5250: a printer session cannot sign on"))
		}
		v, err := cfg.SignOn.normalize()
		if err != nil {
			return fail(err)
		}
		signOn = &v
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
	if p := cfg.Printer; p != nil {
		if p.Output == nil {
			return fail(errors.New("kalium5250: printer output is required"))
		}
		if !validValue(p.Font) || !validValue(p.Transform) {
			return fail(errors.New("kalium5250: invalid printer font or transform"))
		}
	}
	if conn == nil {
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", cfg.Address)
		if err != nil {
			return fail(err)
		}
		conn = c
	}
	var tc *tls.Config
	if cfg.TLS != nil || cfg.StartTLS {
		tc = &tls.Config{}
		if cfg.TLS != nil {
			tc = cfg.TLS.Clone()
		}
		if tc.ServerName == "" {
			if host, _, err := net.SplitHostPort(cfg.Address); err == nil {
				tc.ServerName = host
			}
		}
		if !cfg.StartTLS {
			t := tls.Client(conn, tc)
			if err := t.HandshakeContext(ctx); err != nil {
				return fail(err)
			}
			conn = t
		}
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
		term:         terminal{screen: newScreen(cp), device: m.device},
		startTLS:     cfg.StartTLS,
		tlsConfig:    tc,
		tlsContext:   ctx,
		signOn:       signOn,
	}
	s.term.enhanced = cfg.Enhanced
	if mixedCode != nil {
		s.dbcs, s.term.page = mixedCode, mixedCode.Page()
		s.terminalType, s.term.device = "IBM-5555-C01", "5555C01"
	}
	if cfg.Printer != nil {
		s.printer = newPrinter(*cfg.Printer, cp)
		s.terminalType = "IBM-3812-1"
		if mixedCode != nil {
			s.printer.page, s.printer.igc = s.term.page, mixedCode.Printer
			s.terminalType = "IBM-5553-B01"
		}
	}
	if cfg.TerminalType != "" {
		s.terminalType = cfg.TerminalType
	}
	go s.run()
	select {
	case <-s.ready:
		// Not before the session is up: a STARTTLS upgrade may still be due.
		if cfg.KeepAlive > 0 {
			go s.keepAlive(cfg.KeepAlive)
		}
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
	var printErr error
	if s.printer != nil {
		printErr = s.printer.closePartial()
	}
	s.mu.Lock()
	if s.keep != nil {
		err = fmt.Errorf("kalium5250: keep-alive: %w", s.keep)
	}
	if s.closed {
		err = ErrClosed
	}
	if printErr != nil {
		err = errors.Join(err, printErr)
	}
	s.closed, s.err = true, err
	s.mu.Unlock()
	s.conn.Close()
	close(s.done)
	s.changed()
}

func (s *Session) keepAlive(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
		}
		if err := s.raw(tnIAC, tnNOP); err != nil {
			s.mu.Lock()
			s.keep = err
			conn := s.conn
			s.mu.Unlock()
			conn.Close() // The reader then ends the session.
			return
		}
	}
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
	closed, conn := s.closed, s.conn
	s.closed = true
	s.mu.Unlock()
	if closed {
		return nil
	}
	return conn.Close()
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
	if s.printer != nil {
		s.mu.Unlock()
		return ErrLocked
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
		err := sc.enterText(text)
		autoEnter = err == nil && sc.autoEnter
		return err
	})
	if autoEnter {
		return s.attention(aidEnter, true)
	}
	return err
}

// Paste enters text at the cursor like Type, but never sends Enter: filling an
// auto-enter field moves on to the next field like any other. It returns how
// many characters (runes) were accepted. It stops with ErrProtected when text is
// left over after the last input field, rather than wrap to an earlier one, and
// at a selection field. Control characters such as tabs and newlines are not
// accepted.
func (s *Session) Paste(text string) (n int, err error) {
	err = s.do(func(sc *screen) error {
		n, err = sc.paste(text)
		return err
	})
	return n, err
}

// Backspace removes the character before the cursor within the field.
func (s *Session) Backspace() error { return s.do((*screen).backspace) }

// Delete removes the character under the cursor, shifting the field left. On a
// selection field choice it deselects the choice.
func (s *Session) Delete() error {
	autoEnter := false
	err := s.do(func(sc *screen) error {
		err := sc.delete()
		autoEnter = err == nil && sc.autoEnter
		return err
	})
	if autoEnter {
		return s.attention(aidEnter, true)
	}
	return err
}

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

// Up moves the cursor up, wrapping. In a selection field the arrows move
// between choices, and may send a scroll key the host asked for.
func (s *Session) Up() error { return s.arrow(dirUp) }

// Down moves the cursor down, wrapping.
func (s *Session) Down() error { return s.arrow(dirDown) }

// Left moves the cursor left, wrapping.
func (s *Session) Left() error { return s.arrow(dirLeft) }

// Right moves the cursor right, wrapping.
func (s *Session) Right() error { return s.arrow(dirRight) }

func (s *Session) arrow(d direction) error {
	var aid byte
	err := s.unlocked(func(sc *screen) { aid = sc.arrow(d) })
	if err == nil && aid != 0 {
		return s.attention(aid, true)
	}
	return err
}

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
	if s.printer != nil || sc.lock != Unlocked {
		s.mu.Unlock()
		return ErrLocked
	}
	if check && !sc.masked(aid) {
		if err := sc.checkFields(); err != nil {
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

// Enter sends the Enter key. On a choice of an auto-select selection field it
// selects the choice first.
func (s *Session) Enter() error {
	aid := byte(aidEnter)
	s.mu.Lock()
	if !s.closed && s.printer == nil && s.term.lock == Unlocked {
		aid = s.term.autoSelect()
	}
	s.mu.Unlock()
	return s.attention(aid, true)
}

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

// RollLeft sends the Roll Left key.
func (s *Session) RollLeft() error { return s.attention(aidLeft, true) }

// RollRight sends the Roll Right key.
func (s *Session) RollRight() error { return s.attention(aidRight, true) }

// NextWord moves the cursor to the start of the next word on the screen,
// wrapping. A word is a run of non-blank characters, in a field or not.
func (s *Session) NextWord() error { return s.unlocked(func(sc *screen) { sc.word(1) }) }

// PrevWord moves the cursor to the start of this or the previous word.
func (s *Session) PrevWord() error { return s.unlocked(func(sc *screen) { sc.word(-1) }) }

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
func (s *Session) Attn() error { return s.signal(flagAttention) }

// SysReq sends the system request signal. It works while the keyboard is locked.
func (s *Session) SysReq() error { return s.signal(flagSystemRequest) }

func (s *Session) signal(flag uint16) error {
	if s.printer != nil {
		return ErrLocked
	}
	return s.send(flag, opNone, nil)
}
