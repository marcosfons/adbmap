package cli

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/app"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/device"
	"github.com/marcosfons/adbmap/internal/emu"
	"github.com/marcosfons/adbmap/internal/host"
	"github.com/marcosfons/adbmap/internal/render"
	"github.com/marcosfons/adbmap/internal/storage"
)

func overview(c *ctx) error {
	home, _ := os.UserHomeDir()
	var (
		h     host.Info
		tools host.Tools
		avds  []*emu.AVD
		orph  []string
		wg    sync.WaitGroup
	)
	devs := c.devices()
	facts := make([]*device.Facts, len(devs))
	installed := make([]string, len(devs))
	pkgs := projectPackages(c)
	wg.Add(3)
	go func() { defer wg.Done(); h = host.Read(home) }()
	go func() { defer wg.Done(); tools = host.ReadTools(c.cfg.SDK) }()
	go func() { defer wg.Done(); avds, orph = emu.List(c.adb) }()
	for i, d := range devs {
		if d.State != "device" {
			continue
		}
		wg.Add(1)
		go func(i int, serial string) {
			defer wg.Done()
			facts[i], _ = device.Read(adb.Client{Adb: c.adb, Serial: serial}, false)
		}(i, d.Serial)
		if len(pkgs) > 0 {
			wg.Add(1)
			go func(i int, serial string) {
				defer wg.Done()
				installed[i] = device.Versions(adb.Client{Adb: c.adb, Serial: serial}, pkgs)
			}(i, d.Serial)
		}
	}
	wg.Wait()

	c.out.P("host     %s, %d cores - RAM %s free of %s - load %.1f - disk %s free of %s", firstOf(h.Model, "this machine"), h.Cores,
		render.Bytes(h.MemFree), render.Bytes(h.MemTotal), h.Load1, render.Bytes(h.DiskFree), render.Bytes(h.DiskTotal))
	var tl []string
	for _, t := range [][2]string{{"adb", tools.ADB}, {"emulator", tools.Emulator}, {"cmdline-tools", tools.CmdlineTools},
		{"android cli", tools.AndroidCLI}, {"studio", tools.Studio}, {"scrcpy", tools.Scrcpy}, {"mitmproxy", tools.Mitmproxy}, {"sqlite3", tools.Sqlite}} {
		switch t[1] {
		case "":
			tl = append(tl, t[0]+" missing")
		case "installed":
			tl = append(tl, t[0])
		default:
			tl = append(tl, t[0]+" "+t[1])
		}
	}
	c.out.P("tools    %s (sdk %s)", strings.Join(tl, ", "), config.Short(c.cfg.SDK))
	if len(devs) == 0 {
		c.out.P("devices  none connected (adbmap emu up starts one)")
	} else {
		c.out.P("devices  %d connected", len(devs))
	}
	running := map[string]emu.Running{}
	for _, a := range avds {
		if a.Running != nil {
			running[a.Running.Serial] = *a.Running
		}
	}
	for i, d := range devs {
		name := firstOf(c.alias(d.Serial), "-")
		if d.State != "device" {
			c.out.P("  %s %s %s: %s", name, d.Serial, d.Transport, d.State)
			continue
		}
		f := facts[i]
		if f == nil {
			c.out.P("  %s %s %s: no answer", name, d.Serial, d.Transport)
			continue
		}
		c.out.P("  %s %s %s - %s", name, d.Serial, d.Transport, f.Line())
		if r, ok := running[d.Serial]; ok {
			mode := "headless"
			if r.Window {
				mode = "window"
			}
			c.out.P("    emulator %s on the host: %s, %.0f%% cpu, %s, up %s", r.AVD, render.Bytes(r.RSS), r.CPU, mode, r.Elapsed)
		}
		if installed[i] != "" {
			c.out.P("    project app %s", installed[i])
		}
		for _, w := range f.Warnings() {
			c.out.P("    ! %s", w)
		}
	}
	var stopped []string
	for _, a := range avds {
		if a.Running == nil {
			stopped = append(stopped, a.Name)
		}
	}
	if len(avds) > 0 {
		c.out.P("avds     %d (%d running); stopped: %s", len(avds), len(running), firstOf(strings.Join(stopped, ", "), "none"))
	}
	if len(orph) > 0 {
		c.out.P("         %d AVD entries point to deleted folders (adbmap clean avd)", len(orph))
	}
	for _, s := range app.Sessions(c.paths.State) {
		c.out.P("run      flutter run %s on %s: up %s, %d reloads, %d restarts", config.Short(s.Root), c.name(s.Serial), render.Dur(time.Since(s.Started)), s.Reloads, s.Restarts)
	}
	if c.proj != nil {
		kind := c.proj.Kind
		if kind == "" {
			kind = "config only"
		}
		c.out.P("project  %s: %s, package %s", config.Short(c.proj.Root), kind, firstOf(c.proj.Package, strings.Join(pkgs, " or "), "unknown"))
	}
	if items, at := storage.Load(c.paths); items != nil {
		var total int64
		for _, it := range items {
			total += it.Size
		}
		p := storage.Candidates(items, nil, false, false, time.Duration(c.cfg.Clean.MaxAgeDays)*24*time.Hour)
		c.out.P("storage  %s of Android files (scanned %s); %s unused: adbmap clean", render.Bytes(total), render.Ago(at), render.Bytes(p.Total))
	} else {
		c.out.P("storage  not scanned yet: adbmap disk")
	}
	c.out.P("next     adbmap dev DEVICE | ui | log | run | emu | disk | help")
	return nil
}

func projectPackages(c *ctx) []string {
	if c.proj == nil {
		return nil
	}
	if c.proj.Package != "" {
		return []string{c.proj.Package}
	}
	if c.proj.AppID == "" {
		return nil
	}
	var p []string
	for _, s := range c.proj.Suffixes {
		p = append(p, c.proj.AppID+s)
	}
	return append(p, c.proj.AppID)
}

func cmdDev(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	f, err := device.Read(cl, true)
	if err != nil {
		return err
	}
	o := c.out
	o.P("%s - %s - Android %s (API %d), build %s", c.name(cl.Serial), strings.TrimSpace(f.Maker+" "+f.Model+" "+f.Name), f.Android, f.SDK, render.Clip(f.Build, 40))
	kind := "phone"
	if f.Emulator {
		kind = "emulator"
	}
	o.P("hardware %s, soc %s, %s, %s, kernel %s", kind, firstOf(f.SoC, "?"), f.ABI, strings.TrimSpace(fmt.Sprintf("%d cores %s", f.Cores, f.Clusters)), f.Kernel)
	swap := ""
	if f.SwapTotal > 0 {
		swap = fmt.Sprintf(", swap %s used of %s", render.Bytes(f.SwapTotal-f.SwapFree), render.Bytes(f.SwapTotal))
	}
	o.P("memory   %s available of %s%s; pressure %.1f%%", render.Bytes(f.MemAvail), render.Bytes(f.MemTotal), swap, f.PSIMem)
	o.P("cpu      pressure %.1f%% (10 s average), load %.1f, %d app processes, %d user apps installed", f.PSICPU, f.Load1, f.Running, f.UserApps)
	st := f.Storage.Kind
	if f.Storage.Vendor+f.Storage.Model != "" {
		st += " " + strings.TrimSpace(f.Storage.Vendor+" "+f.Storage.Model)
	}
	o.P("storage  %s free of %s (%d%% used), %s; io pressure %.1f%%", render.Bytes(f.DataFree), render.Bytes(f.DataTotal), pct(f.DataTotal-f.DataFree, f.DataTotal), firstOf(st, "type unknown"), f.PSIIO)
	if f.WriteKBs > 0 || f.WriteLatency != "" {
		o.P("         recent writes %d KB/s, latency %s", f.WriteKBs, f.WriteLatency)
	}
	if f.Storage.LifeA != "" || f.Storage.EOL != "" {
		o.P("         wear: type A %s, type B %s, pre-EOL %s", firstOf(f.Storage.LifeA, "?"), firstOf(f.Storage.LifeB, "?"), firstOf(f.Storage.EOL, "?"))
	}
	if len(f.Volumes) == 0 {
		o.P("sdcard   none")
	}
	for _, v := range f.Volumes {
		o.P("sdcard   %s %s, %s free of %s %s %s", v.ID, v.State, render.Bytes(v.Free), render.Bytes(v.Total), v.Speed, v.Name)
	}
	if !f.Emulator || f.Battery.Level > 0 {
		o.P("battery  %d%%, %.1fC, %s, health %s, plugged %s; thermal %d", f.Battery.Level, f.Battery.TempC, f.Battery.Status, f.Battery.Health, firstOf(f.Battery.Plugged, "no"), f.Thermal)
	}
	o.P("display  %s at %s dpi, font scale %s", f.Size, f.Density, firstOf(f.FontScale, "1.0"))
	air := "off"
	if f.Airplane == "1" {
		air = "ON"
	}
	o.P("network  airplane mode %s, wifi %s", air, firstOf(f.Wifi, "not connected"))
	o.P("uptime   %s; in front: %s; log buffer %s", render.Dur(f.Uptime), firstOf(f.Focus, "?"), render.Bytes(f.LogBuffer))
	if len(f.Top) > 0 {
		var t []string
		for _, p := range f.Top {
			t = append(t, fmt.Sprintf("%s %s", render.Clip(p.Name, 40), render.Bytes(p.RSS)))
		}
		o.P("top rss  %s", strings.Join(t, ", "))
	}
	for _, w := range f.Warnings() {
		o.P("! %s", w)
	}
	o.P("(read in %s)", render.Dur(f.Took))
	return nil
}

func pct(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	return 100 * a / b
}

func cmdApps(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	filter := strings.Join(c.args, " ")
	ps, err := device.Packages(cl, c.has("all"), filter)
	if err != nil {
		return err
	}
	scope := "third-party"
	if c.has("all") {
		scope = "all"
	}
	c.out.P("%d %s packages on %s%s", len(ps), scope, c.name(cl.Serial), map[bool]string{true: " matching " + filter, false: ""}[filter != ""])
	c.out.Hint = "add a word to filter: adbmap apps WORD"
	c.out.Raw(strings.Join(ps, "\n") + "\n")
	return nil
}

func cmdApp(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	verb := ""
	if len(c.args) > 0 {
		verb = c.args[0]
	}
	if verb != "" && strings.Contains(verb, ".") && c.flags["p"] == "" {
		c.flags["p"] = verb
		c.args = c.args[1:]
		verb = ""
		if len(c.args) > 0 {
			verb = c.args[0]
		}
	}
	a, err := c.app(cl)
	if err != nil {
		return err
	}
	switch verb {
	case "", "info":
		o := c.out
		o.P("%s %s (code %s, target SDK %s) on %s", a.Package, a.Version, a.Code, a.TargetSDK, c.name(cl.Serial))
		dbg := "no"
		if a.Debuggable {
			dbg = "yes (run-as works: db, files)"
		}
		o.P("uid %d (%s), abi %s, debuggable %s", a.UID, a.UIDName(), firstOf(a.ABI, "none (no native code)"), dbg)
		o.P("installed %s, updated %s", a.Installed, a.Updated)
		if len(a.PIDs) > 0 {
			o.P("running pids %s", strings.Join(a.PIDs, " "))
		} else {
			o.P("not running")
		}
		o.P("launcher %s", firstOf(a.Activity, "none"))
		o.P("granted %s", firstOf(strings.Join(a.Permissions, " "), "nothing at runtime"))
		if len(a.Denied) > 0 {
			o.P("denied  %s", strings.Join(a.Denied, " "))
		}
		if out, err := device.AppOp(cl, a.Package, "USE_FULL_SCREEN_INTENT", ""); err == nil {
			if m := regexp.MustCompile(`USE_FULL_SCREEN_INTENT: (\w+)`).FindStringSubmatch(out); m != nil {
				o.P("full-screen intent: %s", m[1])
			}
		}
	case "start":
		took, err := device.Start(cl, a, firstOf(c.flags["activity"], c.projActivity()))
		if err != nil {
			return err
		}
		c.out.P("started %s in %s", a.Package, render.Dur(took))
	case "kill":
		if err := device.Kill(cl, a.Package); err != nil {
			return err
		}
		c.out.P("%s sent to the background and killed as the system would; pushes still reach it", a.Package)
	case "force-stop":
		if err := device.ForceStop(cl, a.Package); err != nil {
			return err
		}
		c.out.P("%s force-stopped: it gets no push or alarm until it is opened again", a.Package)
	case "clear":
		if !c.has("yes") {
			return usage("app clear wipes %s's data and sign-in on %s: add --yes", a.Package, c.name(cl.Serial))
		}
		out, err := device.Clear(cl, a.Package)
		if err != nil {
			return err
		}
		c.out.P("%s: %s", a.Package, strings.TrimSpace(out))
	case "uninstall":
		if !c.has("yes") {
			return usage("app uninstall removes %s and its data from %s: add --yes", a.Package, c.name(cl.Serial))
		}
		out, err := cl.Run(time.Minute, "uninstall", a.Package)
		if err != nil {
			return fmt.Errorf("uninstall %s: %s", a.Package, strings.TrimSpace(string(out)))
		}
		c.out.P("%s uninstalled from %s", a.Package, c.name(cl.Serial))
	case "grant", "revoke":
		if len(c.args) < 2 {
			return usage("adbmap app %s PERMISSION (CAMERA, POST_NOTIFICATIONS, android.permission.X)", verb)
		}
		for _, p := range c.args[1:] {
			if err := device.Permission(cl, a.Package, p, verb == "grant"); err != nil {
				return err
			}
		}
		c.out.P("%s %s", map[string]string{"grant": "granted", "revoke": "revoked"}[verb], strings.Join(c.args[1:], " "))
	case "op":
		if len(c.args) < 2 {
			return usage("adbmap app op OP [allow|deny|default] (OP: USE_FULL_SCREEN_INTENT, SYSTEM_ALERT_WINDOW, ...)")
		}
		mode := ""
		if len(c.args) > 2 {
			mode = c.args[2]
		}
		out, err := device.AppOp(cl, a.Package, c.args[1], mode)
		if err != nil {
			return err
		}
		c.out.P("%s", strings.TrimSpace(out))
	default:
		return usage("adbmap app [PACKAGE] [info|start|kill|force-stop|clear --yes|uninstall --yes|grant P|revoke P|op OP [MODE]]")
	}
	return nil
}

func (c *ctx) projActivity() string {
	if c.proj != nil {
		return c.proj.Activity
	}
	return ""
}
