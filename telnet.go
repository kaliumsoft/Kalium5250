package kalium5250

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"golang.org/x/text/encoding/charmap"
)

// Telnet commands and options.
const (
	tnEOR, tnSE, tnSB                   = 239, 240, 250
	tnWILL, tnWONT, tnDO, tnDONT, tnIAC = 251, 252, 253, 254, 255
	optBinary, optSGA, optTType, optEOR = 0, 3, 24, 25
	optNewEnviron                       = 39
	ttypeIS, ttypeSEND                  = 0, 1
	envIS, envSEND                      = 0, 1
	envVALUE, envUSERVAR                = 1, 3
)

// Record header flags.
const (
	flagAttention     = 0x4000
	flagSystemRequest = 0x0400
)

// Limits on what an untrusted host can make us buffer.
const (
	maxRecord = 128 << 10
	maxSub    = 1 << 10
)

const writeTimeout = 30 * time.Second

// codePages is the CODEPAGE and CHARSET announced for each code page.
var codePages = map[*charmap.Charmap][2]string{
	charmap.CodePage037:  {"37", "697"},
	charmap.CodePage1047: {"1047", "697"},
	charmap.CodePage1140: {"1140", "695"},
}

var errTooLong = errors.New("kalium5250: host data exceeds size limit")

// read is the reader goroutine.
func (s *Session) read() error {
	var rec []byte
	data := func(b byte) error {
		// Text sent before BINARY is agreed is NVT chatter.
		if !s.them[optBinary] {
			return nil
		}
		if len(rec) >= maxRecord {
			return errTooLong
		}
		rec = append(rec, b)
		return nil
	}
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			return err
		}
		if b != tnIAC {
			if err := data(b); err != nil {
				return err
			}
			continue
		}
		cmd, err := s.br.ReadByte()
		if err != nil {
			return err
		}
		switch cmd {
		case tnIAC:
			err = data(tnIAC)
		case tnEOR:
			err = s.record(rec)
			rec = rec[:0]
		case tnSB:
			var sub []byte
			if sub, err = s.subnegotiation(); err == nil {
				err = s.sub(sub)
			}
		case tnDO, tnDONT, tnWILL, tnWONT:
			var opt byte
			if opt, err = s.br.ReadByte(); err == nil {
				err = s.option(cmd, opt)
			}
		}
		if err != nil {
			return err
		}
	}
}

func (s *Session) subnegotiation() ([]byte, error) {
	var sub []byte
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == tnIAC {
			if b, err = s.br.ReadByte(); err != nil {
				return nil, err
			}
			if b == tnSE {
				return sub, nil
			}
		}
		if len(sub) >= maxSub {
			return nil, errTooLong
		}
		sub = append(sub, b)
	}
}

// option answers only state changes, so negotiation cannot loop.
func (s *Session) option(cmd, opt byte) error {
	if s.debug {
		log.Printf("kalium5250: telnet command %d option %d", cmd, opt)
	}
	supported := opt == optBinary || opt == optEOR || opt == optSGA
	switch cmd {
	case tnDO:
		if !supported && opt != optTType && opt != optNewEnviron {
			return s.raw(tnIAC, tnWONT, opt)
		}
		if !s.us[opt] {
			s.us[opt] = true
			return s.raw(tnIAC, tnWILL, opt)
		}
	case tnDONT:
		if s.us[opt] {
			s.us[opt] = false
			return s.raw(tnIAC, tnWONT, opt)
		}
	case tnWILL:
		if !supported {
			return s.raw(tnIAC, tnDONT, opt)
		}
		if !s.them[opt] {
			s.them[opt] = true
			return s.raw(tnIAC, tnDO, opt)
		}
	case tnWONT:
		if s.them[opt] {
			s.them[opt] = false
			return s.raw(tnIAC, tnDONT, opt)
		}
	}
	return nil
}

func (s *Session) sendSub(b []byte) error {
	out := append([]byte{tnIAC, tnSB}, bytes.ReplaceAll(b, []byte{tnIAC}, []byte{tnIAC, tnIAC})...)
	return s.raw(append(out, tnIAC, tnSE)...)
}

func (s *Session) sub(b []byte) error {
	if len(b) < 2 {
		return nil
	}
	switch {
	case b[0] == optTType && b[1] == ttypeSEND && s.us[optTType]:
		return s.sendSub(append([]byte{optTType, ttypeIS}, s.terminalType...))
	case b[0] == optNewEnviron && b[1] == envSEND && s.us[optNewEnviron]:
		// RFC 4777: DEVNAME asks for a specific virtual device.
		out := []byte{optNewEnviron, envIS}
		if s.device != "" {
			out = append(out, envUSERVAR)
			out = append(out, "DEVNAME"...)
			out = append(out, envVALUE)
			out = append(out, s.device...)
		}
		if id, ok := codePages[s.term.cp]; ok {
			// Without these the host assumes its own code page, and
			// characters such as ! and @ in passwords arrive changed.
			// RFC 4777 ties CODEPAGE and CHARSET to a KBDTYPE.
			for _, v := range [][2]string{{"KBDTYPE", "USB"}, {"CODEPAGE", id[0]}, {"CHARSET", id[1]}} {
				out = append(out, envUSERVAR)
				out = append(out, v[0]...)
				out = append(out, envVALUE)
				out = append(out, v[1]...)
			}
		}
		return s.sendSub(out)
	}
	return nil
}

// record handles one EOR-terminated record: a GDS header and data stream.
func (s *Session) record(rec []byte) error {
	if len(rec) == 0 {
		return nil
	}
	if s.debug {
		log.Printf("kalium5250: record %x", rec)
	}
	if len(rec) < 10 || binary.BigEndian.Uint16(rec[2:]) != 0x12a0 || rec[6] < 4 || 6+int(rec[6]) > len(rec) {
		return fmt.Errorf("%w: bad record header", errData)
	}
	s.mu.Lock()
	replies, err := s.term.apply(rec[9], rec[6+int(rec[6]):])
	s.mu.Unlock()
	if err != nil {
		return err
	}
	for _, r := range replies {
		if err := s.send(0, r.opcode, r.data); err != nil {
			return err
		}
	}
	s.readyOnce.Do(func() { close(s.ready) })
	s.changed()
	return nil
}

// send writes one record with its GDS header.
func (s *Session) send(flags uint16, opcode byte, data []byte) error {
	rec := binary.BigEndian.AppendUint16(nil, uint16(10+len(data)))
	rec = append(rec, 0x12, 0xa0, 0, 0, 4, byte(flags>>8), byte(flags), opcode)
	rec = append(rec, data...)
	rec = bytes.ReplaceAll(rec, []byte{tnIAC}, []byte{tnIAC, tnIAC})
	return s.raw(append(rec, tnIAC, tnEOR)...)
}

func (s *Session) raw(b ...byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if err := s.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	_, err := s.conn.Write(b)
	if errors.Is(err, io.ErrClosedPipe) {
		return ErrClosed
	}
	return err
}
