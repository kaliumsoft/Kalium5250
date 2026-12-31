package kalium5250

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// autoForm has two auto-enter fields of 3 and a plain one of 2.
var autoForm = cat(esc, cmdClearUnit, esc, cmdWTD, 0, 0x08,
	orderSBA, 2, 1, orderSF, 0x40, 0x80, 0x24, 0, 3,
	orderSBA, 3, 1, orderSF, 0x40, 0x80, 0x24, 0, 3,
	orderSBA, 4, 1, orderSF, 0x40, 0x00, 0x24, 0, 2,
	esc, cmdReadMDT, 0, 0)

func TestPaste(t *testing.T) {
	term := newTerm(t, autoForm)
	n, err := term.paste("abcdefgh")
	if n != 8 || err != nil || term.lock != Unlocked {
		t.Fatal(n, err, term.lock)
	}
	for row, want := range []string{"abc", "def", "gh"} {
		if got := strings.TrimSpace(strings.Split(term.snapshot().Text(), "\n")[row+1]); got != want {
			t.Errorf("field %d: %q, want %q", row, got, want)
		}
	}
	// Text left over after the last field does not wrap around.
	term = newTerm(t, autoForm)
	if n, err = term.paste("abcdefghij"); n != 8 || err != ErrProtected || term.lock != Unlocked {
		t.Fatal(n, err, term.lock)
	}
	// Type still sends Enter at the end of an auto-enter field.
	term = newTerm(t, autoForm)
	if err := term.enterText("abcd"); err != nil || !term.autoEnter {
		t.Fatal(err, term.autoEnter)
	}
	// Starting on a later field never goes back to an earlier one.
	term = newTerm(t, autoForm)
	term.cursor = term.inputFields()[2].start
	if n, err = term.paste("xyz"); n != 2 || err != ErrProtected {
		t.Fatal(n, err)
	}
}

func TestWords(t *testing.T) {
	term := newTerm(t, cat(esc, cmdClearUnit, esc, cmdWTD, 0, 0x08,
		orderSBA, 1, 3, "one two", orderSBA, 3, 1, "three", esc, cmdReadMDT, 0, 0))
	term.cursor = 0
	for _, want := range []int{2, 6, 160, 2} {
		if term.word(1); term.cursor != want {
			t.Fatalf("next: %d, want %d", term.cursor, want)
		}
	}
	term.cursor = 7
	for _, want := range []int{6, 2, 160} {
		if term.word(-1); term.cursor != want {
			t.Fatalf("previous: %d, want %d", term.cursor, want)
		}
	}
}

func TestRollKeys(t *testing.T) {
	for _, c := range []struct {
		send func(*Session) error
		aid  byte
	}{{(*Session).RollLeft, 0xd9}, {(*Session).RollRight, 0xda}} {
		client, host := net.Pipe()
		s := &Session{conn: client, updates: make(chan struct{}, 1), term: *newTerm(t, form)}
		go func() {
			defer client.Close()
			if err := c.send(s); err != nil {
				t.Error(err)
			}
		}()
		got, err := io.ReadAll(host)
		if err != nil || len(got) < 13 || got[12] != c.aid {
			t.Errorf("sent %x, want AID %x (%v)", got, c.aid, err)
		}
	}
}

func TestSingleBytePages(t *testing.T) {
	for ccsid, page := range singleBytePages {
		cp := page()
		if _, ok := announced(cp); !ok {
			t.Errorf("%d: not announced", ccsid)
		}
		// Invariant characters, which the Query reply and sign-on rely on.
		for _, r := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 .,-+" {
			b, ok := cp.EncodeRune(r)
			if want, _ := charmap.CodePage037.EncodeRune(r); !ok || b != want || cp.DecodeByte(b) != r {
				t.Errorf("%d: %q is %#x", ccsid, r, b)
			}
		}
	}
	for _, c := range []struct {
		ccsid int
		b     byte
		r     rune
	}{{273, 0xb5, '@'}, {285, 0x5b, '£'}, {424, 0x41, 'א'}, {870, 0xb1, 'Ą'}, {875, 0x41, 'Α'},
		{1025, 0xb9, 'А'}, {1141, 0x9f, '€'}, {1148, 0x9f, '€'}, {500, 0x4a, '['}} {
		p := singleBytePages[c.ccsid]()
		if b, ok := p.EncodeRune(c.r); p.DecodeByte(c.b) != c.r || !ok || b != c.b {
			t.Errorf("%d: %#x is %q, %q encodes as %#x", c.ccsid, c.b, p.DecodeByte(c.b), c.r, b)
		}
	}
}

func TestCCSIDAnnouncement(t *testing.T) {
	client, host := net.Pipe()
	sent := make(chan []byte, 1)
	go func() {
		host.Write([]byte{tnIAC, tnDO, optNewEnviron})
		io.ReadFull(host, make([]byte, 3))
		host.Write([]byte{tnIAC, tnSB, optNewEnviron, envSEND, tnIAC, tnSE})
		b := make([]byte, 200)
		n, _ := host.Read(b)
		sent <- b[:n]
		host.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	Dial(ctx, Config{Conn: client, CCSID: 1141})
	if got := <-sent; !strings.Contains(string(got), "KBDTYPE\x01AGB\x03CODEPAGE\x011141\x03CHARSET\x01695") {
		t.Errorf("sent %q", got)
	}
}

// The examples of RFC 4777 sections 5, 5.1 and 5.2.
func TestPasswordSubstitute(t *testing.T) {
	for _, c := range []struct {
		user, password       string
		level                int
		server, client, want string
	}{
		{"DUMMYUSR", "DUMMYPW", 0, "7d3e488f18080404", "4e4142334e414233", "dfb0402f22aba3ba"},
		{"USER123", "ABCDEFG", 0, "7d4c2319f28004b2", "08bef662d851f4b1", "5a58bd50e4dd9b5f"},
		{"USER123", "AbCdEfGh123?+", 2, "3e3a71c78795e5f5", "b1c806d5d377d994",
			"e7fab5f034beda42e91f439dd07532a24140e3dd"},
	} {
		got, err := substitute(c.user, c.password, c.level, unhex(c.server), unhex(c.client))
		if err != nil || hex.EncodeToString(got) != c.want {
			t.Errorf("%s: %x, %v, want %s", c.user, got, err, c.want)
		}
	}
	// No vector covers 9 and 10 characters: only that both halves count.
	a, _ := substitute("USER123456", "ABCDEFGHIJ", 0, make([]byte, 8), make([]byte, 8))
	b, _ := substitute("USER123456", "ABCDEFGHIK", 0, make([]byte, 8), make([]byte, 8))
	if len(a) != 8 || bytes.Equal(a, b) {
		t.Errorf("long password: %x %x", a, b)
	}
}

// The NEW-ENVIRON request and replies of RFC 4777 section 5.
func TestSignOnVariables(t *testing.T) {
	request := unhex("0349424d52534545447d3e488f180804040349424d5355425350570300")
	server, asked := seed(request)
	if !asked || hex.EncodeToString(server) != "7d3e488f18080404" {
		t.Fatalf("seed %x %v", server, asked)
	}
	if got, asked := seed([]byte("\x03IBMRSEED\x03IBMSUBSPW")); got != nil || !asked {
		t.Fatal("empty seed", got, asked)
	}
	if got, _ := seed([]byte("\x03IBMRSEED\x02\x00\x02\x01\x02\x02\x02\x03abcd")); string(got) != "\x00\x01\x02\x03abcd" {
		t.Fatalf("escaped seed %x", got)
	}
	cfg, err := SignOnConfig{User: "dummyusr", Password: "dummypw", Menu: "main"}.normalize()
	if err != nil {
		t.Fatal(err)
	}
	const tail = "\x03IBMIMENU\x01MAIN\x03IBMSENDCONFREC\x01YES"
	got, err := cfg.variables(nil, server, []byte("NAB3NAB3"), false)
	want := "\x00USER\x01DUMMYUSR\x03IBMRSEED\x01NAB3NAB3\x03IBMSUBSPW\x01\xdf\xb0\x40\x2f\x22\xab\xa3\xba" + tail
	if err != nil || string(got) != want {
		t.Errorf("encrypted: %q, %v", got, err)
	}
	got, err = cfg.variables(nil, server, []byte("NAB3NAB3"), true)
	if err != nil || string(got) != "\x00USER\x01DUMMYUSR\x03IBMRSEED\x01\x03IBMSUBSPW\x01DUMMYPW"+tail {
		t.Errorf("TLS: %q, %v", got, err)
	}
	// Without TLS and without a seed, nothing is sent.
	if got, err = cfg.variables(nil, nil, []byte("NAB3NAB3"), false); err == nil || got != nil {
		t.Errorf("no seed: %q, %v", got, err)
	}
}

func TestSignOnConfig(t *testing.T) {
	for _, c := range []SignOnConfig{
		{User: "u"}, {Password: "p"}, {User: "u", Password: "elevenchars"},
		{User: "u", Password: "secret", PasswordLevel: 4}, {User: "u u", Password: "secret"},
		{User: "u", Password: "secrét"}, {User: "u", Password: strings.Repeat("x", 129), PasswordLevel: 2},
	} {
		_, err := c.normalize()
		if err == nil || c.Password != "" && c.Password != "p" && strings.Contains(err.Error(), c.Password) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for _, cfg := range []Config{
		{SignOn: &SignOnConfig{}}, {KeepAlive: -1},
		{SignOn: &SignOnConfig{User: "u", Password: "p"}, Printer: &PrinterConfig{Output: io.Discard}},
	} {
		client, _ := net.Pipe()
		cfg.Conn = client
		if _, err := Dial(context.Background(), cfg); err == nil {
			t.Errorf("%+v: accepted", cfg)
		}
	}
}

// signOnHost asks for sign-on, answers with code and returns what it was sent.
func signOnHost(t *testing.T, code string) (sent []byte, err error) {
	client, host := net.Pipe()
	got := make(chan []byte, 1)
	go func() {
		defer host.Close()
		read := func() []byte {
			b := make([]byte, 512)
			n, _ := host.Read(b)
			return b[:n]
		}
		write := func(parts ...any) { host.Write(cat(parts...)) }
		write(tnIAC, tnDO, optNewEnviron)
		read()
		write(tnIAC, tnSB, optNewEnviron, envSEND, envUSERVAR, []byte("IBMRSEED12345678"), tnIAC, tnSE)
		got <- read()
		write(tnIAC, tnWILL, optBinary)
		read()
		response := cat(0, 0x49, 0x12, 0xa0, 0x90, 0, 5, 0x60, 6, 0, 0x20, 0xc0, 0, 0x3d, 0, 0,
			[]byte{}, code, "TARGET  ", "DEV1      ")
		write(response, tnIAC, tnEOR)
		write(0, 10+len(form), 0x12, 0xa0, 0, 0, 4, 0, 0, opPutGet, form, tnIAC, tnEOR)
		io.Copy(io.Discard, host)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Dial(ctx, Config{Conn: client, SignOn: &SignOnConfig{User: "user", Password: "secret"}})
	if err == nil {
		if !strings.Contains(s.Snapshot().Text(), "Sign On") {
			t.Error("screen not applied")
		}
		s.Close()
	}
	return <-got, err
}

func TestSignOnSession(t *testing.T) {
	sent, err := signOnHost(t, "I902")
	if err != nil || !bytes.Contains(sent, []byte("\x00USER\x01USER")) || bytes.Contains(sent, []byte("SECRET")) {
		t.Fatalf("sent %q, err %v", sent, err)
	}
	for _, code := range []string{"0004", "I906", "8936"} {
		_, err := signOnHost(t, code)
		var refused *StartupError
		if !errors.As(err, &refused) || refused.Code != code || refused.System != "TARGET" {
			t.Errorf("%s: %v", code, err)
		}
	}
}

// A TLS connection is what lets the password go as it is.
func TestSignOnOverTLS(t *testing.T) {
	client, _ := net.Pipe()
	for _, c := range []struct {
		conn  net.Conn
		clear bool
	}{{client, false}, {tls.Client(client, &tls.Config{}), true}} {
		s := &Session{conn: c.conn, signOn: &SignOnConfig{User: "U", Password: "SECRET"}}
		out, err := s.signOnVars(nil, []byte("\x03IBMRSEED12345678"))
		if err != nil || bytes.Contains(out, []byte("SECRET")) != c.clear {
			t.Errorf("clear %v: %q, %v", c.clear, out, err)
		}
		if again, _ := s.signOnVars(nil, []byte("\x03IBMRSEED12345678")); again != nil {
			t.Error("sent twice")
		}
	}
}

type failAfter struct {
	net.Conn
	fail chan struct{}
}

func (c failAfter) Write(b []byte) (int, error) {
	select {
	case <-c.fail:
		return 0, errors.New("link down")
	default:
		return c.Conn.Write(b)
	}
}

func TestKeepAlive(t *testing.T) {
	client, host := net.Pipe()
	conn := failAfter{client, make(chan struct{})}
	nop := make(chan []byte, 1)
	go func() {
		host.Write([]byte{tnIAC, tnWILL, optBinary})
		io.ReadFull(host, make([]byte, 3))
		host.Write(cat(0, 10+len(form), 0x12, 0xa0, 0, 0, 4, 0, 0, opPutGet, form, tnIAC, tnEOR))
		b := make([]byte, 2)
		io.ReadFull(host, b)
		close(conn.fail)
		nop <- b
		io.Copy(io.Discard, host)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Dial(ctx, Config{Conn: conn, KeepAlive: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := <-nop; !bytes.Equal(got, []byte{tnIAC, tnNOP}) {
		t.Errorf("sent %x", got)
	}
	select {
	case <-s.Done():
		if !strings.Contains(s.Err().Error(), "keep-alive: link down") {
			t.Error(s.Err())
		}
	case <-ctx.Done():
		t.Fatal("session still up")
	}
}
