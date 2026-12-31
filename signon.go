// Automatic sign-on and password substitutes (RFC 4777 section 5).

package kalium5250

import (
	"bytes"
	"crypto/cipher"
	"crypto/des"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// SignOnConfig asks the host to sign on a user without the sign-on display. The
// host must allow it (system value QRMTSIGN). Dial returns a *StartupError when
// the host refuses. A host that does not ask for credentials gets none, and
// shows its sign-on display.
//
// Over TLS the password is sent as it is. Without TLS only a substitute derived
// from it and a seed of the host is sent, never the password.
type SignOnConfig struct {
	User     string
	Password string
	// Program, Menu and Library optionally name the program to call, the initial
	// menu and the current library.
	Program, Menu, Library string
	// PasswordLevel is the host's QPWDLVL system value, 0 to 3. Levels 0 and 1
	// take passwords of up to 10 characters, ignoring case, with a DES
	// substitute; 2 and 3 take up to 128, case sensitive, with SHA-1. The host
	// does not announce it, and a wrong value counts as a bad password, which
	// can disable the user.
	PasswordLevel int
}

// normalize validates c and applies the case rules.
func (c SignOnConfig) normalize() (SignOnConfig, error) {
	for _, v := range []*string{&c.User, &c.Program, &c.Menu, &c.Library} {
		if !validValue(*v) {
			return c, errors.New("kalium5250: invalid sign-on user, program, menu or library")
		}
		*v = strings.ToUpper(*v)
	}
	// Errors must not quote the password.
	bad := errors.New("kalium5250: invalid sign-on password for the password level")
	switch {
	case c.User == "" || c.Password == "":
		return c, errors.New("kalium5250: sign-on needs a user and a password")
	case c.PasswordLevel < 0 || c.PasswordLevel > 3:
		return c, errors.New("kalium5250: unsupported password level")
	case !utf8.ValidString(c.Password):
		return c, bad
	case c.PasswordLevel >= 2:
		if utf8.RuneCountInString(c.Password) > 128 {
			return c, bad
		}
	default:
		c.Password = strings.ToUpper(c.Password)
		if len(c.Password) > 10 || !printable(c.Password) {
			return c, bad
		}
	}
	return c, nil
}

func printable(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) < 0
}

// seed finds the server seed in a NEW-ENVIRON SEND request. asked reports that
// the host wants sign-on values; the seed is nil if it sent none.
func seed(request []byte) (server []byte, asked bool) {
	_, rest, asked := bytes.Cut(request, []byte("IBMRSEED"))
	for i := 0; i < len(rest) && len(server) < 8; i++ {
		if rest[i] == envESC {
			if i++; i == len(rest) {
				break
			}
		} else if rest[i] == envUSERVAR && len(server) == 0 {
			break // An empty seed: the next variable follows.
		}
		server = append(server, rest[i])
	}
	if len(server) != 8 {
		server = nil
	}
	return server, asked
}

// signOnVars appends the sign-on variables once, if the request asks for them.
func (s *Session) signOnVars(out, request []byte) ([]byte, error) {
	server, asked := seed(request)
	if s.signOn == nil || !asked {
		return out, nil
	}
	_, secure := s.conn.(*tls.Conn)
	client := make([]byte, 8)
	rand.Read(client) // never fails
	out, err := s.signOn.variables(out, server, client, secure)
	s.signOn, s.awaitSignOn = nil, true
	return out, err
}

func (c *SignOnConfig) variables(out, server, client []byte, secure bool) ([]byte, error) {
	password := []byte(c.Password)
	if secure {
		client = nil // An empty seed marks a clear-text password.
	} else {
		if server == nil {
			return nil, errors.New("kalium5250: host sent no password seed; signing on without one needs TLS")
		}
		var err error
		if password, err = substitute(c.User, c.Password, c.PasswordLevel, server, client); err != nil {
			return nil, err
		}
	}
	add := func(kind byte, name string, value []byte) {
		out = append(append(append(out, kind), name...), envVALUE)
		for _, b := range value {
			if b <= envUSERVAR {
				out = append(out, envESC)
			}
			out = append(out, b)
		}
	}
	add(envVAR, "USER", []byte(c.User))
	add(envUSERVAR, "IBMRSEED", client)
	add(envUSERVAR, "IBMSUBSPW", password)
	for _, v := range [][2]string{{"IBMPROGRAM", c.Program}, {"IBMIMENU", c.Menu}, {"IBMCURLIB", c.Library}} {
		if v[1] != "" {
			add(envUSERVAR, v[0], []byte(v[1]))
		}
	}
	add(envUSERVAR, "IBMSENDCONFREC", []byte("YES"))
	return out, nil
}

// substitute derives what is sent instead of the password. user is uppercase.
func substitute(user, password string, level int, server, client []byte) ([]byte, error) {
	sequence := []byte{0, 0, 0, 0, 0, 0, 0, 1}
	if level >= 2 {
		id := unicodeBytes(user + strings.Repeat(" ", max(0, 10-len(user))))
		token := sha1.Sum(append(slices.Clone(id), unicodeBytes(password)...))
		sum := sha1.Sum(slices.Concat(token[:], server, client, id, sequence))
		return sum[:], nil
	}
	id, err1 := ebcdic(user)
	pw, err2 := ebcdic(password)
	if err1 != nil || err2 != nil || len(id) > 10 || len(pw) > 10 {
		return nil, errors.New("kalium5250: sign-on user or password not usable with DES")
	}
	// The user as data of the password token, its 9th and 10th byte folded in.
	folded := padded(id, 10)
	if len(id) > 8 {
		for i := range 8 {
			folded[i] ^= folded[8+i/4] << (2 * (i % 4)) & 0xc0
		}
	}
	token := desToken(pw[:min(len(pw), 8)], folded[:8])
	if len(pw) > 8 {
		for i, b := range desToken(pw[8:], folded[:8]) {
			token[i] ^= b
		}
	}
	next := binary.BigEndian.AppendUint64(nil, binary.BigEndian.Uint64(server)+1)
	data := slices.Concat(next, client, padded(id, 16), sequence)
	for i := range 16 {
		data[16+i] ^= next[i%8]
	}
	block, err := des.NewCipher(token)
	if err != nil {
		return nil, err
	}
	cipher.NewCBCEncrypter(block, make([]byte, 8)).CryptBlocks(data, data)
	return data[len(data)-8:], nil
}

// desToken enciphers the user with a key made of up to 8 password bytes.
func desToken(password, user []byte) []byte {
	key := padded(password, 8)
	for i := range key {
		key[i] ^= 0x55
	}
	binary.BigEndian.PutUint64(key, binary.BigEndian.Uint64(key)<<1)
	block, _ := des.NewCipher(key) // the key is 8 bytes
	out := make([]byte, 8)
	block.Encrypt(out, user)
	return out
}

// padded copies b into n bytes, filled with EBCDIC blanks.
func padded(b []byte, n int) []byte {
	out := bytes.Repeat([]byte{0x40}, n)
	copy(out, b)
	return out
}

func ebcdic(s string) ([]byte, error) { return charmap.CodePage037.NewEncoder().Bytes([]byte(s)) }

func unicodeBytes(s string) (out []byte) {
	for _, u := range utf16.Encode([]rune(s)) {
		out = binary.BigEndian.AppendUint16(out, u)
	}
	return out
}
