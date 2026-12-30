package main

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

func TestSplit(t *testing.T) {
	var got []string
	for b := "aé\x1b[15;2~\x1bOP\x1b3\r\x1b"; b != ""; {
		var k string
		k, b = split(b)
		got = append(got, k)
	}
	want := []string{"a", "é", "\x1b[15;2~", "\x1bOP", "\x1b3", "\r", "\x1b"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestDrawFitsWindow(t *testing.T) {
	sc := kalium5250.Screen{Rows: 24, Cols: 80, Cells: make([]kalium5250.Cell, 24*80)}
	for i := range sc.Cells {
		sc.Cells[i].Rune = 'x'
	}
	for _, rows := range []int{10, 24, 25} {
		var b strings.Builder
		draw(&b, sc, rows, 80)
		if got, want := strings.Count(b.String(), "\r\n"), min(rows, 25)-1; got != want {
			t.Errorf("rows %d: %d line breaks, want %d", rows, got, want)
		}
		if strings.Contains(b.String(), "\x1b[K") || strings.Contains(b.String(), "\x1b[J") {
			t.Errorf("rows %d: erases on a full-width line", rows)
		}
	}
}

func TestReadKeysJoinsSplitKeys(t *testing.T) {
	r, w := io.Pipe()
	out := readKeys(r, time.Second)
	go func() {
		for _, b := range []string{"a\x1b", "[", "15~", "\xc3", "\xa9", "\x1b"} {
			io.WriteString(w, b)
		}
		w.Close()
	}()
	var got []string
	for b := range out {
		got = append(got, b)
	}
	if want := []string{"a\x1b[15~", "é", "\x1b"}; !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}
