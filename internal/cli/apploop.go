package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/app"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/device"
	"github.com/marcosfons/adbmap/internal/render"
)

func (c *ctx) project() (*config.Project, error) {
	if c.proj == nil || c.proj.Kind == "" {
		return nil, usage("no Flutter or Gradle Android project at or above %s; cd into one", config.Short(c.cwd))
	}
	return c.proj, nil
}

func (c *ctx) abi(cl adb.Client) string {
	out, _ := cl.Shell(5*time.Second, "getprop ro.product.cpu.abi")
	return firstOf(strings.TrimSpace(out), "arm64-v8a")
}

func cmdBuild(c *ctx) error {
	p, err := c.project()
	if err != nil {
		return err
	}
	cl, err := c.device()
	if err != nil {
		return err
	}
	return c.build(p, cl)
}

func (c *ctx) build(p *config.Project, cl adb.Client) error {
	abi := c.abi(cl)
	mode := "debug"
	for _, m := range []string{"profile", "release"} {
		if c.has(m) {
			mode = m
		}
	}
	r, err := app.Build(p, abi, mode, c.has("force"), c.paths.State, c.pass)
	if err != nil {
		return err
	}
	if r.Skipped {
		c.out.P("build: up to date, no source changed since the last one (%s, %s); --force builds anyway", config.Short(r.APK), render.Bytes(r.Size))
		return nil
	}
	waited := ""
	if r.Waited > time.Second {
		waited = fmt.Sprintf(" after waiting %s for another session's build", render.Dur(r.Waited))
	}
	c.out.P("build: %s %s APK for %s in %s%s: %s", render.Bytes(r.Size), mode, abi, render.Dur(r.Took), waited, config.Short(r.APK))
	if mode != "debug" {
		c.out.P("install it with adbmap install %s (--reinstall when the app on the device is a debug build: an incremental install can keep the old code)", config.Short(r.APK))
	}
	return nil
}

func cmdInstall(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	for _, s := range app.Sessions(c.paths.State) {
		if s.Serial == cl.Serial && !c.has("force") {
			return usage("flutter run holds %s on %s: an install kills the app and the run loses it. Dart changes: adbmap reload; native ones: adbmap run --rebuild; or adbmap stop first (--force installs anyway)", s.Package, c.name(cl.Serial))
		}
	}
	apk := ""
	if len(c.args) > 0 {
		apk = config.Expand(c.args[0])
	} else if c.proj != nil {
		apk = app.LastBuild(c.paths.State, c.proj.Root)
	}
	if apk == "" {
		return usage("which APK? adbmap install PATH.apk, or adbmap build first in the project")
	}
	return c.install(cl, apk)
}

func (c *ctx) install(cl adb.Client, apk string) error {
	r, err := app.Install(cl, c.cfg.SDK, c.androidCLI(), apk, c.has("reinstall"))
	if err != nil {
		return err
	}
	c.out.P("install: %s in %s (%s)", r.How, render.Dur(r.Took), firstOf(r.Package, config.Short(apk)))
	if r.Detail != "" {
		c.out.P("  %s", render.Clip(r.Detail, 200))
	}
	return nil
}

func cmdRun(c *ctx) error {
	p, err := c.project()
	if err != nil {
		return err
	}
	cl, err := c.device()
	if err != nil {
		return err
	}
	pkg, _ := c.pkg(cl)
	if p.Kind == "gradle" {
		if err := c.build(p, cl); err != nil {
			return err
		}
		if err := c.install(cl, app.LastBuild(c.paths.State, p.Root)); err != nil {
			return err
		}
		a, err := device.ReadApp(cl, pkg)
		if err != nil || a == nil {
			return fmt.Errorf("%s is not installed after the install; check -p or the project's package", pkg)
		}
		took, err := device.Start(cl, a, p.Activity)
		if err != nil {
			return err
		}
		c.out.P("started %s in %s", pkg, render.Dur(took))
		return nil
	}
	if s := app.Find(c.paths.State, cl.Serial, p.Root); s != nil {
		if !c.has("rebuild") {
			c.out.P("already running for %s: pid %d, up %s, %d reloads; adbmap reload | restart | stop | run --rebuild", c.name(cl.Serial), s.PID, render.Dur(time.Since(s.Started)), s.Reloads)
			if ch := app.NativeChanges(p.Root, firstTime(s.Ready, s.Started)); len(ch) > 0 {
				c.out.P("native files changed since it started (%s): a reload will not apply them, run --rebuild", strings.Join(ch, ", "))
			}
			return nil
		}
		app.Stop(s)
		c.out.P("stopped the previous run")
	}
	start := time.Now()
	extra := c.pass
	if c.has("profile") {
		extra = append([]string{"--profile"}, extra...)
	}
	s, err := app.Start(c.paths.State, p, cl.Serial, pkg, extra, c.dur("timeout", 15*time.Minute))
	if err != nil {
		return err
	}
	c.out.P("flutter run on %s: app running in %s (built for this device's ABI only)", c.name(cl.Serial), render.Dur(time.Since(start)))
	c.out.P("vm service %s", s.VMService)
	if s.DevTools != "" {
		c.out.P("devtools %s", s.DevTools)
	}
	c.out.P("log %s", config.Short(s.Log))
	if c.has("profile") {
		c.out.P("profile build: no hot reload; DevTools above has the CPU profiler and timeline; adbmap stop ends it")
	} else {
		c.out.P("next: edit Dart, then adbmap reload (about a second); adbmap restart resets state; adbmap stop ends it")
	}
	return nil
}

func (c *ctx) session() (*app.Session, adb.Client, error) {
	cl, err := c.device()
	if err != nil {
		return nil, cl, err
	}
	root := ""
	if c.proj != nil {
		root = c.proj.Root
	}
	s := app.Find(c.paths.State, cl.Serial, root)
	if s == nil {
		s = app.Find(c.paths.State, cl.Serial, "")
	}
	if s == nil {
		return nil, cl, fmt.Errorf("no flutter run held for %s; adbmap run starts one", c.name(cl.Serial))
	}
	return s, cl, nil
}

func cmdReload(c *ctx) error { return c.signal(false) }

func cmdRestart(c *ctx) error { return c.signal(true) }

func (c *ctx) signal(restart bool) error {
	if c.proj != nil && c.proj.Kind == "gradle" {
		return cmdRun(c)
	}
	s, _, err := c.session()
	if err != nil {
		return err
	}
	for _, a := range s.Args {
		if a == "--profile" || a == "--release" {
			return fmt.Errorf("this flutter run is a %s build, which has no hot reload: adbmap stop, then adbmap run %s again", strings.TrimPrefix(a, "--"), a)
		}
	}
	if ch := app.NativeChanges(s.Root, firstTime(s.Ready, s.Started)); len(ch) > 0 {
		c.out.P("note: native files changed since the run started (%s); a reload will not apply them: adbmap run --rebuild", strings.Join(ch, ", "))
	}
	text, took, err := app.Signal(c.paths.State, s, restart)
	what := "hot reload"
	if restart {
		what = "hot restart"
	}
	if err != nil {
		c.out.P("%s %s after %s", what, err, render.Dur(took))
		if text != "" {
			c.out.P("%s", text)
		}
		return fmt.Errorf("%s did not apply", what)
	}
	c.out.P("%s in %s", what, render.Dur(took))
	if text != "" {
		c.out.P("%s", text)
	}
	return nil
}

func cmdStop(c *ctx) error {
	s, _, err := c.session()
	if err != nil {
		return err
	}
	app.Stop(s)
	c.out.P("flutter run on %s stopped after %s (the app stays installed)", c.name(s.Serial), render.Dur(time.Since(s.Started)))
	return nil
}

func cmdRuns(c *ctx) error {
	ss := app.Sessions(c.paths.State)
	if len(ss) == 0 {
		c.out.P("no flutter run held")
		return nil
	}
	for _, s := range ss {
		c.out.P("%s on %s: pid %d, up %s, %d reloads, %d restarts, log %s", config.Short(s.Root), c.name(s.Serial), s.PID,
			render.Dur(time.Since(s.Started)), s.Reloads, s.Restarts, config.Short(s.Log))
	}
	return nil
}

func firstTime(a, b time.Time) time.Time {
	if !a.IsZero() {
		return a
	}
	return b
}
