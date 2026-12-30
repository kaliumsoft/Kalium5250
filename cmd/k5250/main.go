// Command k5250 is a 5250 terminal client for an ANSI terminal. Ctrl+] quits.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
	"golang.org/x/term"
)

const quitKey = "\x1d" // Ctrl+]

const help = `keys: Enter  Tab/Shift+Tab  arrows  Home  Backspace  Del  Ins
  F1-F12, Shift+F1-F12 = F13-F24 (also Esc then 1..9 0 - =)
  PgUp/PgDn roll     Esc Reset        Ctrl+X Field Exit   Ctrl+K Field-
  Ctrl+L Clear       Ctrl+A Attn      Ctrl+O SysReq       Ctrl+U Help
  Ctrl+E Erase EOF   Ctrl+N New line  Ctrl+] quit`

type action = func(*kalium5250.Session) error

var keys = map[string]action{}

func pf(n int) action {
	return func(s *kalium5250.Session) error { return s.PF(n) }
}

func init() {
	type S = kalium5250.Session
	for seq, a := range map[string]action{
		"\r": (*S).Enter, "\n": (*S).Enter, "\t": (*S).Tab, "\x1b[Z": (*S).BackTab,
		"\x7f": (*S).Backspace, "\b": (*S).Backspace, "\x1b": (*S).Reset,
		"\x1b[A": (*S).Up, "\x1b[B": (*S).Down, "\x1b[C": (*S).Right, "\x1b[D": (*S).Left,
		"\x1bOA": (*S).Up, "\x1bOB": (*S).Down, "\x1bOC": (*S).Right, "\x1bOD": (*S).Left,
		"\x1b[H": (*S).Home, "\x1bOH": (*S).Home, "\x1b[1~": (*S).Home,
		"\x1b[2~": (*S).Insert, "\x1b[3~": (*S).Delete,
		"\x1b[5~": (*S).PageUp, "\x1b[6~": (*S).PageDown,
		"\x18": (*S).FieldExit, "\x0b": (*S).FieldMinus, "\x0c": (*S).Clear,
		"\x01": (*S).Attn, "\x0f": (*S).SysReq, "\x15": (*S).Help,
		"\x05": (*S).EraseEOF, "\x0e": (*S).Newline,
	} {
		keys[seq] = a
	}
	for i, r := range "1234567890-=" {
		keys["\x1b"+string(r)] = pf(i + 1)
	}
	for i, c := range "PQRS" {
		keys["\x1bO"+string(c)] = pf(i + 1)
		keys["\x1b[1;2"+string(c)] = pf(i + 13)
	}
	for i, n := range []int{15, 17, 18, 19, 20, 21, 23, 24} {
		keys[fmt.Sprintf("\x1b[%d~", n)] = pf(i + 5)
		keys[fmt.Sprintf("\x1b[%d;2~", n)] = pf(i + 17)
	}
}

// split returns the first key of b: an escape sequence or one character.
func split(b string) (key, rest string) {
	n := 1
	switch {
	case b == "":
		return "", ""
	case b[0] == 0x1b && len(b) > 2 && (b[1] == '[' || b[1] == 'O'):
		n = 2
		for n < len(b) && (b[n] < '@' || b[n] > '~') {
			n++
		}
		n = min(n+1, len(b))
	case b[0] == 0x1b && len(b) > 1 && strings.IndexByte("1234567890-=", b[1]) >= 0:
		n = 2
	default:
		_, n = utf8.DecodeRuneInString(b)
	}
	return b[:n], b[n:]
}

// feed performs the keys in b and reports whether to quit.
func feed(s *kalium5250.Session, b string) bool {
	for b != "" {
		var k string
		k, b = split(b)
		if k == quitKey {
			return true
		}
		// Refused keys show in the status line, so errors are not reported here.
		if a := keys[k]; a != nil {
			_ = a(s)
		} else if r, _ := utf8.DecodeRuneInString(k); r >= ' ' && r != utf8.RuneError {
			_ = s.Type(k)
		}
	}
	return false
}

var colors = [...]string{"32", "97", "31", "94", "35", "36", "33"}

func draw(out io.Writer, sc kalium5250.Screen) {
	var b strings.Builder
	b.WriteString("\x1b[?25l\x1b[H")
	last := ""
	for i, c := range sc.Cells {
		if i > 0 && i%sc.Cols == 0 {
			b.WriteString("\x1b[0m\x1b[K\r\n")
			last = ""
		}
		style := "0;" + colors[c.Color]
		if c.Attribute || c.Hidden {
			style = "0"
		} else {
			if c.Underline {
				style += ";4"
			}
			if c.Blink {
				style += ";5"
			}
			if c.Reverse {
				style += ";7"
			}
		}
		if style != last {
			b.WriteString("\x1b[" + style + "m")
			last = style
		}
		b.WriteRune(c.Rune)
	}
	status := fmt.Sprintf(" %-16s %02d/%03d", sc.Lock, sc.Cursor/sc.Cols+1, sc.Cursor%sc.Cols+1)
	if sc.Insert {
		status += "  INS"
	}
	if sc.MessageWaiting {
		status += "  MSG"
	}
	status += "   Ctrl+] quits"
	fmt.Fprintf(&b, "\x1b[0m\x1b[K\r\n\x1b[7m%-*s\x1b[0m\x1b[J", sc.Cols, status)
	fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h", sc.Cursor/sc.Cols+1, sc.Cursor%sc.Cols+1)
	io.WriteString(out, b.String())
}

func run() error {
	model := flag.Int("model", 0, "0 (24x80) or 1 (27x132)")
	device := flag.String("device", "", "virtual device name")
	useTLS := flag.Bool("tls", false, "connect with TLS (certificates are verified)")
	debug := flag.Bool("debug", false, "log negotiation and host records to stderr; redirect it to a file")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: k5250 [flags] host[:port]\n%s\n", help)
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	cfg := kalium5250.Config{Address: flag.Arg(0), Model: *model, DeviceName: *device, Debug: *debug}
	if *useTLS {
		cfg.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if !strings.Contains(cfg.Address, ":") {
		if *useTLS {
			cfg.Address += ":992"
		} else {
			cfg.Address += ":23"
		}
	}
	in := int(os.Stdin.Fd())
	if !term.IsTerminal(in) {
		return errors.New("standard input is not a terminal")
	}

	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	ctx, done := context.WithTimeout(stop, 30*time.Second)
	defer done()
	s, err := kalium5250.Dial(ctx, cfg)
	if err != nil {
		return err
	}
	defer s.Close()

	state, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	// Use the alternate screen so the shell comes back as it was.
	os.Stdout.WriteString("\x1b[?1049h\x1b[2J")
	defer func() {
		os.Stdout.WriteString("\x1b[0m\x1b[?25h\x1b[?1049l")
		term.Restore(in, state)
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || feed(s, string(buf[:n])) {
				s.Close()
				return
			}
		}
	}()

	var alarms uint64
	for {
		select {
		case <-s.Updates():
			sc := s.Snapshot()
			draw(os.Stdout, sc)
			if sc.Alarms != alarms {
				alarms = sc.Alarms
				os.Stdout.WriteString("\a")
			}
		case <-s.Done():
			if err := s.Err(); !errors.Is(err, kalium5250.ErrClosed) {
				return fmt.Errorf("disconnected: %w", err)
			}
			return nil
		case <-stop.Done():
			return nil
		}
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "k5250:", err)
		os.Exit(1)
	}
}
