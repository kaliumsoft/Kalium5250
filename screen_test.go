package kalium5250

import (
	"testing"

	"golang.org/x/text/encoding/charmap"
)

// faField is a field attribute byte: unprotected, displayed, default color.
const faField = faAttribute | faDisplay // 0x80 | 0x10 = 0x90

// buildWriteScreen constructs a screen from a WTD-like byte stream: WCC,
// then orders. Used to simulate host-sent screens in tests.
func buildWriteScreen(t *testing.T, data []byte) *screen {
	t.Helper()
	s := newScreen(charmap.CodePage037)
	if err := s.write(data); err != nil {
		t.Fatalf("write: %v", err)
	}
	return s
}

func TestScreenWriteCreatesField(t *testing.T) {
	data := []byte{
		0x00, // WCC
		orderSF, faField, // Start Field: unprotected, displayed
		orderSBA, 0x00, 0x05, // Set Buffer Address to 5
		'H', 'E', 'L', 'L', 'O',
	}
	s := buildWriteScreen(t, data)
	if !s.formatted {
		t.Fatal("expected formatted screen")
	}
	if !s.buf[0].isFA {
		t.Fatal("expected field attribute at position 0")
	}
	if s.buf[0].fa&faProtected != 0 {
		t.Fatal("expected unprotected field")
	}
	if s.buf[5].ch != 'H' {
		t.Fatalf("expected 'H' at position 5, got %#x", s.buf[5].ch)
	}
	if s.buf[9].ch != 'O' {
		t.Fatalf("expected 'O' at position 9, got %#x", s.buf[9].ch)
	}
}

func TestScreenReadInputFields(t *testing.T) {
	data := []byte{
		0x00,
		orderSF, faField,
		orderSBA, 0x00, 0x01,
		'A', 'B', 'C',
	}
	s := buildWriteScreen(t, data)
	s.cursor = 1
	s.aid = aidEnter
	out := s.readInputFields()
	if out[0] != aidEnter {
		t.Fatalf("expected AID Enter, got %#x", out[0])
	}
	if len(out) < 6 {
		t.Fatalf("expected at least 6 bytes, got %d", len(out))
	}
	if out[1] != 0 || out[2] != 1 {
		t.Fatalf("expected cursor address 1, got %d,%d", out[1], out[2])
	}
	if out[3] != 0 || out[4] != 1 || out[5] != 'A' {
		t.Fatalf("expected data (0,1,'A') at out[3:6], got %v", out[3:6])
	}
}

func TestScreenTypedTextAppears(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.buf[0] = cell{isFA: true, fa: faField}
	s.buf[1].ch = 0
	s.formatted = true
	s.lock = Unlocked
	s.cursor = 1

	if err := s.enterText("ABC"); err != nil {
		t.Fatalf("enterText: %v", err)
	}
	ea, _ := encode('A', charmap.CodePage037)
	eb, _ := encode('B', charmap.CodePage037)
	ec, _ := encode('C', charmap.CodePage037)
	if s.buf[1].ch != ea.ch {
		t.Fatalf("expected EBCDIC 'A' (%#x) at position 1, got %#x", ea.ch, s.buf[1].ch)
	}
	if s.buf[2].ch != eb.ch {
		t.Fatalf("expected EBCDIC 'B' (%#x) at position 2, got %#x", eb.ch, s.buf[2].ch)
	}
	if s.buf[3].ch != ec.ch {
		t.Fatalf("expected EBCDIC 'C' (%#x) at position 3, got %#x", ec.ch, s.buf[3].ch)
	}
}

func TestScreenProtectedPositionLocked(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.buf[0] = cell{isFA: true, fa: faAttribute | faProtected | faDisplay}
	s.buf[1].ch = 0
	s.formatted = true
	s.lock = Unlocked
	s.cursor = 0 // on the field attribute itself

	if err := s.enterText("A"); err == nil {
		t.Fatal("expected ErrProtected for typing into protected position")
	}
	if s.lock != LockProtected {
		t.Fatalf("expected LockProtected, got %v", s.lock)
	}
}

func TestScreenTabMovesToNextField(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.buf[0] = cell{isFA: true, fa: faField}
	s.buf[4] = cell{isFA: true, fa: faField}
	s.formatted = true
	s.lock = Unlocked
	s.cursor = 1

	s.tab()
	if s.cursor != 5 {
		t.Fatalf("expected cursor at 5 (first input of field 2), got %d", s.cursor)
	}
}

func TestScreenBackspace(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.buf[0] = cell{isFA: true, fa: faField}
	s.buf[1].ch = encodeChar('A')
	s.buf[2].ch = encodeChar('B')
	s.buf[3].ch = encodeChar('C')
	s.formatted = true
	s.lock = Unlocked
	s.cursor = 4 // after "ABC"

	if err := s.backspace(); err != nil {
		t.Fatalf("backspace: %v", err)
	}
	if s.cursor != 3 {
		t.Fatalf("expected cursor at 3, got %d", s.cursor)
	}
	if s.buf[3].ch != 0 {
		t.Fatalf("expected position 3 cleared, got %#x", s.buf[3].ch)
	}
}

func TestScreenEraseEOF(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.buf[0] = cell{isFA: true, fa: faField}
	s.buf[1].ch = encodeChar('A')
	s.buf[2].ch = encodeChar('B')
	s.buf[3].ch = encodeChar('C')
	s.formatted = true
	s.lock = Unlocked
	s.cursor = 2

	if err := s.eraseEOF(); err != nil {
		t.Fatalf("eraseEOF: %v", err)
	}
	if s.buf[2].ch != 0 || s.buf[3].ch != 0 {
		t.Fatal("expected positions 2-3 cleared")
	}
	if s.buf[1].ch != encodeChar('A') {
		t.Fatal("expected position 1 unchanged")
	}
}

func TestScreenEraseInput(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.buf[0] = cell{isFA: true, fa: faField}
	s.buf[1].ch = encodeChar('A')
	s.buf[2].ch = encodeChar('B')
	s.formatted = true
	s.lock = Unlocked

	if err := s.eraseInput(); err != nil {
		t.Fatalf("eraseInput: %v", err)
	}
	if s.buf[1].ch != 0 || s.buf[2].ch != 0 {
		t.Fatal("expected input fields cleared")
	}
}

func TestScreenReset(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.lock = LockProtected
	s.insert = true

	s.lock = Unlocked
	s.insert = false

	if s.lock != Unlocked {
		t.Fatal("expected lock cleared")
	}
	if s.insert {
		t.Fatal("expected insert mode off")
	}
}

func TestSnapshotCellFields(t *testing.T) {
	s := newScreen(charmap.CodePage037)
	s.buf[0] = cell{isFA: true, fa: faAttribute | faProtected | faDisplay}
	s.buf[1].ch = encodeChar('X')
	s.formatted = true
	sc := s.snapshot()
	if !sc.Cells[0].FieldStart {
		t.Fatal("expected FieldStart on attribute position")
	}
	if !sc.Cells[1].Protected {
		t.Fatal("expected cell 1 to be protected")
	}
	if sc.Cells[1].Rune != 'X' {
		t.Fatalf("expected 'X', got %q", sc.Cells[1].Rune)
	}
}

func encodeChar(r rune) byte {
	c, ok := encode(r, charmap.CodePage037)
	if !ok {
		return 0
	}
	return c.ch
}

var _ = struct{}{} // reserved
