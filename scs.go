// SCS (SNA character string) rendered as plain text.

package kalium5250

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	scsWidth = 256
	trail    = -1 // second print position of a double-byte character
)

type scsState struct {
	line         [scsWidth]rune
	raw          [scsWidth][]byte // transparent data, emitted before the position
	rawBytes     int
	pos, row     int
	left, right  int
	top, bottom  int
	htabs, vtabs [scsWidth]bool
	pending      []byte // a control split across records
	wide         bool   // between shift-out and shift-in
}

func (p *printerState) scsReset() { p.scsState = scsState{right: scsWidth} }

// scsLength returns the length of the control starting at b, or 0 if b is too
// short to tell.
func scsLength(b []byte) (int, error) {
	switch b[0] {
	case 0x04, 0x08, 0x2a: // VCS, GE, SW
		return 2, nil
	case 0x28, 0x34: // SA, PPP
		return 3, nil
	case 0x03, 0x35: // ATRN, TRN: count, data
		if len(b) < 2 {
			return 0, nil
		}
		return 2 + int(b[1]), nil
	case 0x2b: // class, count (including itself), parameters
		if len(b) < 3 {
			return 0, nil
		}
		if b[2] == 0 {
			return 0, fmt.Errorf("%w: bad SCS control length", errData)
		}
		return 2 + int(b[2]), nil
	}
	return 1, nil
}

func (p *printerState) scs(data []byte) error {
	data = append(p.pending, data...)
	p.pending = nil
	for len(data) > 0 {
		n, err := scsLength(data)
		if err != nil {
			return err
		}
		if p.wide && data[0] >= 0x40 {
			n = 2
		}
		if n == 0 || n > len(data) {
			p.pending = append([]byte(nil), data...)
			return nil
		}
		if err := p.control(data[:n]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

// control applies one character or control. Controls that only affect the
// appearance (fonts, colour, density, orientation) are ignored.
func (p *printerState) control(d []byte) error {
	if p.wide && len(d) == 2 && d[0] >= 0x40 {
		// A double-byte character takes two print positions.
		if p.pos+2 > p.right {
			if err := p.newLine(); err != nil {
				return err
			}
		}
		if err := p.put(p.page.Decode(uint16(d[0])<<8 | uint16(d[1]))); err != nil {
			return err
		}
		return p.put(trail)
	}
	switch b := d[0]; b {
	case 0x16, 0x1a, 0x36: // backspaces
		if p.pos > p.left {
			p.pos--
		}
	case 0x0d: // carriage return
		p.pos = p.left
	case 0x15, 0x06, 0x1e: // new line
		return p.newLine()
	case 0x25: // line feed
		return p.flushLine(true)
	case 0x0c, 0x3a: // form feed
		return p.formFeed()
	case 0x05, 0x39: // horizontal and indent tab
		for i := p.pos + 1; i < p.right; i++ {
			if p.htabs[i] {
				p.pos = i
				return nil
			}
		}
		return p.put(' ')
	case 0x0b: // vertical tab
		row := p.row + 1
		for row < scsWidth && !p.vtabs[row] {
			row++
		}
		if row == scsWidth {
			row = p.row + 1
		}
		return p.toRow(row)
	case 0x34: // presentation position
		n := int(d[2])
		switch d[1] {
		case 0xc0: // absolute horizontal
			if n > 0 {
				p.pos = n - 1
			}
		case 0xc8: // relative horizontal
			p.pos = min(p.pos+n, scsWidth)
		case 0xc4: // absolute vertical; an earlier line is on the next page
			if n == 0 {
				return nil
			}
			if n-1 < p.row {
				pos := p.pos
				if err := p.formFeed(); err != nil {
					return err
				}
				p.pos = pos
			}
			return p.toRow(n - 1)
		case 0x4c: // relative vertical
			return p.toRow(p.row + n)
		}
	case 0x03, 0x35:
		i := min(p.pos, scsWidth-1)
		if p.rawBytes+len(d)-2 > maxRecord {
			return errTooLong
		}
		p.raw[i] = append(p.raw[i], d[2:]...)
		p.rawBytes += len(d) - 2
	case 0x2b:
		if len(d) >= 3 {
			p.format(d[1], d[3:])
		}
	case 0x08: // graphic escape: the APL set is not rendered
		return p.put('?')
	case 0x0e, 0x0f:
		if p.page == nil {
			return fmt.Errorf("%w: DBCS data in a single-byte session", errData)
		}
		p.wide = b == 0x0e
	default:
		if b >= 0x40 {
			r := p.cp.DecodeByte(b)
			if p.page != nil {
				r = p.page.Decode(uint16(b))
			}
			if unicode.IsControl(r) {
				r = ' '
			}
			return p.put(r)
		}
	}
	return nil
}

// format applies the horizontal (C1) and vertical (C2) format controls.
func (p *printerState) format(class byte, args []byte) {
	arg := func(i int) int {
		if i < len(args) {
			return int(args[i])
		}
		return 0
	}
	switch class {
	case 0xc1: // width, left and right margin, tab stops
		width := arg(0)
		if width == 0 {
			width = scsWidth
		}
		p.left, p.right = 0, width
		if v := arg(1); v > 0 && v <= width {
			p.left = v - 1
		}
		if v := arg(2); v > p.left && v <= width {
			p.right = v
		}
		p.htabs = [scsWidth]bool{}
		for i := 3; i < len(args); i++ {
			if v := arg(i); v > 0 && v <= width {
				p.htabs[v-1] = true
			}
		}
		if p.pos < p.left || p.pos >= p.right {
			p.pos = p.left
		}
	case 0xc2: // page length, top and bottom margin, tab stops
		p.top, p.bottom = 0, arg(0)
		if v := arg(1); v > 0 && v <= p.bottom {
			p.top = v - 1
		}
		if v := arg(2); v > p.top && v <= p.bottom {
			p.bottom = v
		}
		p.vtabs = [scsWidth]bool{}
		for i := 3; i < len(args); i++ {
			if v := arg(i); v > 0 {
				p.vtabs[v-1] = true
			}
		}
	}
}

func (p *printerState) blank() bool {
	return p.rawBytes == 0 && p.line == [scsWidth]rune{}
}

func (p *printerState) flushLine(newline bool) error {
	last := -1
	for i := range p.line {
		if p.line[i] != 0 && p.line[i] != ' ' || len(p.raw[i]) != 0 {
			last = i
		}
	}
	var out []byte
	for i := 0; i <= last; i++ {
		out = append(out, p.raw[i]...)
		if r := p.line[i]; r > 0 {
			out = utf8.AppendRune(out, r)
		} else if r == 0 && i < last {
			out = append(out, ' ')
		}
	}
	if newline {
		out = append(out, '\n')
		p.row++
	}
	p.line, p.raw, p.rawBytes = [scsWidth]rune{}, [scsWidth][]byte{}, 0
	if len(out) == 0 {
		return nil
	}
	return p.write(out)
}

func (p *printerState) newLine() error {
	err := p.flushLine(true)
	p.pos = p.left
	return err
}

// toRow feeds lines down to row, keeping the horizontal position.
func (p *printerState) toRow(row int) error {
	if row <= p.row {
		return nil
	}
	if err := p.flushLine(true); err != nil {
		return err
	}
	n := row - p.row
	if n == 0 {
		return nil
	}
	p.row = row // the lines between are empty
	return p.write([]byte(strings.Repeat("\n", n)))
}

func (p *printerState) formFeed() error {
	if !p.blank() {
		if err := p.flushLine(false); err != nil {
			return err
		}
	}
	p.row, p.pos = p.top, p.left
	return p.write([]byte("\f" + strings.Repeat("\n", p.top)))
}

func (p *printerState) put(r rune) error {
	if p.pos >= p.right {
		if err := p.newLine(); err != nil {
			return err
		}
	}
	if p.bottom > 0 && p.row >= p.bottom {
		pos := p.pos
		if err := p.formFeed(); err != nil {
			return err
		}
		p.pos = pos
	}
	// Overstriking with a blank or an underscore keeps the text.
	if old := p.line[p.pos]; old == 0 || old == ' ' || r != ' ' && r != '_' {
		p.line[p.pos] = r
	}
	p.pos++
	return nil
}
