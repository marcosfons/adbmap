package logs

import (
	"regexp"
	"strings"
	"testing"
)

const buf = `--------- beginning of main
         1797000000.100 10100  4000  4000 I flutter : sync started
         1797000000.200 10100  4000  4010 E flutter : Unhandled Exception: Bad state: no element
         1797000000.201 10100  4000  4010 E flutter : #0      ListBase.first (dart:collection/list.dart:58:5)
         1797000000.202 10100  4000  4010 E flutter : #1      Sync.run (package:shop/sync.dart:40:12)
         1797000000.203 10100  4000  4010 E flutter : #2      Sync.loop (package:shop/sync.dart:20:3)
         1797000000.204 10100  4000  4010 E flutter : #3      _rootRun (dart:async/zone.dart:1:1)
         1797000000.205 10100  4000  4010 E flutter : #4      _rootRun (dart:async/zone.dart:2:1)
         1797000000.206 10100  4000  4010 E flutter : <asynchronous suspension>
         1797000000.300 10100  4000  4000 W flutter : retrying
         1797000000.301 10100  4000  4000 W flutter : retrying
         1797000000.302 10100  4000  4000 W flutter : retrying
         1797000000.400  1000  1500  1600 I ActivityManager: Process com.example.shop (pid 4000) has died: fg TOP
         1797000000.401  1000  1500  1600 I ActivityManager: Force stopping com.example.shop appid=10100 user=0: killDueToPackageUpdate
         1797000000.402  1000  1500  1600 V WindowManager: ChangeInfo container=com.example.shop/.Main
         1797000000.500 10200  5000  5000 I other   : not ours
         1797000000.600  1000  1500  1600 D ActivityManager: debug about com.example.shop
`

func TestFilterAndRender(t *testing.T) {
	ls := Filter(Parse(buf), 10100, nil, "com.example.shop", nil)
	if len(ls) != 13 {
		t.Fatalf("kept %d lines, want the app's 11 and 2 system lines at info level", len(ls))
	}
	r := Render(ls, 'V', nil)
	text := strings.Join(r.Lines, "\n")
	if !strings.Contains(text, "(3 more frames)") || strings.Contains(text, "_rootRun (dart:async/zone.dart:2:1)") {
		t.Errorf("frames not folded:\n%s", text)
	}
	if !strings.Contains(text, "(same line 2 more times)") {
		t.Errorf("repeats not collapsed:\n%s", text)
	}
	if len(r.Crashes) != 2 {
		t.Errorf("crashes %v: want the exception and the death, not the package update", r.Crashes)
	}
	if r.E != 7 || r.W != 3 {
		t.Errorf("counts E %d W %d", r.E, r.W)
	}
	w := Render(ls, 'W', regexp.MustCompile("retry"))
	if w.Total != 3 {
		t.Errorf("level and grep: %d", w.Total)
	}
}

func TestParseTagWithPadding(t *testing.T) {
	l := Parse("         1797000000.100  1000  1  1 I adbd    : service requested\n")
	if len(l) != 1 || l[0].Tag != "adbd" || l[0].Msg != "service requested" {
		t.Fatalf("%+v", l)
	}
}
