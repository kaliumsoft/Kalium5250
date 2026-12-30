package kalium5250

import (
	"bytes"
	"errors"
)

// 5250 commands (SNA codes).
const (
	cmdWTD     = 0xf1 // Write to Display
	cmdRIF     = 0xf4 // Read Input Fields
	cmdClear   = 0xf6 // Clear Unit
	cmdRestore = 0xf3 // Restore
)

// Orders.
const (
	orderSF  = 0x1d // Start Field
	orderSBA = 0x11 // Set Buffer Address
	orderIC  = 0x13 // Insert Cursor
	orderEUA = 0x12 // Erase Unprotected to Address
	orderRA  = 0x3c // Repeat to Address
	orderPT  = 0x05 // Program Tab
)

// AIDs.
const (
	aidNone   = 0x60
	aidEnter  = 0x6c
	aidClear  = 0x7d
	aidSelect = 0x7e
)

var pfAIDs = [24]byte{0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8, 0xf9, 0x7a, 0x7b, 0x7c,
	0xc1, 0xc2, 0xc3, 0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0x4a, 0x4b, 0x4c}

var errData = errors.New("kalium5250: invalid 5250 data stream")

// apply executes one host record and returns the inbound data it asks for, if any.
// Some servers concatenate multiple 5250 commands in one EOR-terminated record,
// so we scan for known command bytes and process each one separately.
// Unknown command bytes are still processed as WTD so their WCC/orders are applied.
func (s *screen) apply(rec []byte) (reply []byte, err error) {
	if len(rec) == 0 {
		return nil, nil
	}
	isCmd := func(b byte) bool {
		return b == cmdWTD || b == cmdClear || b == cmdRIF || b == cmdRestore
	}
	i := 0
	for i < len(rec) {
		cmd := rec[i]
		// Find the end of this command's data (next known command byte or end of record).
		end := i + 1
		for end < len(rec) && !isCmd(rec[end]) {
			end++
		}
		data := rec[i+1 : end]
		switch cmd {
		case cmdWTD:
			if err := s.write(data); err != nil {
				return nil, err
			}
		case cmdClear:
			s.eraseAll()
			if err := s.write(data); err != nil {
				return nil, err
			}
		case cmdRIF:
			return s.readInputFields(), nil
		case cmdRestore:
			s.eraseAll()
		default:
			// Unknown command byte: still process WCC and orders that follow.
			if err := s.write(data); err != nil {
				return nil, err
			}
		}
		i = end
	}
	return nil, nil
}

// write executes the WCC and orders of a Write to Display command.
func (s *screen) write(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	wcc := data[0]
	if wcc&0x01 != 0 {
		s.resetMDT(false)
	}
	err := s.orders(data[1:])
	if wcc&0x02 != 0 {
		s.lock, s.aid = Unlocked, aidNone
	}
	return err
}

// orders processes the order stream of a Write to Display command.
// Truncated or unknown orders are skipped gracefully.
func (s *screen) orders(d []byte) error {
	addr := s.cursor % len(s.buf)
	i := 0
	next := func(n int) []byte {
		if len(d)-i < n {
			return nil
		}
		i += n
		return d[i-n : i]
	}
	address := func() (int, bool) {
		b := next(2)
		if b == nil {
			return 0, false
		}
		p := int(b[0])<<8 | int(b[1])
		return p, p < len(s.buf)
	}
	put := func(c cell) {
		s.buf[addr] = c
		addr = s.inc(addr)
	}
	for i < len(d) {
		b := d[i]
		i++
		switch b {
		case orderSBA:
			p, ok := address()
			if !ok {
				continue // truncated SBA: skip the order
			}
			addr = p
		case orderIC:
			s.cursor = addr
		case orderSF:
			a := next(1)
			if a == nil {
				continue // truncated SF: skip the order
			}
			s.formatted = true
			put(cell{isFA: true, fa: a[0] | faAttribute})
		case orderEUA:
			stop, ok := address()
			if !ok {
				continue // truncated EUA: skip the order
			}
			s.eraseUnprotected(addr, stop)
			addr = stop
		case orderRA:
			stop, ok := address()
			if !ok {
				continue // truncated RA: skip the order
			}
			first := next(1)
			if first == nil {
				continue // truncated RA data: skip the order
			}
			c := cell{ch: first[0]}
			for {
				put(c)
				if addr == stop {
					break
				}
			}
		case orderPT:
			if s.buf[addr].isFA && s.buf[addr].fa&faProtected == 0 {
				addr = s.inc(addr)
				break
			}
			target := 0
			for p := addr; p < len(s.buf); p++ {
				if s.buf[p].isFA && s.buf[p].fa&faProtected == 0 {
					target = s.inc(p)
					break
				}
			}
			addr = target
		default:
			// Unknown order byte: treat as displayable character data.
			put(cell{ch: b})
		}
	}
	return nil
}

// readInputFields builds the inbound data for the current AID.
func (s *screen) readInputFields() []byte {
	out := []byte{s.aid}
	if s.aid == aidClear || s.aid == aidNone {
		return out // short read
	}
	out = append(out, byte(s.cursor>>8), byte(s.cursor))
	for n, p := 0, 0; n < len(s.buf); n, p = n+1, s.inc(p) {
		c := s.buf[p]
		if c.isFA {
			continue
		}
		if c.ch != 0 && c.ch != 0x40 {
			out = append(out, byte(p>>8), byte(p), c.ch)
		}
	}
	return out
}

var _ = bytes.MinRead // reserved
