package kalium5250

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// host is the server side of a synthetic connection.
type host struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func pipe(t *testing.T, script func(*host)) (net.Conn, <-chan struct{}) {
	client, server := net.Pipe()
	server.SetDeadline(time.Now().Add(10 * time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		script(&host{t, server, bufio.NewReader(server)})
	}()
	return client, done
}

func (h *host) send(b ...byte) {
	if _, err := h.c.Write(b); err != nil {
		h.t.Log("host write:", err)
	}
}

func (h *host) expect(want ...byte) {
	got := make([]byte, len(want))
	if _, err := io.ReadFull(h.r, got); err != nil || string(got) != string(want) {
		h.t.Errorf("host got %x, want %x, err %v", got, want, err)
	}
}

// negotiate agrees terminal type, EOR and binary mode.
func (h *host) negotiate(terminalType string) {
	h.send(tnIAC, tnDO, optTType)
	h.expect(tnIAC, tnWILL, optTType)
	h.send(tnIAC, tnSB, optTType, ttypeSEND, tnIAC, tnSE)
	want := append([]byte{tnIAC, tnSB, optTType, ttypeIS}, terminalType...)
	h.expect(append(want, tnIAC, tnSE)...)
	for _, opt := range []byte{optEOR, optBinary} {
		h.send(tnIAC, tnDO, opt)
		h.expect(tnIAC, tnWILL, opt)
		h.send(tnIAC, tnWILL, opt)
		h.expect(tnIAC, tnDO, opt)
	}
}

// emptyRecord is a display record with no commands.
var emptyRecord = []byte{0, 10, 0x12, 0xa0, 0, 0, 4, 0, 0, 0, tnIAC, tnEOR}

var startTLSOffer = []byte{tnIAC, tnDO, optStartTLS}
var startTLSFollows = []byte{tnIAC, tnSB, optStartTLS, tlsFOLLOWS, tnIAC, tnSE}

func TestStartTLS(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	for _, trusted := range []bool{true, false} {
		conn, done := pipe(t, func(h *host) {
			h.send(startTLSOffer...)
			h.expect(append([]byte{tnIAC, tnWILL, optStartTLS}, startTLSFollows...)...)
			h.send(startTLSFollows...)
			c := tls.Server(h.c, server.TLS)
			if err := c.Handshake(); err != nil {
				if trusted {
					t.Error(err)
				}
				return
			}
			h.c, h.r = c, bufio.NewReader(c)
			h.negotiate("IBM-3179-2")
			h.send(emptyRecord...)
			io.Copy(io.Discard, h.r)
		})
		cfg := &tls.Config{ServerName: "example.com"}
		if trusted {
			cfg.RootCAs = roots
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s, err := Dial(ctx, Config{Conn: conn, TLS: cfg, StartTLS: true})
		cancel()
		if trusted {
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
		} else {
			var cert *tls.CertificateVerificationError
			if !errors.As(err, &cert) {
				t.Fatal("certificate not verified:", err)
			}
		}
		<-done
	}
}

func TestStartTLSNoDowngrade(t *testing.T) {
	record := append([]byte{tnIAC, tnWILL, optBinary}, emptyRecord...)
	for name, c := range map[string]struct {
		send []byte
		want string
	}{
		"refused":     {[]byte{tnIAC, tnDONT, optStartTLS}, "refused required STARTTLS"},
		"not offered": {[]byte{tnIAC, tnSB, optTType, ttypeSEND, tnIAC, tnSE}, "did not offer"},
		"record":      {record, "did not offer"},
		"unasked":     {startTLSFollows, "unexpected STARTTLS"},
		// Plaintext pipelined behind FOLLOWS must not survive the upgrade.
		"injected": {append(append(append([]byte{}, startTLSOffer...), startTLSFollows...), record...), "unencrypted data"},
	} {
		conn, done := pipe(t, func(h *host) {
			go io.Copy(io.Discard, h.r)
			h.send(c.send...)
			time.Sleep(200 * time.Millisecond)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s, err := Dial(ctx, Config{Conn: conn, StartTLS: true})
		cancel()
		if s != nil || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		<-done
	}
}
