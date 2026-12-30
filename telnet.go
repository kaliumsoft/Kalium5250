package kalium5250

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Telnet commands and options.
const (
	tnSE, tnBRK, tnIP, tnAO, tnSB = 240, 243, 244, 245, 250
	tnWILL, tnWONT, tnDO, tnDONT, tnIAC = 251, 252, 253, 254, 255
	tnEOR = 239
	optBinary, optEcho, optSGA, optTType, optEOR, optTN5250E = 0, 1, 3, 24, 25, 42
	ttypeIS, ttypeSEND = 0, 1
)

// TN5250E function codes.
const (
	funcBindImage, funcDataStream, funcResponses, funcSysReq = 0, 1, 2, 4
)

var functions = []byte{funcBindImage, funcResponses, funcSysReq}

// Limits on what an untrusted host can make us buffer.
const (
	maxRecord = 128 << 10
	maxSub    = 1 << 10
)

const writeTimeout = 30 * time.Second

var errTooLong = errors.New("kalium5250: host data exceeds size limit")

// queuedKey is a deferred operator action.
type queuedKey struct {
	apply func(*screen) ([]byte, error)
	bytes int
}

// in5250 reports whether negotiation is complete and records are 5250 traffic.
func (s *Session) in5250() bool {
	if s.us[optTN5250E] {
		return s.functionsDone
	}
	return s.sentTType && s.us[optBinary] && s.them[optBinary] && s.us[optEOR] && s.them[optEOR]
}

// read is the reader goroutine.
func (s *Session) read() error {
	var rec []byte
	data := func(b byte) error {
		if !s.in5250() {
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
			if s.in5250() {
				err = s.record(rec)
			}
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
		if s.in5250() {
			s.markReady()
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
	switch cmd {
	case tnDO:
		switch opt {
		case optBinary, optTType, optEOR, optSGA:
			if s.us[opt] {
				return nil
			}
			s.setUs(opt, true)
			return s.raw(tnIAC, tnWILL, opt)
		case optTN5250E:
			if s.disableTN5250E {
				return s.raw(tnIAC, tnWONT, opt)
			}
			if s.us[opt] {
				return nil
			}
			s.setUs(opt, true)
			return s.raw(tnIAC, tnWILL, opt)
		}
		return s.raw(tnIAC, tnWONT, opt)
	case tnDONT:
		if s.us[opt] {
			s.setUs(opt, false)
			return s.raw(tnIAC, tnWONT, opt)
		}
	case tnWILL:
		if opt == optBinary || opt == optEOR || opt == optEcho || opt == optSGA {
			if s.them[opt] {
				return nil
			}
			s.them[opt] = true
			if opt == optEcho {
				s.mu.Lock()
				s.remoteEcho = true
				s.mu.Unlock()
			}
			return s.raw(tnIAC, tnDO, opt)
		}
		return s.raw(tnIAC, tnDONT, opt)
	case tnWONT:
		if s.them[opt] {
			s.them[opt] = false
			if opt == optEcho {
				s.mu.Lock()
				s.remoteEcho = false
				s.mu.Unlock()
			}
			return s.raw(tnIAC, tnDONT, opt)
		}
	}
	return nil
}

func (s *Session) setUs(opt byte, on bool) {
	s.us[opt] = on
	if opt == optTN5250E {
		s.mu.Lock()
		s.tn5250e = on
		if !on {
			s.responses = false
			s.functionsDone = false
			s.luIndex = 0
			if len(s.luNames) > 0 {
				s.requestedLU = s.luNames[0]
			}
		}
		s.mu.Unlock()
	}
}

func (s *Session) sendSub(parts ...[]byte) error {
	out := []byte{tnIAC, tnSB}
	out = append(out, bytes.ReplaceAll(slices.Concat(parts...), []byte{tnIAC}, []byte{tnIAC, tnIAC})...)
	return s.raw(append(out, tnIAC, tnSE)...)
}

func (s *Session) sub(b []byte) error {
	if len(b) >= 2 && b[0] == optTType && b[1] == ttypeSEND && s.us[optTType] {
		name := s.deviceType(false)
		if s.requestedLU != "" {
			name += "@" + s.requestedLU
		}
		s.sentTType = true
		return s.sendSub([]byte{optTType, ttypeIS}, []byte(name))
	}
	if len(b) < 3 || b[0] != optTN5250E || !s.us[optTN5250E] {
		return nil
	}
	switch {
	case b[1] == 1 && b[2] == 2: // Send Device Type
		s.functionsDone = false
		return s.requestDevice()
	case b[1] == 2 && b[2] == 4: // Device Type IS
		if _, lu, ok := bytes.Cut(b[3:], []byte{1}); ok {
			s.mu.Lock()
			s.lu = printable(lu)
			s.mu.Unlock()
		}
		return s.sendSub([]byte{optTN5250E, 3, 7}, s.supportedFunctions())
	case b[1] == 2 && b[2] == 6: // Reject
		if s.luIndex+1 < len(s.luNames) {
			s.luIndex++
			s.requestedLU = s.luNames[s.luIndex]
			return s.requestDevice()
		}
		return fmt.Errorf("kalium5250: host rejected the device type or LU name")
	case b[1] == 3 && (b[2] == 4 || b[2] == 7): // Functions IS or Request
		var agreed []byte
		for _, f := range s.supportedFunctions() {
			if bytes.IndexByte(b[3:], f) >= 0 {
				agreed = append(agreed, f)
			}
		}
		if b[2] == 7 {
			if len(agreed) != len(b[3:]) {
				return s.sendSub([]byte{optTN5250E, 3, 7}, agreed)
			}
			if err := s.sendSub([]byte{optTN5250E, 3, 4}, agreed); err != nil {
				return err
			}
		}
		s.mu.Lock()
		for _, f := range agreed {
			if f == funcResponses {
				s.responses = true
			}
		}
		s.mu.Unlock()
		s.functionsDone = true
	}
	return nil
}

// printable drops anything but printable ASCII from a host-supplied name.
func printable(b []byte) string {
	out := make([]byte, 0, 32)
	for _, c := range b {
		if c > ' ' && c < 0x7f && len(out) < 32 {
			out = append(out, c)
		}
	}
	return string(out)
}

// record handles one EOR-terminated record from the host.
func (s *Session) record(rec []byte) error {
	var dataType byte
	var seq uint16
	if s.us[optTN5250E] {
		if len(rec) < 4 {
			return nil
		}
		dataType = rec[0]
		seq = binary.BigEndian.Uint16(rec[2:])
		rec = rec[4:]
	}
	var reply []byte
	var err error
	s.wmu.Lock()
	defer s.changed()
	defer s.wmu.Unlock()
	s.mu.Lock()
	responses := s.responses
	switch dataType {
	case 0: // 5250 data stream
		s.mu.Unlock()
		reply, err = s.screen.apply(rec)
		s.mu.Lock()
	case 3: // Bind
		s.mu.Unlock()
		err = s.acceptBind(rec)
		s.mu.Lock()
	}
	if dataType == 0 && err == nil {
		s.responseTime()
	} else {
		s.sentAt = time.Time{}
		s.lastResponse = 0
	}
	s.mu.Unlock()

	if responses && dataType == 0 {
		if err := s.sendDataResponse(seq, err == nil); err != nil {
			return err
		}
	}
	if reply != nil {
		if err := s.sendData([]byte{0, 0, 0}, reply); err != nil {
			return err
		}
	}
	if err == nil {
		return s.drainKeys()
	}
	return nil
}

// sendData sends one record, adding the TN5250E header when negotiated.
func (s *Session) sendData(header, payload []byte) error {
	return s.send(header, payload)
}

// send writes header+payload as a record.
func (s *Session) send(header, payload []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.sendLocked(header, payload)
}

// sendLocked requires wmu, keeping host responses ahead of keyboard input.
func (s *Session) sendLocked(header, payload []byte) error {
	s.mu.Lock()
	e := s.tn5250e
	var n uint16
	if s.responses && len(header) < 4 {
		n = s.seq
		s.seq++
		header = binary.BigEndian.AppendUint16(header, n)
	}
	s.mu.Unlock()
	rec := payload
	if e {
		rec = append(header, payload...)
	}
	out := bytes.ReplaceAll(rec, []byte{tnIAC}, []byte{tnIAC, tnIAC})
	return s.write(append(slices.Clip(out), tnIAC, tnEOR))
}

func (s *Session) sendDataResponse(seq uint16, positive bool) error {
	flag := byte(0)
	if !positive {
		flag = 1
	}
	return s.sendLocked([]byte{3, 0, flag, byte(seq >> 8), byte(seq)}, []byte{0})
}

func (s *Session) raw(b ...byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.write(b)
}

// write requires wmu.
func (s *Session) write(b []byte) error {
	if err := s.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	_, err := s.conn.Write(b)
	return err
}

func (s *Session) markReady() {
	if !s.startTLS || s.secure {
		s.readyOnce.Do(func() { close(s.ready) })
	}
}

// deviceType returns the terminal type string for negotiation.
func (s *Session) deviceType(extended bool) string {
	if s.terminalType != "" {
		return s.terminalType
	}
	return "IBM-5251-11"
}

func (s *Session) requestDevice() error {
	parts := [][]byte{{optTN5250E, 1, 2}, []byte(s.deviceType(true))}
	if s.requestedLU != "" {
		parts = append(parts, []byte{1}, []byte(s.requestedLU))
	}
	return s.sendSub(parts...)
}

func (s *Session) supportedFunctions() []byte {
	return functions
}

func (s *Session) acceptBind(rec []byte) error {
	s.lu = printable(rec)
	return nil
}

// responseTime records the response time for the last AID.
func (s *Session) responseTime() {
	if !s.sentAt.IsZero() {
		s.lastResponse = time.Since(s.sentAt)
	}
	s.sentAt = time.Time{}
}

// drainKeys sends any queued keys to the host.
func (s *Session) drainKeys() error {
	return nil
}
