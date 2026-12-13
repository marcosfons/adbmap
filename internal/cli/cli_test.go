package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/render"
)

func testCtx() *ctx {
	cfg := &config.Config{Devices: map[string]string{"phone": "R5CX00000AB"}}
	return &ctx{flags: map[string]string{}, cfg: cfg, out: &render.Out{},
		devs: []adb.Device{{Serial: "R5CX00000AB", State: "device", Transport: "usb"}, {Serial: "emulator-5554", State: "device", Transport: "emulator"}}}
}

func TestParseDeviceWordsAndFlags(t *testing.T) {
	cases := []struct {
		args          []string
		cmd, dev, arg string
	}{
		{[]string{"phone", "tap", "Entrar", "--until", "Pedidos"}, "tap", "phone", "Entrar"},
		{[]string{"tap", "phone", "Entrar"}, "tap", "phone", "Entrar"},
		{[]string{"emu", "ui"}, "ui", "emu", ""},
		{[]string{"emu", "stop"}, "stop", "emu", ""},
		{[]string{"emu", "up", "pixel"}, "emu", "", "up"},
		{[]string{"emu"}, "emu", "", ""},
		{[]string{"R5CX00000AB"}, "dev", "R5CX00000AB", ""},
		{[]string{"log", "-d", "emulator-5554", "-l", "W"}, "log", "emulator-5554", ""},
	}
	for _, c := range cases {
		x := testCtx()
		if err := x.parse(c.args); err != nil {
			t.Errorf("%v: %v", c.args, err)
			continue
		}
		arg := ""
		if len(x.args) > 0 {
			arg = x.args[0]
		}
		if x.cmd != c.cmd || x.devWord != c.dev || arg != c.arg {
			t.Errorf("%v: cmd %q dev %q arg %q", c.args, x.cmd, x.devWord, arg)
		}
	}
	x := testCtx()
	x.parse([]string{"tap", "Entrar", "--until", "Pedidos", "--timeout=5s"})
	if x.flags["until"] != "Pedidos" || x.dur("timeout", 0).Seconds() != 5 {
		t.Errorf("flags %v", x.flags)
	}
	x = testCtx()
	x.parse([]string{"run", "--", "--flavor", "dev"})
	if strings.Join(x.pass, " ") != "--flavor dev" {
		t.Errorf("pass-through %v", x.pass)
	}
	if err := testCtx().parse([]string{"tpa"}); err == nil || !strings.Contains(err.Error(), "did you mean tap") {
		t.Errorf("typo: %v", err)
	}
}

func TestResolveDevice(t *testing.T) {
	x := testCtx()
	for w, want := range map[string]string{"phone": "R5CX00000AB", "emu": "emulator-5554", "5554": "emulator-5554", "R5CX": "R5CX00000AB"} {
		if got := x.resolve(w); got != want {
			t.Errorf("%s -> %q, want %q", w, got, want)
		}
	}
}

func TestOutputEndsWithSize(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ADBMAP_HOME", dir)
	var out bytes.Buffer
	code := Main([]string{"help"}, nil, &out, &out)
	if code != 0 || !strings.HasSuffix(out.String(), "read it whole)\n") {
		t.Fatalf("code %d:\n%s", code, out.String())
	}
	out.Reset()
	if code := Main([]string{"nonsense"}, nil, &out, &out); code != 2 {
		t.Fatalf("usage exit %d", code)
	}
	os.WriteFile(filepath.Join(dir, "x"), nil, 0o644)
}

func TestCutKeepsHeadAndSaysHow(t *testing.T) {
	o := &render.Out{Max: 100, Hint: "use -n"}
	for i := 0; i < 20; i++ {
		o.P("line %02d of the answer", i)
	}
	var b bytes.Buffer
	o.Flush(&b)
	s := b.String()
	if !strings.Contains(s, "line 00") || strings.Contains(s, "line 19") || !strings.Contains(s, "use -n") {
		t.Fatalf("%s", s)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.2.0", "0.1.0", true}, {"0.1.0", "0.1.0", false}, {"0.1", "0.1.1", false}, {"1.0.0", "0.9.9", true}, {"", "0.1.0", false}, {"0.10.0", "0.9.0", true}} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
