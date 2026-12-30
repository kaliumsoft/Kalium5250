// Package kalium5250 is a TN5250 / TN5250E client for 5250 midrange sessions.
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
	// StartTLS requires a Telnet STARTTLS upgrade before returning a session.
	StartTLS bool
	// Model is the 5250 model: 0 (24x80, the default) or 1 (27x132).
	Model int
	// LUName optionally requests a specific logical unit.
	LUName string
	// DisableTN5250E forces classic TN5250 negotiation (no enhanced functions).
	DisableTN5250E bool
	// TerminalType overrides the generated terminal identity.
	TerminalType string
	// CodePage is the host EBCDIC code page. The default is charmap.CodePage037.
	CodePage *charmap.Charmap
	// Conn is an already-open connection to use. Dial takes ownership of it.
	Conn net.Conn
	// Debug enables verbose Telnet negotiation logging to stderr.
	Debug bool
}

// Session is a connected 5250 terminal. All methods are safe for concurrent use.
type Session struct {
	conn         net.Conn
	br           *bufio.Reader
	model        int
	waitMu       sync.Mutex
	wake         chan struct{}
	updates      chan struct{}
	ready        chan struct{}
	done         chan struct{}

	wmu sync.Mutex // serializes writes to conn

	mu           sync.Mutex // guards the following
	screen       *screen
	closed       bool
	err          error
	lu           string
	tn5250e      bool
	responses    bool
	remoteEcho   bool
	seq          uint16
	sentAt       time.Time
	lastResponse time.Duration
	typeahead    bool
	keys         []queuedKey
	keyBytes     int

	// Negotiation state, owned by the reader goroutine.
	us, them           [256]bool
	debug              bool
	requestedLU        string
	luNames            []string
	luIndex            int
	disableTN5250E     bool
	terminalType       string
	tlsConfig          *tls.Config
	tlsContext         context.Context
	startTLS           bool
	secure             bool
	sentTType          bool
	functionsDone      bool
	readyOnce          sync.Once
}

// Dial connects and completes 5250 negotiation.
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
	if _, ok := modelSizes[cfg.Model]; !ok {
		return fail(fmt.Errorf("kalium5250: unsupported model %d", cfg.Model))
	}
	if len(cfg.LUName) > 32 || printable([]byte(cfg.LUName)) != cfg.LUName || strings.Contains(cfg.LUName, "@") {
		return fail(errors.New("kalium5250: invalid LU name"))
	}
	if len(cfg.TerminalType) > 40 {
		return fail(fmt.Errorf("kalium5250: invalid terminal type"))
	}
	for _, r := range cfg.TerminalType {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-", r) {
			return fail(fmt.Errorf("kalium5250: invalid terminal type"))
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
	s := &Session{
		conn:          conn,
		br:            bufio.NewReader(conn),
		model:         cfg.Model,
		disableTN5250E: cfg.DisableTN5250E, terminalType: cfg.TerminalType,
		tlsConfig:     tc, tlsContext: ctx, startTLS: cfg.StartTLS, secure: tc != nil && !cfg.StartTLS,
		debug:         cfg.Debug,
		screen:        newScreen(cfg.CodePage),
		updates:       make(chan struct{}, 1),
		ready:         make(chan struct{}),
		done:          make(chan struct{}),
		requestedLU:   cfg.LUName,
		luNames:       []string{cfg.LUName},
	}

	// Kickstart negotiation with servers that wait for the client to offer
	// BINARY and EOR first.
	if err := s.initiateNegotiation(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("kalium5250: failed to initiate negotiation: %w", err)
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
	_ = s.closed
	s.mu.Unlock()
	s.mu.Lock()
	if s.closed {
		err = ErrClosed
	}
	s.closed, s.err = true, err
	s.keys, s.keyBytes = nil, 0
	s.mu.Unlock()
	s.conn.Close()
	close(s.done)
	s.changed()
}

func (s *Session) changed() {
	s.waitMu.Lock()
	if s.wake != nil {
		close(s.wake)
		s.wake = nil
	}
	s.waitMu.Unlock()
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
	s.keys, s.keyBytes = nil, 0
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
	return s.screen.snapshot()
}

// MaxSize returns the configured maximum screen size.
func (s *Session) MaxSize() (rows, cols int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screen.rows, s.screen.cols
}

// Model returns the 5250 model number.
func (s *Session) Model() int { return s.model }

// LUName returns the logical unit assigned by a TN5250E host, or "".
func (s *Session) LUName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lu
}

// TN5250E reports whether TN5250E was negotiated (otherwise classic TN5250).
func (s *Session) TN5250E() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tn5250e
}

// do runs a local keyboard action.
func (s *Session) do(f func(*screen) error) error {
	return s.key(func(sc *screen) ([]byte, error) { return nil, f(sc) }, 1)
}

// Type enters text at the cursor.
func (s *Session) Type(text string) error {
	return s.key(func(sc *screen) ([]byte, error) {
		return nil, sc.enterText(text)
	}, len(text)+1)
}

// Backspace removes the character before the cursor within the field.
func (s *Session) Backspace() error { return s.do((*screen).backspace) }

// Delete removes the character under the cursor, shifting the field left.
func (s *Session) Delete() error { return s.do((*screen).delete) }

// EraseEOF erases from the cursor to the end of the field.
func (s *Session) EraseEOF() error { return s.do((*screen).eraseEOF) }

// EraseInput erases all input fields.
func (s *Session) EraseInput() error { return s.do((*screen).eraseInput) }

func (s *Session) cursor(f func(*screen)) error {
	return s.do(func(sc *screen) error { f(sc); sc.alignCursor(); return nil })
}

// Tab moves to the next input field.
func (s *Session) Tab() error { return s.cursor((*screen).tab) }

// BackTab moves to the start of this or the previous input field.
func (s *Session) BackTab() error { return s.cursor((*screen).backTab) }

// Home moves to the first input field.
func (s *Session) Home() error { return s.cursor((*screen).home) }

// Up moves the cursor up, wrapping.
func (s *Session) Up() error { return s.cursor(func(sc *screen) { sc.move(-sc.cols) }) }

// Down moves the cursor down, wrapping.
func (s *Session) Down() error { return s.cursor(func(sc *screen) { sc.move(sc.cols) }) }

// Left moves the cursor left, wrapping.
func (s *Session) Left() error { return s.cursor(func(sc *screen) { sc.move(-1) }) }

// Right moves the cursor right, wrapping.
func (s *Session) Right() error { return s.cursor(func(sc *screen) { sc.move(1) }) }

// SetCursor moves to a zero-based row and column.
func (s *Session) SetCursor(row, col int) error {
	return s.do(func(sc *screen) error { return sc.setCursor(row, col) })
}

// Reset unlocks the keyboard and leaves insert mode.
func (s *Session) Reset() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.keys, s.keyBytes = nil, 0
	s.screen.lock, s.screen.insert = Unlocked, false
	s.mu.Unlock()
	s.changed()
	return nil
}

// Insert toggles insert mode.
func (s *Session) Insert() error { return s.cursor(func(sc *screen) { sc.insert = !sc.insert }) }

// Newline moves to the first input position of a following line.
func (s *Session) Newline() error { return s.cursor((*screen).newline) }

func (s *Session) attention(aid byte) error {
	return s.key(func(sc *screen) ([]byte, error) {
		return sc.attention(aid)
	}, 1)
}

// Enter sends the Enter key.
func (s *Session) Enter() error { return s.attention(aidEnter) }

// Clear erases the screen and tells the host.
func (s *Session) Clear() error { return s.attention(aidClear) }

// PF sends program function key 1 to 24.
func (s *Session) PF(n int) error {
	if n < 1 || n > len(pfAIDs) {
		return ErrRange
	}
	return s.attention(pfAIDs[n-1])
}

// PA sends program attention key 1 to 3.
func (s *Session) PA(n int) error {
	if n < 1 || n > 3 {
		return ErrRange
	}
	return s.attention([3]byte{0x6c, 0x6e, 0x6b}[n-1])
}

// Dup inserts a duplicate marker and moves to the next input field.
func (s *Session) Dup() error { return s.do(func(sc *screen) error { return sc.special(0x1c, true) }) }

// FieldMark inserts a field-mark character and advances the cursor.
func (s *Session) FieldMark() error { return s.do(func(sc *screen) error { return sc.special(0x1e, false) }) }

// CursorSelect selects the light-pen field at the cursor.
func (s *Session) CursorSelect() error { return s.key((*screen).cursorSelect, 1) }

// Attn sends an attention signal to the host. It works while the keyboard is
// locked, to interrupt the host and (typically) restore the keyboard.
func (s *Session) Attn() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.tn5250e {
		s.mu.Unlock()
		return s.raw(tnIAC, tnIP)
	}
	s.mu.Unlock()
	return s.raw(tnIAC, tnBRK)
}
