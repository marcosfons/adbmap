package cli

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/emu"
	"github.com/marcosfons/adbmap/internal/host"
	"github.com/marcosfons/adbmap/internal/render"
)

func cmdEmu(c *ctx) error {
	verb := ""
	if len(c.args) > 0 {
		verb = c.args[0]
	}
	avds, orphans := emu.List(c.adb)
	find := func(name string) (*emu.AVD, error) {
		if name == "" {
			name = c.cfg.Emulator.AVD
			if len(avds) == 1 {
				name = avds[0].Name
			}
		}
		for _, a := range avds {
			if a.Name == name || a.Running != nil && a.Running.Serial == name {
				return a, nil
			}
		}
		var names []string
		for _, a := range avds {
			names = append(names, a.Name)
		}
		return nil, fmt.Errorf("no AVD %q (have: %s); adbmap emu create %s makes it", name, firstOf(strings.Join(names, ", "), "none"), name)
	}
	arg := func(i int) string {
		if len(c.args) > i {
			return c.args[i]
		}
		return ""
	}
	switch verb {
	case "", "list":
		if len(avds) == 0 {
			c.out.P("no AVDs; adbmap emu create makes one from the config (%s)", c.cfg.Emulator.Image)
		}
		h := host.Read("/")
		for _, a := range avds {
			state := "stopped"
			if r := a.Running; r != nil {
				mode := "headless"
				if r.Window {
					mode = "window"
				}
				state = fmt.Sprintf("running as %s, %s, host %s %.0f%% cpu, up %s", r.Serial, mode, render.Bytes(r.RSS), r.CPU, r.Elapsed)
			}
			c.out.P("%s - %s, %d MB, %s - %s", a.Name, a.Image, a.RAM, a.Display, state)
			for _, s := range a.Snapshots {
				c.out.P("  snapshot %s %s, saved %s", s.Name, render.Bytes(s.Size), render.Ago(s.When))
			}
		}
		for _, o := range orphans {
			c.out.P("orphan entry %s (its folder is gone; adbmap clean avd --yes removes it)", config.Short(o))
		}
		c.out.P("host free memory %s; each emulator takes its RAM plus ~700 MB", render.Bytes(h.MemFree))
		return nil
	case "up":
		a, err := find(arg(1))
		if err != nil {
			return err
		}
		o := emu.UpOptions{Window: c.has("window") || c.cfg.Emulator.Window, Cold: c.has("cold"), Wipe: c.has("wipe"), Force: c.has("force"),
			Snapshot: c.flags["snapshot"], Port: c.num("port", 0), ReadOnly: c.has("read-only"), Extra: c.pass}
		if c.has("headless") {
			o.Window = false
		}
		r, err := emu.Up(c.cfg.SDK, c.adb, c.paths.State, a, c.cfg.Emulator, o)
		if err != nil {
			return err
		}
		if r.Boot == "already running" {
			c.out.P("%s already running as %s", a.Name, r.Serial)
			return nil
		}
		c.out.P("%s up as %s in %s (%s)", a.Name, r.Serial, render.Dur(r.Took), r.Boot)
		if r.Setup != "" {
			c.out.P("  %s", r.Setup)
		}
		for _, w := range r.Warnings {
			c.out.P("  emulator: %s", render.Clip(w, 200))
		}
		if strings.HasPrefix(r.Boot, "cold (") && r.Setup == "" {
			c.out.P("  the snapshot did not load; once the device is ready: adbmap emu snap save %s", c.cfg.Emulator.Snapshot)
		}
		c.out.P("log %s", config.Short(r.Log))
		return nil
	case "down":
		var targets []*emu.AVD
		for _, a := range avds {
			if a.Running != nil && (c.has("all") || arg(1) == "" || arg(1) == a.Name || arg(1) == a.Running.Serial) {
				targets = append(targets, a)
			}
		}
		if len(targets) == 0 {
			c.out.P("no running emulator matches")
			return nil
		}
		if len(targets) > 1 && !c.has("all") {
			return usage("several emulators run; name one or --all")
		}
		for _, a := range targets {
			took, err := emu.Down(c.adb, a.Running.Serial, a.Running.PID)
			if err != nil {
				return err
			}
			c.out.P("%s (%s) stopped in %s", a.Name, a.Running.Serial, render.Dur(took))
		}
		return nil
	case "snap", "snapshot":
		sub, name := arg(1), arg(2)
		var run *emu.AVD
		for _, a := range avds {
			if a.Running != nil && (c.devWord == "" || c.devWord == a.Name || c.devWord == a.Running.Serial || c.resolve(c.devWord) == a.Running.Serial) {
				run = a
			}
		}
		if run == nil {
			return fmt.Errorf("no running emulator for snapshots; adbmap emu up first")
		}
		switch sub {
		case "", "list":
			out, err := emu.Snap(c.adb, run.Running.Serial, "list", "")
			if err != nil {
				return err
			}
			c.out.P("%s", firstOf(out, "no snapshots"))
		case "save", "load", "rm", "delete":
			if name == "" {
				return usage("adbmap emu snap %s NAME", sub)
			}
			v := sub
			if v == "rm" {
				v = "delete"
			}
			start := time.Now()
			if _, err := emu.Snap(c.adb, run.Running.Serial, v, name); err != nil {
				return err
			}
			c.out.P("snapshot %s: %s on %s in %s", name, v, run.Name, render.Dur(time.Since(start)))
			if v == "save" {
				c.out.P("boot into it with: adbmap emu up %s --snapshot %s (never saves over it)", run.Name, name)
			}
		default:
			return usage("adbmap emu snap [list|save NAME|load NAME|rm NAME]")
		}
		return nil
	case "create":
		name := firstOf(arg(1), c.cfg.Emulator.AVD)
		cfg := c.cfg.Emulator
		if img := c.flags["image"]; img != "" {
			cfg.Image = img
		}
		out, err := emu.Create(c.cfg.SDK, name, cfg)
		if err != nil {
			return err
		}
		c.out.Raw(out)
		c.out.P("first boot is cold: adbmap emu up %s", name)
		return nil
	case "res":
		w, e1 := strconv.Atoi(arg(1))
		h, e2 := strconv.Atoi(arg(2))
		d, e3 := strconv.Atoi(arg(3))
		if e1 != nil || e2 != nil || e3 != nil || d == 0 {
			return usage("adbmap emu res WIDTH HEIGHT DPI [AVD] (540 1200 240 is 360x800 dp; keep dpi near width/3 for 360 dp wide)")
		}
		a, err := find(arg(4))
		if err != nil {
			return err
		}
		if err := emu.SetConfig(a.Name, map[string]string{"hw.lcd.width": arg(1), "hw.lcd.height": arg(2), "hw.lcd.density": arg(3)}); err != nil {
			return err
		}
		c.out.P("%s display %dx%d at %d dpi (%dx%d dp) from its next boot; that boot is cold, set up and saved as %s again", a.Name, w, h, d, w*160/d, h*160/d, c.cfg.Emulator.Snapshot)
		if a.Running != nil {
			c.out.P("it runs now: adbmap emu down %s, then adbmap emu up %s", a.Name, a.Name)
		}
		return nil
	case "camera":
		src := arg(1)
		if src != "webcam0" && src != "emulated" && src != "virtualscene" && src != "none" {
			return usage("adbmap emu camera webcam0|emulated|virtualscene|none [AVD] (webcam0: this computer's camera, to scan a real QR code)")
		}
		a, err := find(arg(2))
		if err != nil {
			return err
		}
		if err := emu.SetConfig(a.Name, map[string]string{"hw.camera.back": src}); err != nil {
			return err
		}
		c.out.P("%s back camera %s from its next boot", a.Name, src)
		if a.Running != nil {
			c.out.P("it runs now: adbmap emu down %s, then adbmap emu up %s", a.Name, a.Name)
		}
		return nil
	case "rm", "delete":
		a, err := find(arg(1))
		if err != nil {
			return err
		}
		if a.Running != nil {
			return fmt.Errorf("%s is running; adbmap emu down %s first", a.Name, a.Name)
		}
		if !c.has("yes") {
			return usage("deleting %s removes its data (%s): add --yes", a.Name, config.Short(a.Dir))
		}
		out, err := exec.Command(filepath.Join(c.cfg.SDK, "cmdline-tools", "latest", "bin", "avdmanager"), "delete", "avd", "-n", a.Name).CombinedOutput()
		if err != nil {
			return fmt.Errorf("avdmanager: %s", strings.TrimSpace(string(out)))
		}
		c.out.P("deleted %s", a.Name)
		return nil
	}
	return usage("adbmap emu [list|up [AVD] [--window --cold --wipe --snapshot N --force]|down [AVD|--all]|snap list|save N|load N|rm N|create [NAME] [--image ID]|res W H DPI [AVD]|camera webcam0|emulated [AVD]|rm AVD --yes]")
}
