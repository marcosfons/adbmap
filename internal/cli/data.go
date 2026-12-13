package cli

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/appdb"
	"github.com/marcosfons/adbmap/internal/bench"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/device"
	"github.com/marcosfons/adbmap/internal/host"
	"github.com/marcosfons/adbmap/internal/logs"
	"github.com/marcosfons/adbmap/internal/render"
)

func cmdLog(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	if len(c.args) > 0 && strings.Contains(c.args[0], ".") && c.flags["p"] == "" {
		c.flags["p"] = c.args[0]
	}
	a, err := c.app(cl)
	if err != nil {
		return err
	}
	now := logs.DeviceNow(cl)
	since := logs.GetMark(c.paths.State, cl.Serial, a.Package)
	from := "your last adbmap log"
	switch {
	case c.has("all"):
		since, from = 0, "the start of the buffer"
	case c.flags["since"] != "":
		d := c.dur("since", 5*time.Minute)
		since, from = now-d.Seconds(), render.Dur(d)+" ago"
	case since == 0 || now-since > 3600:
		since, from = now-120, "2 minutes ago (no recent mark)"
	}
	buffers := ""
	if c.has("crash") {
		buffers = "crash"
	}
	ls, err := logs.Read(cl, since, buffers)
	if err != nil {
		return err
	}
	ls = logs.Filter(ls, a.UID, a.PIDs, a.Package, c.tags())
	var grep *regexp.Regexp
	if g := c.flags["g"]; g != "" {
		if grep, err = regexp.Compile("(?i)" + g); err != nil {
			return usage("-g takes a regular expression: %v", err)
		}
	}
	lvl := byte('V')
	if l := strings.ToUpper(c.flags["l"]); l != "" {
		lvl = l[0]
	}
	r := logs.Render(ls, lvl, grep)
	running := "not running"
	if len(a.PIDs) > 0 {
		running = "pid " + strings.Join(a.PIDs, ",")
	}
	c.out.P("%s on %s (%s): %d lines since %s - %d errors, %d warnings%s", a.Package, c.name(cl.Serial), running, r.Total, from, r.E, r.W,
		map[bool]string{true: fmt.Sprintf(", %d stack frames folded", r.Folded), false: ""}[r.Folded > 0])
	for _, cr := range r.Crashes {
		c.out.P("! %s", cr)
	}
	lines := r.Lines
	limit := c.num("n", 120)
	if len(lines) > limit {
		c.out.P("... %d earlier lines not shown (-n %d, -l W, -g WORD)", len(lines)-limit, len(lines))
		lines = lines[len(lines)-limit:]
	}
	c.out.Hint = "narrow with -l W, -g WORD or --since 1m"
	if len(lines) > 0 {
		c.out.Raw(strings.Join(lines, "\n") + "\n")
	}
	if len(ls) > 0 {
		logs.SetMark(c.paths.State, cl.Serial, a.Package, ls[len(ls)-1].Epoch+0.001)
	} else if now > 0 {
		logs.SetMark(c.paths.State, cl.Serial, a.Package, now)
	}
	return nil
}

func cmdDB(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	if len(c.args) > 0 && strings.Count(c.args[0], ".") >= 2 && !strings.ContainsAny(c.args[0], " /") && c.flags["p"] == "" {
		c.flags["p"], c.args = c.args[0], c.args[1:]
	}
	a, err := c.app(cl)
	if err != nil {
		return err
	}
	how := appdb.Access(cl, a.Package, a.Debuggable)
	if how == "" {
		return fmt.Errorf("%s's files are private: it is not debuggable and this device has no su (a debug build, or an emulator without Play, can be read)", a.Package)
	}
	files, err := appdb.List(cl, a.Package, how)
	if err != nil {
		return err
	}
	if len(c.args) == 0 {
		c.out.P("%d databases of %s (read through %s):", len(files), a.Package, how)
		for _, f := range files {
			wal := ""
			if f.WAL > 0 {
				wal = " + wal " + render.Bytes(f.WAL)
			}
			c.out.P("  %s  %s%s, changed %s", f.Path, render.Bytes(f.Size), wal, render.Ago(f.Modified))
		}
		c.out.P("next: adbmap db NAME (tables, rows, columns) | adbmap db NAME \"SELECT ...\"")
		return nil
	}
	f, err := appdb.Pick(files, c.args[0])
	if err != nil {
		return err
	}
	dir := filepath.Join(c.paths.Cache, "db", cl.Serial, a.Package)
	local, err := appdb.Pull(cl, a.Package, how, f, dir)
	if err != nil {
		return err
	}
	if len(c.args) == 1 {
		d, err := appdb.Describe(local)
		if err != nil {
			return err
		}
		c.out.P("%s (%s, pulled %s; copy %s)", f.Path, render.Bytes(f.Size+f.WAL), time.Now().Format("15:04:05"), config.Short(local))
		c.out.Raw(d)
		return nil
	}
	sql := strings.Join(c.args[1:], " ")
	out, rows, err := appdb.Query(local, sql, c.num("n", 50))
	if err != nil {
		return err
	}
	c.out.P("%s: %d rows (read only, on a copy pulled now)", f.Path, rows)
	c.out.Raw(out + "\n")
	return nil
}

func cmdBench(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	if len(c.args) > 0 && strings.Contains(c.args[0], ".") && c.flags["p"] == "" {
		c.flags["p"] = c.args[0]
	}
	a, err := c.app(cl)
	if err != nil {
		return err
	}
	if len(a.PIDs) == 0 {
		return fmt.Errorf("%s is not running; adbmap app start, then bench", a.Package)
	}
	f, _ := device.Read(cl, false)
	if f != nil {
		bench.SetCores(f.Cores)
	}
	d := c.dur("secs", 20*time.Second)
	var hostBefore []host.Proc
	if f != nil && f.Emulator {
		hostBefore = host.Procs(regexp.MustCompile(`qemu-system-`))
	}
	r, err := bench.Run(cl, a.Package, a.UID, a.PIDs, d, c.dur("every", time.Second))
	if err != nil {
		return err
	}
	c.out.P("%s on %s for %s (%d samples); use the app meanwhile to measure it under load", a.Package, c.name(cl.Serial), render.Dur(r.Window), r.Samples)
	c.out.Raw(r.Report())
	if len(hostBefore) > 0 {
		for _, p := range host.Procs(regexp.MustCompile(`qemu-system-`)) {
			c.out.P("host    emulator process %d: %.0f%% cpu, %s", p.PID, p.CPU, render.Bytes(max(p.RSS, host.Footprint(p.PID))))
		}
	}
	if f != nil {
		for _, w := range f.Warnings() {
			c.out.P("! device: %s", w)
		}
	}
	return nil
}
