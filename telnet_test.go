package kalium5250

import (
	"io"
	"net"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func TestEnvironmentAnnouncesCodePage(t *testing.T) {
	for cp, want := range map[*charmap.Charmap]string{
		charmap.CodePage037:  "CODEPAGE\x0137\x03CHARSET\x01697",
		charmap.CodePage1047: "CODEPAGE\x011047\x03CHARSET\x01697",
		charmap.CodePage1140: "CODEPAGE\x011140\x03CHARSET\x01695",
	} {
		client, host := net.Pipe()
		s := &Session{conn: client, term: terminal{screen: newScreen(cp)}}
		s.us[optNewEnviron] = true
		go func() {
			defer client.Close()
			if err := s.sub([]byte{optNewEnviron, envSEND}); err != nil {
				t.Error(err)
			}
		}()
		got, err := io.ReadAll(host)
		if err != nil || !strings.Contains(string(got), "KBDTYPE\x01USB\x03"+want) {
			t.Errorf("%v: sent %q, err %v", cp, got, err)
		}
	}
}
