package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/host"
	"github.com/marcosfons/adbmap/internal/render"
	"github.com/marcosfons/adbmap/internal/sdk"
	"github.com/marcosfons/adbmap/internal/storage"
)

func (c *ctx) scan(fresh bool) ([]storage.Item, time.Time) {
	items, at := storage.Load(c.paths)
	if fresh || items == nil || time.Since(at) > 30*time.Minute {
		unlock, err := config.Lock(c.paths.State + "/disk.lock")
		if err == nil {
			defer unlock()
		}
		items, _ = storage.Scan(c.cfg, c.paths, c.adb)
		at = time.Now()
		storage.Save(c.paths, items)
	}
	return items, at
}

func cmdDisk(c *ctx) error {
	start := time.Now()
	items, at := c.scan(c.has("fresh"))
	want := map[string]bool{}
	for _, a := range c.args {
		want[a] = true
	}
	totals := map[string]int64{}
	var order []string
	var all int64
	for _, it := range items {
		if totals[it.Cat] == 0 {
			order = append(order, it.Cat)
		}
		totals[it.Cat] += it.Size
		all += it.Size
	}
	h := host.Read("/")
	when := "scanned now in " + render.Dur(time.Since(start))
	if time.Since(at) > 5*time.Second {
		when = "scan from " + render.Ago(at) + " (--fresh rescans)"
	}
	c.out.P("%s of Android files; %s free on this disk; %s", render.Bytes(all), render.Bytes(h.DiskFree), when)
	var parts []string
	for _, k := range order {
		parts = append(parts, k+" "+render.Bytes(totals[k]))
	}
	c.out.P("%s", strings.Join(parts, ", "))
	var rows [][]string
	for _, it := range items {
		if len(want) > 0 && !want[it.Cat] || it.Size < 20<<20 && it.Unused == "" && len(want) == 0 {
			continue
		}
		note := ""
		switch {
		case it.Unused != "":
			note = "UNUSED: " + it.Unused
		case it.Regen:
			note = "cache (made again when needed)"
		}
		rows = append(rows, []string{it.Cat, render.Bytes(it.Size), it.Name, note})
	}
	c.out.Table([]string{"what", "size", "item", "note"}, rows)
	p := storage.Candidates(items, nil, false, false, time.Duration(c.cfg.Clean.MaxAgeDays)*24*time.Hour)
	c.out.P("unused: %s in %d items: adbmap clean shows them, adbmap clean --yes deletes them", render.Bytes(p.Total), len(p.Remove))
	if storage.Scheduled() {
		c.out.P("weekly clean is scheduled (adbmap clean --schedule off removes it)")
	} else {
		c.out.P("adbmap clean --schedule weekly keeps the safe part clean on its own")
	}
	return nil
}

func cmdClean(c *ctx) error {
	if s := c.flags["schedule"]; s != "" {
		bin, _ := os.Executable()
		msg, err := storage.Schedule(s != "off", bin, c.paths.State)
		if err != nil {
			return err
		}
		c.out.P("%s", msg)
		return nil
	}
	maxAge := time.Duration(c.cfg.Clean.MaxAgeDays) * 24 * time.Hour
	items, _ := c.scan(c.has("auto") || c.has("yes") || c.has("fresh"))
	p := storage.Candidates(items, c.args, c.has("caches"), c.has("auto"), maxAge)
	if len(p.Remove) == 0 {
		c.out.P("nothing to clean%s", map[bool]string{true: " (--caches also offers caches that are in use but can be made again)", false: ""}[!c.has("caches")])
		return nil
	}
	var rows [][]string
	for _, it := range p.Remove {
		why := it.Unused
		if why == "" {
			why = "cache, made again when needed"
		}
		if it.OldOnly {
			why = fmt.Sprintf("files older than %d days", c.cfg.Clean.MaxAgeDays)
		}
		rows = append(rows, []string{it.Cat, render.Bytes(it.Size), it.Name, why})
	}
	if !c.has("yes") {
		c.out.P("would free %s (dry run; add --yes):", render.Bytes(p.Total))
		c.out.Table(nil, rows)
		c.out.P("limit to categories: adbmap clean sdk gradle studio avd flutter build android adbmap")
		return nil
	}
	freed, errs := storage.Remove(c.cfg.SDK, p, maxAge)
	c.out.Table(nil, rows)
	c.out.P("freed %s; %s free on this disk now", render.Bytes(freed), render.Bytes(host.Read("/").DiskFree))
	for _, e := range errs {
		c.out.P("! %s", e)
	}
	os.Remove(c.paths.State + "/disk.json")
	return nil
}

func cmdSDK(c *ctx) error {
	if len(c.args) > 0 && c.args[0] == "update" {
		ids := c.args[1:]
		if len(ids) == 0 {
			_, ups, _, err := sdk.List(c.cfg.SDK, c.paths.Cache, true)
			if err != nil {
				return err
			}
			for _, u := range ups {
				ids = append(ids, u.ID)
			}
		}
		if len(ids) == 0 {
			c.out.P("everything is current")
			return nil
		}
		out, err := sdk.Install(c.cfg.SDK, ids)
		c.out.P("%s", out)
		os.Remove(c.paths.Cache + "/sdk-list.txt")
		return err
	}
	inst, ups, at, err := sdk.List(c.cfg.SDK, c.paths.Cache, c.has("refresh"))
	if err != nil {
		return err
	}
	c.out.P("sdk %s: %d packages (list from %s; --refresh asks again)", config.Short(c.cfg.SDK), len(inst), render.Ago(at))
	var rows [][]string
	for _, p := range inst {
		rows = append(rows, []string{p.ID, p.Installed, p.Available})
	}
	c.out.Table([]string{"package", "installed", "update"}, rows)
	if len(ups) == 0 {
		c.out.P("no updates")
	} else {
		var u []string
		for _, p := range ups {
			u = append(u, p.ID)
		}
		c.out.P("updates: %s (adbmap sdk update [ID...])", strings.Join(u, " "))
	}
	if cli := host.AndroidCLI(c.cfg.SDK); cli != "" {
		v, newer := sdk.CLIInfo(cli)
		line := "android cli " + v
		if newer != "" {
			line += ", " + newer + " is out"
			if t := sdk.CLIPublished(); !t.IsZero() {
				line += fmt.Sprintf(" (published %s, %s; update: android update)", t.Format("2006-01-02"), render.Ago(t))
			}
		}
		c.out.P("%s", line)
	} else {
		c.out.P("android cli missing: https://developer.android.com/tools/agents/android-cli/download (adbmap uses it for fast layout reads and delta installs)")
	}
	if v := host.StudioVersion(); v != "" {
		line := "android studio " + v
		if l := sdk.StudioLatest(); l != "" && !strings.HasPrefix(l, v) {
			line += ", Homebrew offers " + l + " (brew upgrade --cask android-studio, or Studio's own updater)"
		}
		c.out.P("%s", line)
	}
	c.out.P("unused packages and caches: adbmap disk")
	return nil
}

func cmdConfig(c *ctx) error {
	f := c.paths.ConfigFile()
	if _, err := os.Stat(f); err != nil {
		c.out.P("no config yet at %s; every key is optional:", config.Short(f))
	} else {
		c.out.P("config %s; cache %s; state %s", config.Short(f), config.Short(c.paths.Cache), config.Short(c.paths.State))
	}
	c.out.P("sdk %s, %d device aliases, roots %s", config.Short(c.cfg.SDK), len(c.cfg.Devices), strings.Join(shortAll(c.cfg.Roots), " "))
	if c.proj != nil {
		c.out.P("project %s (%s), package %s, .adbmap.toml %s", config.Short(c.proj.Root), c.proj.Kind, firstOf(c.proj.Package, c.proj.AppID+" "+strings.Join(c.proj.Suffixes, " ")), firstOf(config.Short(c.proj.File), "none"))
	}
	c.out.Raw(config.Example)
	return nil
}

func shortAll(ps []string) []string {
	var out []string
	for _, p := range ps {
		out = append(out, config.Short(p))
	}
	return out
}

func cmdVersion(c *ctx) error {
	c.out.P("adbmap %s", Version)
	return nil
}
