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
