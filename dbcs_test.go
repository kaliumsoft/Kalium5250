package kalium5250

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

func newDBCS(t testing.TB, data []byte) *terminal {
	t.Helper()
	term := &terminal{screen: newScreen(charmap.CodePage037), device: "5555C01"}
	term.page = page939()
	if _, err := term.apply(opPutGet, data); err != nil {
		t.Fatal(err)
	}
	return term
}

// code returns the host bytes of r in CCSID 939.
func code(r rune) []byte {
	c, ok := page939().encode[r]
	if !ok {
		panic(string(r))
	}
	if c > 0xff {
		return []byte{byte(c >> 8), byte(c)}
	}
	return []byte{byte(c)}
}

// field at row 2 col 6, with an ideographic control word unless fcw is 0.
func dfield(fcw, length int) []byte {
	control := []byte{}
	if fcw >= 0 {
		control = []byte{0x82, byte(fcw)}
	}
	return wtd(orderSBA, 2, 5, orderSF, 0x40, 0, control, 0x20, 0, length)
}

const start = 80 + 5

func TestDBCSDisplay(t *testing.T) {
	term := newDBCS(t, wtd(orderSBA, 1, 2, "A", shiftOut, code('日'), code('本'), shiftIn, "B"))
	sc := term.snapshot()
	if got := strings.TrimRight(strings.Split(sc.DisplayText(), "\n")[0], " "); got != " A 日本 B" {
		t.Fatalf("%q", got)
	}
	if sc.Cells[3].DBCS != DBCSLead || sc.Cells[4].DBCS != DBCSTrail || sc.Cells[3].Rune != '日' {
		t.Fatalf("%+v", sc.Cells[2:8])
	}
	term.cursor = 3
	term.arrow(dirRight)
	if term.cursor != 5 {
		t.Fatal("stopped on a trail cell", term.cursor)
	}
}

func TestDBCSExtendedAttributes(t *testing.T) {
	term := newDBCS(t, wtd(orderSBA, 1, 2, orderWEA, 5, 0x81, code('日'), orderWEA, 5, 0x80, "B"))
	if sc := term.snapshot(); sc.Cells[1].Rune != '日' || sc.Cells[3].DBCS != SingleByte {
		t.Fatalf("%+v", sc.Cells[:5])
	}
}

func TestDBCSFields(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fcw, length int
		typed       string
		err         error
		want        []byte // field contents sent by Enter
	}{
		{"only", 0x00, 8, "日本", nil, cat(shiftOut, code('日'), code('本'), 0x40, 0x40, shiftIn)},
		{"only refuses single", 0x00, 8, "a", ErrDBCS, nil},
		{"only full", 0x00, 4, "日", nil, cat(shiftOut, code('日'), shiftIn)},
		{"graphic", 0x20, 6, "日本", nil, cat(code('日'), code('本'))},
		{"either wide", 0x40, 8, "日", nil, cat(shiftOut, code('日'), 0x40, 0x40, 0x40, 0x40, shiftIn)},
		{"either single", 0x40, 8, "ab", nil, cat("ab")},
		{"either keeps mode", 0x40, 8, "a日", ErrDBCS, cat("a")},
		{"open mixed", 0x80, 12, "a日本b", nil, cat("a", shiftOut, code('日'), code('本'), shiftIn, "b")},
		{"open no room", 0x80, 4, "a日", ErrOverflow, cat("a")},
		{"plain refuses double", -1, 8, "日", ErrDBCS, nil},
	} {
		term := newDBCS(t, dfield(tc.fcw, tc.length))
		term.cursor = start
		if err := term.enterText(tc.typed); err != tc.err {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		term.reset()
		var want []byte
		if tc.want != nil {
			want = cat(orderSBA, 2, 6, tc.want)
		}
		if got := term.fieldData(cmdReadMDT, aidEnter)[3:]; !bytes.Equal(got, want) {
			t.Errorf("%s: got %x want %x", tc.name, got, want)
		}
	}
}

func TestDBCSEditing(t *testing.T) {
	term := newDBCS(t, dfield(0x80, 20))
	field := func() string { return strings.TrimRight(term.snapshot().DisplayText()[start:start+12], " ") }
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	do(term.enterText("日本x"))
	do(term.backspace()) // x
	do(term.backspace()) // 本, over the shift-in
	if got := term.buf[start : start+5]; !bytes.Equal(got, cat(shiftOut, code('日'), shiftIn, 0)) {
		t.Fatalf("%x %q", got, field())
	}
	term.cursor = start + 1
	term.insert = true
	do(term.enterText("本"))
	if got := term.buf[start : start+6]; !bytes.Equal(got, cat(shiftOut, code('本'), code('日'), shiftIn)) {
		t.Fatalf("%x", got)
	}
	term.cursor = start + 1
	do(term.delete())
	do(term.delete()) // the last character takes the shifts with it
	if got := term.buf[start : start+4]; !bytes.Equal(got, cat(0, 0, 0, 0)) {
		t.Fatalf("%x", got)
	}
	do(term.enterText("日本"))
	term.cursor = start + 3
	do(term.eraseEOF())
	if got := term.buf[start : start+6]; !bytes.Equal(got, cat(shiftOut, code('日'), shiftIn, 0, 0)) {
		t.Fatalf("%x", got)
	}
	// Erasing all input keeps the shifts of a double-byte field.
	term = newDBCS(t, dfield(0x00, 8))
	term.eraseInput()
	if term.buf[start] != shiftOut || term.buf[start+7] != shiftIn || term.cursor != start+1 {
		t.Fatalf("%x %d", term.buf[start:start+8], term.cursor)
	}
}

func TestDBCSTables(t *testing.T) {
	for id, c := range ccsids {
		p := c.page()
		if code := p.encode['A']; p.decode(code) != 'A' || code > 0xff {
			t.Error(id, "A")
		}
		if code := p.encode['　']; code != 0x4040 && code <= 0xff {
			t.Error(id, "no double-byte space")
		}
	}
}

func TestDBCSSession(t *testing.T) {
	client, host := net.Pipe()
	got := make(chan []byte, 2)
	go func() {
		h := []byte{tnIAC, tnDO, optTType, tnIAC, tnSB, optTType, ttypeSEND, tnIAC, tnSE}
		host.Write(h)
		b := make([]byte, 256)
		n, _ := io.ReadAtLeast(host, b, 3+4+len("IBM-5555-C01")+2)
		got <- append([]byte(nil), b[:n]...)
		host.Write([]byte{tnIAC, tnDO, optNewEnviron, tnIAC, tnSB, optNewEnviron, envSEND, tnIAC, tnSE})
		io.ReadFull(host, b[:3])
		n, _ = host.Read(b)
		got <- append([]byte(nil), b[:n]...)
		host.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	Dial(ctx, Config{Conn: client, CCSID: 5035})
	if b := <-got; !bytes.Contains(b, []byte("IBM-5555-C01")) {
		t.Fatalf("%q", b)
	}
	b := <-got
	for _, want := range []string{"KBDTYPE\x01JPB", "CODEPAGE\x011027", "CHARSET\x011172"} {
		if !bytes.Contains(b, []byte(want)) {
			t.Errorf("%q lacks %q", b, want)
		}
	}
	for _, cfg := range []Config{{CCSID: 1}, {CCSID: 939, Model: 1}, {CCSID: 939, CodePage: charmap.CodePage037}} {
		if _, err := Dial(ctx, cfg); err == nil {
			t.Errorf("%+v accepted", cfg)
		}
	}
}

func TestDBCSPrinting(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(PrinterConfig{Output: &out}, charmap.CodePage037)
	p.page = page939()
	data := cat("A", shiftOut, code('日'), code('本'), shiftIn, "B", 0x15)
	// Split inside a double-byte character.
	if err := p.scs(data[:3]); err != nil {
		t.Fatal(err)
	}
	if err := p.scs(data[3:]); err != nil || out.String() != "A日本B\n" {
		t.Fatalf("%v %q", err, out.String())
	}
}
