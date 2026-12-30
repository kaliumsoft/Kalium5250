package main

import (
	"slices"
	"testing"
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
