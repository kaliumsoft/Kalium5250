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

func ebc(s string) []byte {
	b, err := charmap.CodePage037.NewEncoder().Bytes([]byte(s))
	if err != nil {
		panic(err)
	}
	return b
}

func cat(parts ...any) (out []byte) {
	for _, p := range parts {
		switch v := p.(type) {
		case int:
			out = append(out, byte(v))
		case string:
			out = append(out, ebc(v)...)
		case []byte:
			out = append(out, v...)
		}
	}
	return out
}

// form is a screen with a title, a 5 wide text field and a 4 wide signed field.
var form = cat(esc, cmdClearUnit, esc, cmdWTD, 0, 0x08,
	orderSBA, 1, 2, 0x22, "Sign On",
	orderSBA, 6, 10, orderSF, 0x40, 0x20, 0x24, 0, 5,
	orderSBA, 7, 10, orderSF, 0x47, 0x00, 0x24, 0, 4,
	esc, cmdReadMDT, 0, 0)

func newTerm(t *testing.T, data []byte) *terminal {
	t.Helper()
	term := &terminal{screen: newScreen(charmap.CodePage037), device: "3179002"}
	if _, err := term.apply(opPutGet, data); err != nil {
		t.Fatal(err)
	}
	return term
}

func TestWriteAndRead(t *testing.T) {
	term := newTerm(t, form)
	sc := term.snapshot()
	if !strings.Contains(sc.Text(), "Sign On") || sc.Lock != Unlocked || sc.Cursor != 5*80+10 {
		t.Fatalf("lock=%v cursor=%d\n%s", sc.Lock, sc.Cursor, sc.Text())
	}
	if err := term.enterText("ab"); err != nil { // monocase field
		t.Fatal(err)
	}
	term.tab()
	if err := term.enterText("x"); err != ErrNumeric {
		t.Fatalf("got %v", err)
	}
	term.reset()
	if err := term.enterText("12"); err != nil {
		t.Fatal(err)
	}
	if err := term.fieldExit(true); err != nil {
		t.Fatal(err)
	}
	got := term.fieldData(cmdReadMDT, aidEnter)
	want := cat(6, 11, aidEnter, orderSBA, 6, 11, "AB", orderSBA, 7, 11, 0x40, 0xf1, 0xd2)
	if !bytes.Equal(got, want) {
		t.Fatalf("got  %x\nwant %x", got, want)
	}
}

func TestErrorLineAndSaveRestore(t *testing.T) {
	term := newTerm(t, form)
	replies, err := term.apply(2, []byte{esc, cmdSaveScreen})
	if err != nil || len(replies) != 1 {
		t.Fatal(replies, err)
	}
	if _, err := term.apply(3, cat(esc, cmdClearUnit, esc, cmdWriteError, "bad")); err != nil {
		t.Fatal(err)
	}
	if term.lock != LockHost || !strings.HasSuffix(strings.TrimRight(term.snapshot().Text(), " "), "bad") {
		t.Fatal("no error line")
	}
	term.reset()
	if strings.Contains(term.snapshot().Text(), "bad") {
		t.Fatal("error line not restored")
	}
	if _, err := term.apply(5, replies[0].data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(term.snapshot().Text(), "Sign On") || len(term.inputFields()) != 2 || term.read != cmdReadMDT {
		t.Fatal("not restored")
	}
}

func TestMalformedHostData(t *testing.T) {
	for _, data := range [][]byte{
		{esc}, {0x99, 0x11}, {esc, cmdWTD}, {esc, cmdWTD, 0, 0, orderSBA, 99, 99},
		{esc, cmdWTD, 0, 0, orderSF, 0x40}, {esc, cmdWSF, 0, 0},
		{esc, cmdWTD, 0, 0, orderWDSF, 0, 0},
	} {
		term := &terminal{screen: newScreen(charmap.CodePage037)}
		if _, err := term.apply(opPutGet, data); err == nil {
			t.Errorf("%x: no error", data)
		}
	}
}

func TestSession(t *testing.T) {
	client, host := net.Pipe()
	got := make(chan []byte, 1)
	go func() {
		rec := cat(0, 10+len(form), 0x12, 0xa0, 0, 0, 4, 0, 0, opPutGet, form, tnIAC, tnEOR)
		host.Write([]byte{tnIAC, tnWILL, optBinary})
		io.ReadFull(host, make([]byte, 3))
		host.Write(rec)
		b := make([]byte, 64)
		n, _ := host.Read(b)
		got <- b[:n]
		host.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Dial(ctx, Config{Conn: client})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PF(3); err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 13, 0x12, 0xa0, 0, 0, 4, 0, 0, opPutGet, 6, 11, 0x33, tnIAC, tnEOR}
	if b := <-got; !bytes.Equal(b, want) {
		t.Fatalf("got  %x\nwant %x", b, want)
	}
}

func TestQueryReply(t *testing.T) {
	term := newTerm(t, form)
	r, err := term.apply(opPutGet, []byte{esc, cmdWSF, 0, 5, 0xd9, 0x70, 0})
	if err != nil || len(r) != 1 || len(r[0].data) != 3+0x3a {
		t.Fatal(r, err)
	}
}

func TestNumericFields(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ffw1, ffw2 int
		length     int
		typed      string
		exit       string // "", "exit" or "minus"
		want       []byte // field data sent, nil if Enter is refused
	}{
		{"signed keeps sign position free", 0x47, 0, 4, "123", "", cat("123")},
		{"signed minus", 0x47, 0, 4, "12", "minus", cat(0x40, 0xf1, 0xd2)},
		{"numeric only minus", 0x43, 0, 5, "12", "minus", cat(0xf1, 0xd2)},
		{"numeric only zero fill minus", 0x43, 0x05, 4, "12", "minus", cat(0xf0, 0xf0, 0xf1, 0xd2)},
		{"zero fill exited", 0x40, 0x05, 5, "5", "exit", cat("00005")},
		{"zero fill not exited", 0x40, 0x05, 5, "5", "", nil},
		{"zero fill filled up", 0x40, 0x05, 3, "123", "", cat("123")},
	} {
		term := newTerm(t, cat(esc, cmdWTD, 0, 8, orderSF, tc.ffw1, tc.ffw2, 0x20, 0, tc.length, esc, cmdReadMDT, 0, 0))
		if err := term.enterText(tc.typed); err != nil {
			t.Fatal(tc.name, err)
		}
		if tc.exit != "" {
			if err := term.fieldExit(tc.exit == "minus"); err != nil {
				t.Fatal(tc.name, err)
			}
		}
		err := term.checkFields()
		if tc.want == nil {
			// Field Exit at the cursor the refusal leaves must keep the digits.
			term.reset()
			if err != ErrFieldExit || term.fieldExit(false) != nil || term.checkFields() != nil ||
				!bytes.Equal(term.buf[1:6], cat("00005")) {
				t.Errorf("%s: err %v, field %x", tc.name, err, term.buf[1:6])
			}
			continue
		}
		if got := term.fieldData(cmdReadMDT, aidEnter)[6:]; err != nil || !bytes.Equal(got, tc.want) {
			t.Errorf("%s: err %v, got %x want %x", tc.name, err, got, tc.want)
		}
	}
}

func TestSignPositionRefusesTyping(t *testing.T) {
	term := newTerm(t, cat(esc, cmdWTD, 0, 8, orderSF, 0x47, 0, 0x20, 0, 4, esc, cmdReadMDT, 0, 0))
	term.cursor += 3
	if err := term.enterText("1"); err != ErrProtected {
		t.Fatal(err)
	}
}

// TestEditing runs keys against one screen with two 5 wide fields and checks
// what Enter would send.
func TestEditing(t *testing.T) {
	a := func(data string) []byte { return cat(orderSBA, 1, 2, data) }
	b := func(data string) []byte { return cat(orderSBA, 2, 2, data) }
	for _, tc := range []struct {
		name string
		keys func(*screen)
		want []byte
	}{
		{"backspace", func(s *screen) { s.enterText("abc"); s.backspace() }, a("ab")},
		{"delete", func(s *screen) { s.enterText("abc"); s.cursor = 1; s.delete() }, a("bc")},
		{"erase EOF", func(s *screen) { s.enterText("abc"); s.cursor = 2; s.eraseEOF() }, a("a")},
		{"insert", func(s *screen) { s.enterText("bc"); s.cursor = 1; s.insert = true; s.enterText("a") }, a("abc")},
		{"insert into full field", func(s *screen) {
			s.enterText("abcde")
			s.cursor, s.insert = 1, true
			if err := s.enterText("x"); err != ErrOverflow {
				t.Error(err)
			}
		}, a("abcde")},
		{"dup", func(s *screen) { s.dup() }, a("\x1c\x1c\x1c\x1c\x1c")},
		{"erase input", func(s *screen) { s.enterText("abc"); s.eraseInput() }, nil},
		{"back tab", func(s *screen) { s.tab(); s.backTab(); s.enterText("z") }, a("z")},
		{"newline", func(s *screen) { s.newline(); s.enterText("z") }, b("z")},
		{"arrows", func(s *screen) { s.move(s.cols); s.move(1); s.enterText("z") }, cat(orderSBA, 2, 2, 0x40, "z")},
		{"set cursor", func(s *screen) { s.setCursor(1, 1); s.enterText("z") }, b("z")},
	} {
		term := newTerm(t, cat(esc, cmdWTD, 0, 8,
			orderSBA, 1, 1, orderSF, 0x50, 0, 0x20, 0, 5,
			orderSBA, 2, 1, orderSF, 0x40, 0, 0x20, 0, 5,
			esc, cmdReadMDT, 0, 0))
		tc.keys(term.screen)
		if got := term.fieldData(cmdReadMDT, aidEnter)[3:]; !bytes.Equal(got, tc.want) {
			t.Errorf("%s: got %x want %x", tc.name, got, tc.want)
		}
	}
}

func TestAutoEnterOnSingleField(t *testing.T) {
	term := newTerm(t, cat(esc, cmdWTD, 0, 8, orderSF, 0x40, 0x80, 0x20, 0, 3, esc, cmdReadMDT, 0, 0))
	if err := term.enterText("abcd"); err != nil || !term.autoEnter {
		t.Fatal(err, term.autoEnter)
	}
	if got := term.buf[1:4]; !bytes.Equal(got, cat("abc")) { // "d" must not overwrite "a"
		t.Fatalf("field %x", got)
	}
}

func TestRollAndKeyMask(t *testing.T) {
	term := newTerm(t, cat(esc, cmdWTD, 0, 8,
		orderSOH, 7, 0, 0, 0, 24, 0, 0, 0x01, // F1 sends no data
		orderSBA, 2, 1, "up", esc, cmdRoll, 1, 1, 24, esc, cmdReadMDT, 0, 0))
	if !strings.HasPrefix(term.snapshot().Text(), "up") {
		t.Fatal("not rolled")
	}
	if !term.masked(pfAIDs[0]) || term.masked(pfAIDs[1]) {
		t.Fatal("wrong key mask")
	}
}
