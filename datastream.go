package kalium5250

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

// Data stream commands, each preceded by ESC.
const (
	esc = 0x04

	cmdSaveScreen      = 0x02
	cmdSavePartial     = 0x03
	cmdWTD             = 0x11
	cmdRestoreScreen   = 0x12
	cmdRestorePartial  = 0x13
	cmdClearUnitAlt    = 0x20
	cmdWriteError      = 0x21
	cmdWriteErrorWin   = 0x22
	cmdRoll            = 0x23
	cmdClearUnit       = 0x40
	cmdReadInput       = 0x42
	cmdClearFormat     = 0x50
	cmdReadMDT         = 0x52
	cmdReadScreen      = 0x62
	cmdReadImmediate   = 0x72
	cmdReadMDTAlt      = 0x82
	cmdReadImmediateAl = 0x83
	cmdWSF             = 0xf3
)

// Write to Display orders.
const (
	orderSOH  = 0x01
	orderRA   = 0x02
	orderEA   = 0x03
	orderTD   = 0x10
	orderSBA  = 0x11
	orderWEA  = 0x12
	orderIC   = 0x13
	orderMC   = 0x14
	orderWDSF = 0x15
	orderSF   = 0x1d
)

// Record opcodes.
const (
	opNone         = 0x00
	opPutGet       = 0x03
	opSaveScreen   = 0x04
	opReadImmed    = 0x06
	opReadScreen   = 0x08
	opCancelInvite = 0x0a
	opMessageOn    = 0x0b
	opMessageOff   = 0x0c
)

var errData = errors.New("kalium5250: invalid 5250 data stream")

// reply is an inbound record owed to the host.
type reply struct {
	opcode byte
	data   []byte
}

// terminal is the host-driven state around the screen.
type terminal struct {
	*screen
	read   byte // outstanding read command, 0 if none
	saved  []saved
	nextID byte
	device string // for the query reply, e.g. "3179002"
}

type saved struct {
	id     byte
	screen screen
	read   byte
}

type reader struct{ b []byte }

func (r *reader) next(n int) ([]byte, error) {
	if n < 0 || n > len(r.b) {
		return nil, errData
	}
	b := r.b[:n]
	r.b = r.b[n:]
	return b, nil
}

func (r *reader) byte() (byte, error) {
	b, err := r.next(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

// address reads a one-based row and column.
func (r *reader) address(s *screen) (int, error) {
	b, err := r.next(2)
	if err != nil {
		return 0, err
	}
	row, col := int(b[0]), int(b[1])
	if row < 1 || row > s.rows || col < 1 || col > s.cols {
		return 0, errData
	}
	return (row-1)*s.cols + col - 1, nil
}

// apply executes the commands of one host record.
func (t *terminal) apply(opcode byte, data []byte) (replies []reply, err error) {
	switch opcode {
	case opMessageOn:
		t.message = true
	case opMessageOff:
		t.message = false
	case opCancelInvite:
		t.read, t.lock = 0, LockSystem
		replies = append(replies, reply{opcode: opCancelInvite})
	}
	r := &reader{data}
	for len(r.b) > 0 {
		h, err := r.next(2)
		if err != nil || h[0] != esc {
			return replies, errData
		}
		switch cmd := h[1]; cmd {
		case cmdClearUnit:
			t.resize(24, 80)
			t.read, t.lock = 0, LockSystem
		case cmdClearUnitAlt:
			if _, err := r.byte(); err != nil {
				return replies, err
			}
			t.resize(27, 132)
			t.read, t.lock = 0, LockSystem
		case cmdClearFormat:
			t.clearFormat()
		case cmdWTD:
			if err := t.writeToDisplay(r); err != nil {
				return replies, err
			}
		case cmdWriteError, cmdWriteErrorWin:
			if cmd == cmdWriteErrorWin {
				if _, err := r.next(2); err != nil {
					return replies, err
				}
			}
			if err := t.writeError(r); err != nil {
				return replies, err
			}
		case cmdRoll:
			p, err := r.next(3)
			if err != nil {
				return replies, err
			}
			t.roll(p[0], int(p[1]), int(p[2]))
		case cmdReadInput, cmdReadMDT, cmdReadMDTAlt:
			cc, err := r.next(2)
			if err != nil {
				return replies, err
			}
			t.clearFields(cc[0])
			t.read = cmd
			if t.lock == LockSystem {
				t.lock = Unlocked
				t.unlockSelections()
			}
			t.writeControl2(cc[1])
		case cmdReadImmediate, cmdReadImmediateAl:
			replies = append(replies, reply{opReadImmed, t.fieldData(cmd, 0)})
		case cmdReadScreen:
			replies = append(replies, reply{opReadScreen, slices.Clone(t.buf)})
		case cmdSaveScreen, cmdSavePartial:
			if cmd == cmdSavePartial {
				if _, err := r.next(5); err != nil {
					return replies, err
				}
			}
			replies = append(replies, t.save())
		case cmdRestoreScreen, cmdRestorePartial:
			id, err := r.byte()
			if err != nil {
				return replies, err
			}
			t.restore(id)
		case cmdWSF:
			q, err := t.structuredField(r)
			if err != nil {
				return replies, err
			}
			replies = append(replies, q...)
		default:
			return replies, fmt.Errorf("%w: command %#02x", errData, cmd)
		}
	}
	return replies, nil
}

func (t *terminal) save() reply {
	// The host echoes this data back to restore, so a restore command and an ID
	// are enough: the screen itself stays here.
	t.nextID++
	sc := *t.screen
	sc.buf, sc.fields, sc.ext = slices.Clone(sc.buf), slices.Clone(sc.fields), slices.Clone(sc.ext)
	sc.cloneGUI()
	t.saved = append(t.saved, saved{t.nextID, sc, t.read})
	if len(t.saved) > 32 {
		t.saved = t.saved[1:]
	}
	return reply{opSaveScreen, []byte{esc, cmdRestoreScreen, t.nextID}}
}

func (t *terminal) restore(id byte) {
	for i := len(t.saved) - 1; i >= 0; i-- {
		if v := t.saved[i]; v.id == id {
			message, alarms := t.message, t.alarms
			*t.screen = v.screen
			t.message, t.alarms, t.read = message, alarms, v.read
			t.saved = t.saved[:i]
			return
		}
	}
}

// structuredField answers the 5250 Query; other structured fields are ignored.
func (t *terminal) structuredField(r *reader) ([]reply, error) {
	l, err := r.next(2)
	if err != nil {
		return nil, err
	}
	b, err := r.next(int(binary.BigEndian.Uint16(l)) - 2)
	if err != nil || len(b) < 2 {
		return nil, errData
	}
	if b[0] != 0xd9 || b[1] != 0x70 {
		return nil, nil
	}
	q := make([]byte, 61)
	copy(q, []byte{0, 0, 0x88, 0, 0x3a, 0xd9, 0x70, 0x80, 0x06, 0x00, 0x01, 0x01, 0x00})
	q[29] = 0x01 // display
	for i, c := range t.device {
		q[30+i], _ = t.cp.EncodeRune(c)
	}
	q[37] = 0x02                              // keyboard
	copy(q[40:], []byte{0, 0x61, 0x50, 0x00}) // serial number
	copy(q[44:], []byte{0xff, 0xff})          // maximum input fields
	copy(q[49:], []byte{0x23, 0x31})          // row/column addressing, color
	if t.page != nil {
		q[52] = 0x40 // ideographic, with extended ideographic attributes
	}
	if t.enhanced {
		q[53] = 0x02 // enhanced user interface level 1
		q[54] = 0x08 // level 3: window footers and title alignment
	}
	return []reply{{opNone, q}}, nil
}

// clearFields applies the first write control character.
func (t *terminal) clearFields(cc1 byte) {
	mode := cc1 >> 5
	if mode < 2 {
		return
	}
	t.lock = LockSystem
	for i := range t.fields {
		f := &t.fields[i]
		null := mode == 5 || mode == 7 || (mode == 4 || mode == 6) && f.modified()
		if null && f.input() {
			t.clearField(f)
		}
		if f.input() && mode != 4 || mode == 3 || mode == 7 {
			f.ffw &^= ffwMDT
			f.unexited = false
		}
	}
	if mode != 4 {
		for i := range t.selections {
			t.selections[i].mdt = false
		}
		for i := range t.bars {
			t.bars[i].mdt = false
		}
	}
}

// writeControl2 applies the second write control character.
func (t *terminal) writeControl2(cc2 byte) {
	if cc2&0x02 != 0 {
		t.message = false
	}
	if cc2&0x01 != 0 {
		t.message = true
	}
	if cc2&0x04 != 0 {
		t.alarms++
	}
	if cc2&0x08 != 0 && t.lock == LockSystem {
		t.lock = Unlocked
		t.unlockSelections()
	}
}

func (t *terminal) writeToDisplay(r *reader) error {
	cc, err := r.next(2)
	if err != nil {
		return err
	}
	t.clearFields(cc[0])
	cursorSet, newFields, err := t.orders(r)
	if err != nil {
		return err
	}
	switch {
	case cursorSet:
	case newFields:
		t.home()
	}
	t.writeControl2(cc[1])
	return nil
}

// orders processes orders and characters up to the next command.
func (t *terminal) orders(r *reader) (cursorSet, newFields bool, err error) {
	s := t.screen
	addr := 0
	put := func(b byte) {
		s.buf[addr] = b
		addr = (addr + 1) % len(s.buf)
	}
	for len(r.b) > 0 && r.b[0] != esc && err == nil {
		b, _ := r.byte()
		switch b {
		case orderSBA:
			addr, err = r.address(s)
		case orderIC, orderMC:
			var p int
			if p, err = r.address(s); err == nil {
				s.cursor, cursorSet = p, true
			}
		case orderRA:
			var stop int
			var c byte
			if stop, err = r.address(s); err != nil {
				break
			}
			if c, err = r.byte(); err != nil {
				break
			}
			for n := 0; n < len(s.buf); n++ {
				done := addr == stop
				put(c)
				if done {
					break
				}
			}
		case orderEA:
			var stop int
			var n byte
			if stop, err = r.address(s); err != nil {
				break
			}
			if n, err = r.byte(); err != nil {
				break
			}
			if _, err = r.next(int(n) - 1); err != nil {
				break
			}
			for i := 0; i < len(s.buf); i++ {
				done := addr == stop
				if s.ext != nil {
					s.ext[addr] = 0
				}
				put(0)
				if done {
					break
				}
			}
		case orderTD:
			var l, data []byte
			if l, err = r.next(2); err != nil {
				break
			}
			if data, err = r.next(int(binary.BigEndian.Uint16(l))); err == nil {
				for _, c := range data {
					put(c)
				}
			}
		case orderWEA:
			var a []byte
			// Only the ideographic attributes of a DBCS session are advertised.
			if a, err = r.next(2); err == nil && s.page != nil && a[0] == 0x05 && (a[1] == 0x80 || a[1] == 0x81) {
				if s.ext == nil {
					s.ext = make([]byte, len(s.buf))
				}
				s.ext[addr] = a[1]
			}
		case orderWDSF:
			var l []byte
			if l, err = r.next(2); err != nil {
				break
			}
			var data []byte
			if data, err = r.next(int(binary.BigEndian.Uint16(l)) - 2); err == nil && s.enhanced {
				var input bool
				input, err = s.structuredOrder(data, addr)
				newFields = newFields || input
			}
		case orderSOH:
			var n byte
			var h []byte
			if n, err = r.byte(); err != nil {
				break
			}
			if h, err = r.next(int(n)); err != nil {
				break
			}
			s.clearFormat()
			if len(h) >= 4 && h[3] >= 1 && int(h[3]) <= s.rows {
				s.errorRow = int(h[3]) - 1
			}
			if len(h) >= 7 {
				copy(s.pfMask[:], h[4:7])
			}
		case orderSF:
			var attr byte
			if addr, attr, err = t.startField(r, addr); err == nil && attr != 0 {
				newFields = true
			}
		default:
			put(b)
		}
	}
	return cursorSet, newFields, err
}

// startField handles SF at addr and returns the address of the field's first
// position. attr is zero for an output field, which has no format table entry.
func (t *terminal) startField(r *reader, addr int) (next int, input byte, err error) {
	s := t.screen
	b, err := r.byte()
	if err != nil {
		return addr, 0, err
	}
	var ffw uint16
	var f field
	if b&0xe0 != 0x20 { // field format word, then field control words
		low, err := r.byte()
		if err != nil {
			return addr, 0, err
		}
		ffw = uint16(b)<<8 | uint16(low)
		for {
			if b, err = r.byte(); err != nil {
				return addr, 0, err
			}
			if b&0xe0 == 0x20 {
				break
			}
			low, err := r.byte()
			if err != nil {
				return addr, 0, err
			}
			t.controlWord(&f, ffw, b, low)
		}
	}
	l, err := r.next(2)
	if err != nil {
		return addr, 0, err
	}
	length := int(binary.BigEndian.Uint16(l))
	s.buf[addr] = b
	start := (addr + 1) % len(s.buf)
	if ffw == 0 {
		return start, 0, nil
	}
	// shortcut: a field that wraps past the last position is truncated there.
	length = min(length, len(s.buf)-start)
	if (f.dbcs == dbcsOnly || f.dbcs == dbcsEither) && length < 4 || f.dbcs == dbcsPure && length < 2 {
		f.dbcs = dbcsNone
	}
	f.start, f.length, f.ffw = start, length, ffw
	s.addField(f)
	if added := s.fieldAt(start); added != nil && added.dbcs == dbcsOnly {
		s.buf[start], s.buf[start+length-1] = shiftOut, shiftIn
	}
	if end := start + length; end < len(s.buf) && s.buf[end] == 0 {
		s.buf[end] = 0x20
	}
	return start, b, nil
}

// Continued field segments.
const (
	contFirst  = 1
	contLast   = 2
	contMiddle = 3
)

// controlWord applies a field control word. The first of each type counts.
func (t *terminal) controlWord(f *field, ffw uint16, high, low byte) {
	switch {
	case high == 0x82 && t.page != nil && ffw&ffwShift == 0 && f.dbcs == dbcsNone:
		switch low >> 5 {
		case 0:
			f.dbcs = dbcsOnly
		case 1:
			f.dbcs = dbcsPure
		case 2:
			f.dbcs = dbcsEither
		case 4, 6:
			f.dbcs = dbcsOpen
		}
	case !t.enhanced:
	case high == 0x86 && low >= contFirst && low <= contMiddle && f.cont == 0:
		f.cont = low
	case high == 0x88 && f.next == 0:
		f.next = low
	case high == 0x89 && isAttr(low) && f.highlight == 0:
		f.highlight = low
	}
}

// writeError shows a host message on the error line until Reset.
func (t *terminal) writeError(r *reader) error {
	s := t.screen
	row := s.errorRow
	if row < 0 {
		row = s.rows - 1
	}
	if s.savedLine == nil {
		s.errorAt = row * s.cols
		s.savedLine = slices.Clone(s.buf[s.errorAt : s.errorAt+s.cols])
	}
	p := s.errorAt
	for len(r.b) > 0 && r.b[0] != esc {
		b, _ := r.byte()
		if b == orderIC {
			c, err := r.address(s)
			if err != nil {
				return err
			}
			s.cursor = c
			continue
		}
		if p < len(s.buf) {
			s.buf[p] = b
			p++
		}
	}
	s.lock = LockHost
	return nil
}

// roll moves the lines top..bottom (one-based) up, or down if ctl bit 0 is set.
func (t *terminal) roll(ctl byte, top, bottom int) {
	s := t.screen
	n := int(ctl & 0x1f)
	if top < 1 || bottom > s.rows || top > bottom || n > bottom-top {
		return
	}
	region := s.buf[(top-1)*s.cols : bottom*s.cols]
	if ctl&0x80 != 0 {
		copy(region[n*s.cols:], region)
	} else {
		copy(region, region[n*s.cols:])
	}
}

// fieldData builds the inbound data for a read command and AID key.
func (t *terminal) fieldData(cmd, aid byte) []byte {
	s := t.screen
	out := []byte{byte(s.cursor/s.cols + 1), byte(s.cursor%s.cols + 1), aid}
	if aid == aidClear || aid == aidHelp || aid == aidPrint || s.masked(aid) {
		return out
	}
	all := cmd == cmdReadInput || cmd == cmdReadImmediate
	// Every input construct, by starting address.
	type item struct {
		start    int
		modified bool
		data     []byte
		entry    bool
	}
	var items []item
	fields := s.inputFields()
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		v := item{start: f.start, modified: f.modified(), data: slices.Clone(s.buf[f.start:f.end()]), entry: true}
		if f.ffw&ffwShift == shiftSignedNumeric && len(v.data) > 1 {
			// The last position is the sign; a minus moves into the last digit.
			sign := v.data[len(v.data)-1]
			v.data = v.data[:len(v.data)-1]
			if d := v.data[len(v.data)-1]; sign == 0x60 && d >= 0xf0 {
				v.data[len(v.data)-1] = d&0x0f | 0xd0
			}
		}
		// The segments of a continued field are read as one field.
		// shortcut: a segment continues in the next continued one on the
		// screen; interleaved continued fields would need the host's order.
		for last := f; (last.cont == contFirst || last.cont == contMiddle) && i+1 < len(fields) &&
			(fields[i+1].cont == contLast || fields[i+1].cont == contMiddle); {
			i++
			last = fields[i]
			v.data = append(v.data, s.buf[last.start:last.end()]...)
			v.modified = v.modified || last.modified()
		}
		items = append(items, v)
	}
	for i := range s.selections {
		f := &s.selections[i]
		items = append(items, item{start: f.addr + 1, modified: f.mdt, data: f.inbound()})
	}
	for _, b := range s.bars {
		items = append(items, item{start: b.addr, modified: b.mdt, data: make([]byte, 4)})
	}
	if !slices.ContainsFunc(items, func(v item) bool { return v.modified }) {
		return out
	}
	slices.SortStableFunc(items, func(a, b item) int { return a.start - b.start })
	for _, v := range items {
		if !all && !v.modified {
			continue
		}
		data := v.data
		if !all {
			out = append(out, orderSBA, byte(v.start/s.cols+1), byte(v.start%s.cols+1))
			for v.entry && len(data) > 0 && data[len(data)-1] == 0 {
				data = data[:len(data)-1]
			}
		}
		for i, c := range data { // embedded nulls read as blanks
			if c == 0 && v.entry {
				data[i] = 0x40
			}
		}
		out = append(out, data...)
	}
	return out
}

// masked reports whether the host asked for no field data with this command key.
func (s *screen) masked(aid byte) bool {
	n := slices.Index(pfAIDs[:], aid)
	return n >= 0 && s.pfMask[2-n/8]&(1<<(n%8)) != 0
}
