package kalium5250

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kaliumsoft/Kalium5250/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

// wdsf builds a WDSF order for a structured field type.
func wdsf(typ byte, params ...any) []byte {
	p := cat(params...)
	return cat(orderWDSF, 0, len(p)+4, 0xd9, int(typ), p)
}

// minor prefixes a minor structure with its length.
func minor(parts ...any) []byte {
	p := cat(parts...)
	return cat(len(p)+1, p)
}

// dsf is a selection field of the given type with its indicator and technique
// byte, text size, rows and columns.
func dsf(flag1, typ, byte10, textSize, rows, cols int, choices ...any) []byte {
	return wdsf(sfSelection, cat(flag1, 0, 0, typ, 0, byte10, 0, 0, 0, textSize, rows, cols, 0, 0, 0, 0), cat(choices...))
}

func text(flags int, s string, extra ...any) []byte {
	return minor(0x10, flags, 0, 0xe0, cat(extra...), s)
}

func newGUI(t testing.TB, data []byte) *terminal {
	t.Helper()
	term := &terminal{screen: newScreen(charmap.CodePage037), device: "3179002"}
	term.enhanced = true
	if _, err := term.apply(opPutGet, data); err != nil {
		t.Fatal(err)
	}
	return term
}

func wtd(orders ...any) []byte {
	return cat(esc, cmdClearUnit, esc, cmdWTD, 0, 0x08, cat(orders...), esc, cmdReadMDT, 0, 0)
}

func TestWindow(t *testing.T) {
	data := wtd(orderSBA, 2, 10, wdsf(sfWindow, 0x80, 0, 0, 3, 12,
		minor(0x10, 0x00, 0, 0x22, 0, "Title"), minor(0x10, 0x60, 0, 0, 0, "F3")),
		orderSBA, 3, 13, orderSF, 0x40, 0x00, 0x20, 0, 5)
	term := newGUI(t, data)
	sc := term.snapshot()
	if len(sc.Windows) != 1 {
		t.Fatal(sc.Windows)
	}
	w := sc.Windows[0]
	if w != (Window{Row: 2, Col: 12, Rows: 3, Cols: 12, Restricted: true, Title: "Title", Footer: "F3"}) {
		t.Fatalf("%+v", w)
	}
	lines := strings.Split(sc.Text(), "\n")
	for i, want := range []string{"........ Title .", ":              :", ":              :", ":              :", ":..........F3..:"} {
		if i == 0 {
			want = ".... Title ....."
		}
		got := strings.TrimSpace(lines[1+i])
		if len(got) != 16 || got[0] != want[0] || (i == 0 && !strings.Contains(got, "Title")) || (i == 4 && !strings.HasSuffix(got, "F3:")) {
			t.Errorf("line %d: %q", i, got)
		}
	}
	// The cursor stays inside the window.
	term.cursor = 2*80 + 12
	term.arrow(dirLeft)
	if term.cursor != 4*80+23 {
		t.Fatal("left", term.cursor/80, term.cursor%80)
	}
	term.arrow(dirDown)
	if term.cursor != 2*80+23 {
		t.Fatal("down", term.cursor/80, term.cursor%80)
	}
	if term.setCursor(0, 0) != ErrRange {
		t.Fatal("left the window")
	}
	if _, err := term.apply(opPutGet, cat(esc, cmdWTD, 0, 0, wdsf(sfUnrestrict, 0, 0))); err != nil {
		t.Fatal(err)
	}
	if term.setCursor(0, 0) != nil {
		t.Fatal("still restricted")
	}
	if _, err := term.apply(opPutGet, cat(esc, cmdWTD, 0, 0, orderSBA, 2, 10, wdsf(sfRemoveWindow, 0, 0, 0))); err != nil {
		t.Fatal(err)
	}
	if len(term.snapshot().Windows) != 0 {
		t.Fatal("not removed")
	}
}

func TestRadioButtons(t *testing.T) {
	data := wtd(orderSBA, 5, 10, dsf(0x01, 0x11, 0x01, 8, 3, 1,
		text(0x08, "Alpha", 0), text(0x40|0x08, "Beta", 0), text(0x80, "Gamma")),
		orderSBA, 10, 10, orderSF, 0x40, 0x00, 0x20, 0, 5)
	term := newGUI(t, data)
	sc := term.snapshot()
	if len(sc.Selections) != 1 || term.cursor != 4*80+10 {
		t.Fatal(sc.Selections, term.cursor)
	}
	s := sc.Selections[0]
	if s.Kind != SingleChoice || len(s.Choices) != 3 || s.Choices[0].Text != "Alpha" || s.Choices[0].Mnemonic != 'a' ||
		!s.Choices[1].Selected || !s.Choices[2].Unavailable || !s.Choices[0].Cursor {
		t.Fatalf("%+v", s)
	}
	if got := strings.Split(sc.Text(), "\n")[5][8:16]; got != "/ Beta  " {
		t.Fatalf("%q", got)
	}
	if !sc.Cells[term.cursor].Reverse || !sc.Cells[term.cursor].Underline {
		t.Fatal("no selection cursor or mnemonic")
	}
	// Space selects, and the previous choice is deselected.
	if err := term.enterText(" "); err != nil {
		t.Fatal(err)
	}
	want := cat(5, 11, aidEnter, orderSBA, 5, 11, 0, 0x20)
	if got := term.fieldData(cmdReadMDT, aidEnter); !bytes.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
	// Mnemonic moves and selects.
	if err := term.enterText("b"); err != nil || term.cursor != 5*80+10 {
		t.Fatal(err, term.cursor)
	}
	want = cat(6, 11, aidEnter, 0, 0x21, 0x40, 0x40, 0x40, 0x40, 0x40)
	if got := term.fieldData(cmdReadInput, aidEnter); !bytes.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
	if err := term.enterText("x"); err != ErrProtected {
		t.Fatal(err)
	}
	term.reset()
	// Arrows move between choices; unavailable ones refuse selection.
	term.arrow(dirDown)
	if err := term.enterText(" "); err != ErrProtected {
		t.Fatal(err)
	}
	term.reset()
	term.tab()
	if term.cursor != 9*80+10 {
		t.Fatal("tab", term.cursor)
	}
	term.backTab()
	if term.cursor != 4*80+10 {
		t.Fatal("backtab", term.cursor)
	}
}

func TestCheckBoxesAndSaveRestore(t *testing.T) {
	term := newGUI(t, wtd(orderSBA, 5, 10, dsf(0x04, 0x12, 0x01, 6, 1, 2, text(0, "One"), text(0, "Two"))))
	saved, err := term.apply(opSaveScreen, []byte{esc, cmdSaveScreen})
	if err != nil {
		t.Fatal(err)
	}
	if err := term.enterText(" "); err != nil || !term.autoEnter {
		t.Fatal(err, "auto-enter expected")
	}
	term.arrow(dirRight)
	if err := term.enterText("/"); err != nil {
		t.Fatal(err)
	}
	got := term.fieldData(cmdReadMDT, aidEnter)[3:]
	if !bytes.Equal(got, cat(orderSBA, 5, 11, 0xf1, 0xf1)) {
		t.Fatalf("%x", got)
	}
	if _, err := term.apply(opPutGet, saved[0].data); err != nil {
		t.Fatal(err)
	}
	if c := term.snapshot().Selections[0].Choices; c[0].Selected || c[1].Selected {
		t.Fatal("save did not detach the choices")
	}
	if _, err := term.apply(opPutGet, cat(esc, cmdWTD, 0, 0, wdsf(sfRemoveAll, 0, 0, 0))); err != nil {
		t.Fatal(err)
	}
	if len(term.snapshot().Selections) != 0 {
		t.Fatal("not removed")
	}
}

func TestMenuBarPushButtonsAndAutoSelect(t *testing.T) {
	term := newGUI(t, wtd(
		orderSBA, 1, 2, dsf(0x06, 0x01, 0x72, 8, 1, 3, text(0, "File"), text(0, "Edit"), minor(0x09, 0, 2, 79, 0, 0, 0)),
		orderSBA, 20, 5, dsf(0x02, 0x41, 0x37, 8, 1, 2, text(0, "OK"), text(0x04, "Cancel", 0x3c))))
	sc := term.snapshot()
	lines := strings.Split(sc.Text(), "\n")
	if !strings.Contains(lines[0], "File  Edit") || !strings.Contains(lines[1], "-----") || !strings.Contains(lines[19], "<OK>") {
		t.Fatal(sc.Text())
	}
	term.arrow(dirRight)
	if aid := term.autoSelect(); aid != aidEnter || !term.snapshot().Selections[0].Choices[1].Selected {
		t.Fatal(aid)
	}
	term.tab()
	term.arrow(dirRight)
	if aid := term.autoSelect(); aid != 0x3c {
		t.Fatal("choice AID", aid)
	}
}

func TestNumericSelectionAndScroll(t *testing.T) {
	term := newGUI(t, wtd(
		orderSBA, 5, 10, wdsf(sfSelection, cat(0, 0x80, 0, 0x21, 0, 0x84, 0, 0, 0, 10, 3, 1, 0, 0, 0, 0,
			0, 0, 0, 30, 0, 0, 0, 0),
			minor(0x10, 0x01, 0x20, 0xe0, 0xf1, "one"), minor(0x10, 0x01, 0x40, 0xe0, 0xf2, "two"), text(0x01, "three", 0xf3)),
		orderSBA, 2, 60, wdsf(sfScrollBar, 1, 0, 0, 0, 0, 100, 0, 0, 0, 50, 7)))
	sc := term.snapshot()
	if len(sc.ScrollBars) != 1 || sc.ScrollBars[0] != (ScrollBar{Row: 1, Col: 59, Length: 7, Total: 100, Position: 50}) {
		t.Fatalf("%+v", sc.ScrollBars)
	}
	if sc.At(1, 60).Rune != 'A' || sc.At(7, 60).Rune != 'V' || sc.At(5, 60).Rune == 'A' {
		t.Fatal(sc.Text())
	}
	if err := term.enterText("2"); err != nil {
		t.Fatal(err)
	}
	if got := term.snapshot().At(4, 8).Rune; got != '2' {
		t.Fatal("indicator", string(got))
	}
	got := term.fieldData(cmdReadMDT, aidEnter)[3:]
	// Scroll bar (row 2), then the selection with its scroll increment.
	want := cat(orderSBA, 2, 60, 0, 0, 0, 0, orderSBA, 5, 11, 0, 0x21, 0, 0, 0, 0)
	if !bytes.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
	// The host asked for a roll key at the first and last choice.
	term.cursor = 4*80 + 10
	if aid := term.arrow(dirUp); aid != 0 {
		t.Fatal("unexpected", aid)
	}
	term.cursor = 5*80 + 10
	if aid := term.arrow(dirUp); aid != aidPageUp {
		t.Fatal("roll down", aid)
	}
}

func TestContinuedFieldsAndProgression(t *testing.T) {
	term := newGUI(t, wtd(
		orderSBA, 2, 5, orderSF, 0x40, 0, 0x86, 1, 0x20, 0, 3,
		orderSBA, 3, 5, orderSF, 0x40, 0, 0x86, 2, 0x20, 0, 3,
		orderSBA, 4, 5, orderSF, 0x40, 0, 0x89, 0x22, 0x20, 0, 3,
		orderSBA, 5, 5, orderSF, 0x40, 0, 0x88, 1, 0x20, 0, 3))
	if err := term.enterText("abcd"); err != nil {
		t.Fatal(err)
	}
	if got := term.fieldData(cmdReadMDT, aidEnter)[3:]; !bytes.Equal(got, cat(orderSBA, 2, 6, "abcd")) {
		t.Fatalf("%x", got)
	}
	term.tab()
	if !term.snapshot().At(3, 5).Reverse && term.snapshot().At(3, 5).Color != ColorWhite {
		t.Fatal("no highlight")
	}
	term.tab()
	term.tab() // progression: back to field 1
	if term.cursor != 80+5 {
		t.Fatal(term.cursor/80, term.cursor%80)
	}
}

func TestEnhancedIsOptIn(t *testing.T) {
	data := wtd(orderSBA, 5, 10, dsf(0, 0x11, 1, 8, 1, 1, text(0, "Alpha")), orderSBA, 2, 2, wdsf(sfWindow, 0, 0, 0, 2, 5))
	term := newTerm(t, data)
	sc := term.snapshot()
	if len(sc.Selections)+len(sc.Windows) != 0 || strings.TrimSpace(sc.Text()) != "" {
		t.Fatal(sc.Text())
	}
	q := []byte{esc, cmdWSF, 0, 5, 0xd9, 0x70, 0}
	plain, _ := term.apply(opPutGet, q)
	gui, _ := newGUI(t, data).apply(opPutGet, q)
	if plain[0].data[53] != 0 || gui[0].data[53] != 0x02 || gui[0].data[54] != 0x08 {
		t.Fatalf("%x %x", plain[0].data, gui[0].data)
	}
}

// exercise runs every keyboard action, which must not panic on any screen.
func exercise(term *terminal) {
	s := term.screen
	actions := []func(){
		func() { s.lock = Unlocked; s.enterText("a1 /") },
		func() { s.lock = Unlocked; s.enterText("中あ") },
		func() { s.lock = Unlocked; s.delete() },
		func() { s.lock = Unlocked; s.backspace() },
		func() { s.lock = Unlocked; s.eraseEOF() },
		func() { s.lock = Unlocked; s.dup() },
		func() { s.lock = Unlocked; s.fieldExit(false) },
		func() { s.lock = Unlocked; s.fieldExit(true) },
		func() { s.tab() },
		func() { s.backTab() },
		func() { s.newline() },
		func() { s.arrow(dirUp) },
		func() { s.arrow(dirLeft) },
		func() { s.arrow(dirDown) },
		func() { s.arrow(dirRight) },
		func() { s.lock = Unlocked; s.autoSelect() },
		func() { s.checkFields() },
		func() { s.insert = !s.insert },
		func() { term.fieldData(cmdReadMDT, aidEnter) },
		func() { s.snapshot() },
		func() { s.eraseInput() },
	}
	for round := range 3 {
		for i, a := range actions {
			a()
			if i%(round+2) == 0 {
				s.tab()
			}
		}
	}
}

// FuzzStructuredField feeds the WDSF parsers directly.
func FuzzStructuredField(f *testing.F) {
	for _, seed := range [][]byte{
		wdsf(sfWindow, 0xc0, 0, 0, 3, 12, minor(0x01, 0, 0, 0x3a, "abcdefgh"), minor(0x10, 0x60, 0, 0x22, 0, "F")),
		dsf(0x0b, 0x22, 0x01, 8, 3, 2, text(0x0c, "Alpha", 1, 0x33), text(0x40, "Beta"),
			minor(0x01, 0x40, 1, 2, 3, 4), minor(0x02, 0, 1, 2, 3), minor(0x03, 0, 1), minor(0x09, 0, 1, 80)),
		dsf(0, 0x11, 0x85, 6, 2, 1, minor(0x10, 0x02, 0, 0xe0, 0xf1, 0xf2, "x")),
		wdsf(sfScrollBar, 0x81, 0, 0, 0, 0, 100, 0, 0, 0, 50, 20, minor(0x03, 0, 1, 2)),
	} {
		f.Add(seed[3:], uint16(165))
	}
	f.Fuzz(func(t *testing.T, sf []byte, addr uint16) {
		for _, page := range []*codepage.MixedPage{nil, codepage.Mixed[935].Page()} {
			term := &terminal{screen: newScreen(charmap.CodePage037)}
			term.enhanced, term.page = true, page
			term.lock = Unlocked
			term.structuredOrder(sf, int(addr)%len(term.buf))
			if len(term.selections) > 0 {
				term.cursor = term.selections[0].first()
			}
			exercise(term)
		}
	})
}

func FuzzEnhanced(f *testing.F) {
	f.Add(wtd(orderSBA, 2, 10, wdsf(sfWindow, 0x80, 0, 0, 3, 12, minor(0x10, 0, 0, 0x22, 0, "Title")),
		orderSBA, 5, 20, dsf(0x0f, 0x22, 0x01, 8, 3, 2, text(0x0c, "Alpha", 1, 0x33), text(0x40, "Beta")),
		orderSBA, 12, 5, wdsf(sfScrollBar, 0x81, 0, 0, 0, 0, 100, 0, 0, 0, 50, 20),
		orderSBA, 14, 5, orderSF, 0x40, 0, 0x82, 0x80, 0x86, 1, 0x20, 0, 9))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, page := range []*codepage.MixedPage{nil, codepage.Mixed[935].Page()} {
			term := &terminal{screen: newScreen(charmap.CodePage037), device: "3179002"}
			term.enhanced, term.page = true, page
			term.apply(opPutGet, data)
			exercise(term)
		}
	})
}
