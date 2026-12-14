package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/app"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/device"
	"github.com/marcosfons/adbmap/internal/render"
)

func cmdShell(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	cmd := strings.TrimSpace(strings.Join(append(append([]string{}, c.args...), c.pass...), " "))
	if cmd == "" {
		return usage("adbmap sh COMMAND... (a command with --flags goes after --: adbmap sh -- ls --help)")
	}
	out, err := cl.Shell(c.dur("timeout", time.Minute), cmd)
	c.out.Raw(out)
	if err != nil {
		return fmt.Errorf("%s: %v", cmd, err)
	}
	return nil
}

// cmdGPS sets the emulator's location; a phone needs a mock location app instead.
func cmdGPS(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	parts := strings.FieldsFunc(strings.Join(c.args, " "), func(r rune) bool { return r == ',' || r == ' ' })
	if len(parts) != 2 {
		return usage("adbmap gps LAT LNG (decimal degrees, e.g. -23.5505 -46.6333)")
	}
	lat, e1 := strconv.ParseFloat(parts[0], 64)
	lng, e2 := strconv.ParseFloat(parts[1], 64)
	if e1 != nil || e2 != nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return usage("adbmap gps LAT LNG: %q is not a latitude and longitude", strings.Join(parts, " "))
	}
	if !strings.HasPrefix(cl.Serial, "emulator-") {
		return fmt.Errorf("adb sets a location on emulators only; on %s a mock location app (Developer options > Select mock location app) does it", c.name(cl.Serial))
	}
	// The emulator console takes longitude first.
	out, err := cl.Run(10*time.Second, "emu", "geo", "fix", strconv.FormatFloat(lng, 'f', -1, 64), strconv.FormatFloat(lat, 'f', -1, 64))
	if err != nil || strings.Contains(string(out), "KO") {
		return fmt.Errorf("geo fix: %s", strings.TrimSpace(string(out)))
	}
	c.out.P("location of %s set to %v, %v", c.name(cl.Serial), lat, lng)
	return nil
}

// cmdSet changes one device setting; nothing undoes it on its own.
func cmdSet(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	help := "adbmap set theme dark|light|auto | animations on|off|SCALE | font SCALE | size WxH|reset | density N|reset"
	if len(c.args) < 2 {
		return usage("%s", help)
	}
	k, v := c.args[0], c.args[1]
	var script, said string
	switch k {
	case "theme":
		m := map[string]string{"dark": "yes", "light": "no", "auto": "auto"}[v]
		if m == "" {
			return usage("%s", help)
		}
		script, said = "cmd uimode night "+m, "theme "+v
	case "animations":
		scale := map[string]string{"on": "1", "off": "0"}[v]
		if scale == "" {
			if _, err := strconv.ParseFloat(v, 64); err != nil {
				return usage("%s", help)
			}
			scale = v
		}
		var s []string
		for _, key := range []string{"window_animation_scale", "transition_animation_scale", "animator_duration_scale"} {
			s = append(s, "settings put global "+key+" "+scale)
		}
		script, said = strings.Join(s, "; "), "animation scales "+scale
	case "font":
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return usage("%s", help)
		}
		script, said = "settings put system font_scale "+v, "font scale "+v
	case "size", "density":
		if v != "reset" {
			if _, err := strconv.Atoi(strings.Replace(v, "x", "", 1)); err != nil {
				return usage("%s", help)
			}
		}
		script, said = "wm "+k+" "+v, k+" "+v
	default:
		return usage("%s", help)
	}
	if out, err := cl.Shell(20*time.Second, script); err != nil {
		return fmt.Errorf("%s: %v %s", k, err, strings.TrimSpace(out))
	}
	c.out.P("%s on %s", said, c.name(cl.Serial))
	if k == "animations" && v != "off" && v != "0" {
		c.out.P("measure frame times like this: at 0 the timeline does not match a phone")
	}
	return nil
}

type usageMark struct {
	RX, TX int64
	Split  map[string][2]int64
	At     time.Time
}

// cmdUsage shows an app's network traffic from the kernel's counters, native stacks included and
// no proxy needed; `mark` keeps a baseline so the next call shows what an action cost.
func cmdUsage(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	verb, pkg := "show", ""
	for _, a := range c.args {
		switch a {
		case "mark", "clear", "show", "diff":
			verb = a
		default:
			pkg = a
		}
	}
	if pkg == "" {
		if pkg, err = c.pkg(cl); err != nil {
			return err
		}
	}
	a, err := device.ReadApp(cl, pkg)
	if err != nil {
		return err
	}
	if a.UID == 0 {
		return fmt.Errorf("%s is not installed on %s", pkg, c.name(cl.Serial))
	}
	path := filepath.Join(c.paths.State, "usage-marks.json")
	key := cl.Serial + " " + pkg
	unlock, err := config.Lock(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	marks := map[string]usageMark{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &marks)
	}
	save := func() error {
		b, _ := json.Marshal(marks)
		return config.WriteAtomic(path, b)
	}
	if verb == "clear" {
		delete(marks, key)
		c.out.P("mark of %s on %s cleared", pkg, c.name(cl.Serial))
		return save()
	}
	u, err := device.ReadUsage(cl, a.UID)
	if err != nil {
		return err
	}
	if verb == "mark" {
		marks[key] = usageMark{RX: u.RX, TX: u.TX, Split: u.Split, At: u.At}
		c.out.P("marked %s on %s (uid %d): use the app, then adbmap usage shows what it cost", pkg, c.name(cl.Serial), a.UID)
		return save()
	}
	row := func(label string, rx, tx int64, rate string) {
		c.out.P("  %-10s down %9s  up %9s%s", label, render.Bytes(rx), render.Bytes(tx), rate)
	}
	m, marked := marks[key]
	if marked && u.RX >= m.RX {
		secs := u.At.Sub(m.At).Seconds()
		c.out.P("%s on %s (uid %d) since the mark %s:", pkg, c.name(cl.Serial), a.UID, render.Ago(m.At))
		rate := ""
		if secs > 0 {
			rate = fmt.Sprintf("  (%s/min down)", render.Bytes(int64(float64(u.RX-m.RX)/(secs/60))))
		}
		row("total", u.RX-m.RX, u.TX-m.TX, rate)
		for _, k := range device.UsageKeys {
			row(k, u.Split[k][0]-m.Split[k][0], u.Split[k][1]-m.Split[k][1], "")
		}
		c.out.P("the total is live; Android writes the split to its history every few minutes, so it lags")
		c.out.P("adbmap usage mark sets a new baseline; adbmap usage clear drops it")
		return nil
	}
	if marked {
		c.out.P("the counters went back: %s restarted since the mark %s; adbmap usage mark again", c.name(cl.Serial), render.Ago(m.At))
	}
	c.out.P("%s on %s (uid %d) since boot, native traffic included:", pkg, c.name(cl.Serial), a.UID)
	row("total", u.RX, u.TX, "")
	for _, k := range device.UsageKeys {
		row(k, u.Split[k][0], u.Split[k][1], "")
	}
	c.out.P("adbmap usage mark, use the app, then adbmap usage: what that cost")
	return nil
}

// cmdStartup runs a Flutter app once in profile mode with --trace-startup, which exits after the
// first frame and writes build/start_up_info.json.
func cmdStartup(c *ctx) error {
	p, err := c.project()
	if err != nil {
		return err
	}
	if p.Kind != "flutter" {
		return fmt.Errorf("startup traces Flutter apps; for a Gradle app: adbmap app start (it prints the launch time)")
	}
	cl, err := c.device()
	if err != nil {
		return err
	}
	for _, s := range app.Sessions(c.paths.State) {
		if s.Serial == cl.Serial {
			return usage("flutter run holds %s on %s: adbmap stop first", s.Package, c.name(cl.Serial))
		}
	}
	args := append([]string{"-n", "10"}, app.FlutterCmd(p.Root)...)
	args = append(args, "run", "--profile", "--trace-startup", "-d", cl.Serial)
	args = append(args, p.RunArgs...)
	args = append(args, c.pass...)
	ctx, cancel := context.WithTimeout(context.Background(), c.dur("timeout", 15*time.Minute))
	defer cancel()
	cmd := exec.CommandContext(ctx, "nice", args...)
	cmd.Dir = p.Root
	start := time.Now()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("flutter run --trace-startup failed after %s:\n%s", render.Dur(time.Since(start)), render.Clip(string(out), 2000))
	}
	b, err := os.ReadFile(filepath.Join(p.Root, "build", "start_up_info.json"))
	if err != nil {
		return fmt.Errorf("no build/start_up_info.json after the run: %v", err)
	}
	var info map[string]float64
	if err := json.Unmarshal(b, &info); err != nil {
		return err
	}
	c.out.P("%s cold start on %s, profile build (took %s with the build):", p.AppID, c.name(cl.Serial), render.Dur(time.Since(start)))
	for _, k := range []struct{ key, label string }{
		{"timeToFrameworkInitMicros", "engine to framework ready"},
		{"timeAfterFrameworkInitMicros", "framework ready to first frame"},
		{"timeToFirstFrameMicros", "engine to first frame"},
		{"timeToFirstFrameRasterizedMicros", "engine to first frame on screen"},
	} {
		if v, ok := info[k.key]; ok {
			c.out.P("  %-32s %7.1f ms", k.label, v/1000)
		}
	}
	c.out.P("emulator timings compare runs with each other; confirm a slow start on a phone")
	return nil
}
