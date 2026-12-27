package main

import (
	"strings"
	"testing"
)

func TestListNeedsRoom(t *testing.T) {
	u := &UI{}
	if u.listFits(120, 9) || !u.listFits(120, 10) || u.listFits(80, 40) {
		t.Error("the list needs 10 rows and 90 columns")
	}
}

func TestSoloSaysWhenPaused(t *testing.T) {
	s, c := &solo{u: &UI{}, w: twoSessions(), st: Status{Mode: "LIVE"}}, newCanvas(200, 50)
	s.draw(c, true)
	if s.draw(c, true); strings.Count(screen(c)[0], "PAUSED") != 1 {
		t.Errorf("it should say once that it is paused: %q", screen(c)[0])
	}
}
