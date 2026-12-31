package kalium5250

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/kaliumsoft/Kalium5250/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

func startupRecord(code string) []byte {
	body := cat(0x90, 0, 5, 0x60, 0x06, 0, 0x20, 0xc0, 0, 0x3d, 0, 0, code, "TARGET  ", "PRT01     ", make([]byte, 35))
	return cat(0, len(body)+4, 0x12, 0xa0, body)
}

func printRec(flags, op int, data []byte) []byte {
	b := cat(0, 0, 0x12, 0xa0, 1, 1, 0x0a, flags, 0, op, 0, 0, 0, 0, 0, 0, data)
	binary.BigEndian.PutUint16(b, uint16(len(b)))
	return b
}

func (h *host) record(rec []byte) {
	h.send(append(bytes.ReplaceAll(rec, []byte{tnIAC}, []byte{tnIAC, tnIAC}), tnIAC, tnEOR)...)
}

var printComplete = []byte{0, 10, 0x12, 0xa0, 1, 2, 4, 0, 0, 1, tnIAC, tnEOR}

func (h *host) environment(vars string) {
	h.send(tnIAC, tnDO, optNewEnviron)
	h.expect(tnIAC, tnWILL, optNewEnviron)
	h.send(tnIAC, tnSB, optNewEnviron, envSEND, tnIAC, tnSE)
	want := append([]byte{tnIAC, tnSB, optNewEnviron, envIS}, vars...)
	h.expect(append(want, tnIAC, tnSE)...)
}

func TestPrinterSession(t *testing.T) {
	for _, c := range []struct {
		transform, env, want string
		data                 []byte
	}{
		{
			env:  "\x03DEVNAME\x01PRT01\x03IBMFONT\x0111\x03IBMTRANSFORM\x010",
			data: cat(0x34, 0xc4, 1, "HELLO", 0x15, "WORLD"),
			want: "HELLO\nWORLD\n",
		},
		{
			transform: "*HPII",
			env:       "\x03DEVNAME\x01PRT01\x03IBMFONT\x0111\x03IBMTRANSFORM\x011\x03IBMMFRTYPMDL\x01*HPII",
			data:      []byte("\x1bE raw \xff"),
			want:      "\x1bE raw \xff",
		},
	} {
		conn, done := pipe(t, func(h *host) {
			h.environment(c.env)
			h.negotiate("IBM-3812-1")
			h.record(startupRecord("I902"))
			h.record(printRec(0x18, printData, c.data))
			h.expect(printComplete...)
			h.record(printRec(0x08, printData, []byte{0}))
			h.expect(printComplete...)
		})
		var out bytes.Buffer
		jobs := 0
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s, err := Dial(ctx, Config{Conn: conn, DeviceName: "prt01", Printer: &PrinterConfig{
			Output: &out, Font: "11", Transform: c.transform, EndJob: func() error { jobs++; return nil },
		}})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		<-s.Done()
		<-done
		if out.String() != c.want || jobs != 1 || s.PrinterStatus() != (PrinterStatus{1, int64(out.Len())}) {
			t.Errorf("%q, jobs %d, %+v", out.String(), jobs, s.PrinterStatus())
		}
		if !errors.Is(s.Err(), io.EOF) || errors.Is(s.Err(), io.ErrUnexpectedEOF) {
			t.Error(s.Err())
		}
	}
}

func TestPrinterRefused(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		h.negotiate("IBM-3812-1")
		h.record(startupRecord("8902"))
	})
	_, err := Dial(context.Background(), Config{Conn: conn, Printer: &PrinterConfig{Output: io.Discard}})
	var se *StartupError
	if !errors.As(err, &se) || *se != (StartupError{"8902", "TARGET", "PRT01"}) || !strings.Contains(se.Error(), "not available") {
		t.Fatal(err)
	}
	<-done
}

// The example records of RFC 4777 section 10.
func TestStartupRecordFromRFC(t *testing.T) {
	rec := append([]byte{0x00, 0x49, 0x12, 0xa0, 0x90, 0x00, 0x05, 0x60, 0x06, 0x00, 0x20, 0xc0, 0x00, 0x3d, 0x00, 0x00,
		0xc9, 0xf9, 0xf0, 0xf2}, make([]byte, 53)...)
	p := newPrinter(PrinterConfig{}, charmap.CodePage037)
	if err := p.startup(rec[11:]); err != nil || !p.started {
		t.Fatal(err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestPrinterOutputFailure(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		h.negotiate("IBM-3812-1")
		h.record(startupRecord("I902"))
		h.record(printRec(0x18, printData, cat("DATA", 0x15)))
		h.expect(0, 14, 0x12, 0xa0, 1, 2, 8, printError, 0, 1, 8, 0x11, 2, 0, tnIAC, tnEOR)
	})
	s, err := Dial(context.Background(), Config{Conn: conn, Printer: &PrinterConfig{Output: failingWriter{}}})
	if err != nil {
		t.Fatal(err)
	}
	<-s.Done()
	<-done
	if !errors.Is(s.Err(), ErrPrinterOutput) {
		t.Fatal(s.Err())
	}
	if err := s.Attn(); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
}

func TestPrinterInterrupted(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		h.negotiate("IBM-3812-1")
		h.record(startupRecord("I902"))
		h.record(printRec(0x10, printData, cat("HALF")))
		h.expect(printComplete...)
	})
	var out bytes.Buffer
	s, err := Dial(context.Background(), Config{Conn: conn, Printer: &PrinterConfig{Output: &out}})
	if err != nil {
		t.Fatal(err)
	}
	<-s.Done()
	<-done
	if out.String() != "HALF" || !errors.Is(s.Err(), io.ErrUnexpectedEOF) {
		t.Fatalf("%q %v", out.String(), s.Err())
	}
}

func TestSCS(t *testing.T) {
	for _, c := range []struct {
		data []byte
		want string
	}{
		{cat("HELLO", 0x15, "AB", 0x16, "C"), "HELLO\nAC\n"},
		{cat("TEXT", 0x0d, "____"), "TEXT\n"},
		{cat(0x2b, 0xc1, 4, 20, 1, 20, 0x2b, 0xd2, 3, 0x45, 0xff, "X", 0x34, 0xc0, 5, "Y"), "X   Y\n"},
		{cat(0x2b, 0xc1, 5, 20, 1, 20, 9, "X", 0x05, "Y"), "X       Y\n"},
		{cat("A", 0x34, 0xc4, 3, "B", 0x34, 0xc4, 1, "C", 0x0c), "A\n\n B\f  C\f"},
		{cat(0x2b, 0xc2, 2, 2, "1", 0x15, "2", 0x15, "3"), "1\n2\n\f3\n"},
		{cat("A", 0x35, 3, []byte{0x1b, 'E', '!'}, "Z", 0x34, 0x4c, 1, 0x34, 0xc8, 1, "Q"), "A\x1bE!Z\n   Q\n"},
	} {
		for _, chunk := range []int{1, 2, 100} {
			var out bytes.Buffer
			p := newPrinter(PrinterConfig{Output: &out}, charmap.CodePage037)
			for i := 0; i < len(c.data); i += chunk {
				if err := p.print(c.data[i:min(len(c.data), i+chunk)]); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.endJob(); err != nil || out.String() != c.want {
				t.Errorf("chunk %d: got %q, want %q, err %v", chunk, out.String(), c.want, err)
			}
		}
	}
}

type discardConn struct{ net.Conn }

func (discardConn) Write(b []byte) (int, error)      { return len(b), nil }
func (discardConn) SetWriteDeadline(time.Time) error { return nil }

func FuzzPrintRecord(f *testing.F) {
	f.Add(startupRecord("I902"), printRec(0x18, printData, cat(0x2b, 0xc1, 4, 20, 1, 20, "A", 0x05, 0x15)))
	f.Add(startupRecord("8902"), printRec(0x08, printData, []byte{0}))
	f.Add(printRec(0x10, printData, cat(0x2b, 0xc2, 3, 9, 9, 0x34, 0xc4, 255, "A", 0x35, 9)), printRec(0, printClear, nil))
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a) > 4096 || len(b) > 4096 {
			return
		}
		s := &Session{conn: discardConn{}, ready: make(chan struct{}), updates: make(chan struct{}, 1),
			printer: newPrinter(PrinterConfig{Output: io.Discard}, charmap.CodePage037)}
		if len(a)%2 == 0 {
			s.printer.page = codepage.Mixed[935].Page()
		}
		if s.printRecord(a) != nil {
			s.printer.started = true
		}
		if s.printRecord(b) == nil {
			s.printer.endJob()
		}
		s.printer.scs(a)
		s.printer.closePartial()
	})
}
