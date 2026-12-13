package storage

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/emu"
	"github.com/marcosfons/adbmap/internal/host"
)

type Item struct {
	Cat     string    `json:"cat"`
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	Touched time.Time `json:"touched"`
	Unused  string    `json:"unused,omitempty"`
	Regen   bool      `json:"regen,omitempty"`
	Auto    bool      `json:"auto,omitempty"`
	SDKPkg  string    `json:"sdk_pkg,omitempty"`
	OldOnly bool      `json:"old_only,omitempty"`
}

type Usage struct {
	Gradle    map[string]bool // gradle-9.5.0-bin
	GradleVer map[string]bool // 9.5.0
	NDK       map[string]bool
	Flutter   map[string]bool
	Builds    []string
	Projects  int
}

var (
	reDist = regexp.MustCompile(`gradle-([\d.]+)-(bin|all)\.zip`)
	reNDK  = regexp.MustCompile(`ndkVersion\s*[=:]?\s*["']([\d.]+)["']`)
	reFvm  = regexp.MustCompile(`"flutter"\s*:\s*"([^"]+)"`)
)

var skipWalk = map[string]bool{"node_modules": true, ".git": true, ".dart_tool": true, "Pods": true, ".pub-cache": true,
	"vendor": true, "venv": true, ".venv": true, "target": true, "dist": true, ".next": true, ".cache": true, "Library": true}

// ScanUsage walks the roots for what projects pin. Depth is capped: projects sit near the top.
func ScanUsage(roots []string) Usage {
	u := Usage{Gradle: map[string]bool{}, GradleVer: map[string]bool{}, NDK: map[string]bool{}, Flutter: map[string]bool{}}
	for _, root := range roots {
		base := strings.Count(root, string(os.PathSeparator))
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if skipWalk[d.Name()] || strings.Count(p, string(os.PathSeparator))-base > 7 {
					return filepath.SkipDir
				}
				if d.Name() == "build" {
					parent := filepath.Dir(p)
					if exists(filepath.Join(parent, "pubspec.yaml")) || exists(filepath.Join(parent, "build.gradle")) || exists(filepath.Join(parent, "build.gradle.kts")) {
						u.Builds = append(u.Builds, p)
					}
					return filepath.SkipDir
				}
				return nil
			}
			switch d.Name() {
			case "gradle-wrapper.properties":
				if b, err := os.ReadFile(p); err == nil {
					if m := reDist.FindStringSubmatch(string(b)); m != nil {
						u.Gradle["gradle-"+m[1]+"-"+m[2]] = true
						u.GradleVer[m[1]] = true
						u.Projects++
					}
				}
			case "build.gradle", "build.gradle.kts", "FlutterExtension.kt":
				if b, err := os.ReadFile(p); err == nil {
					for _, m := range reNDK.FindAllStringSubmatch(string(b), -1) {
						u.NDK[m[1]] = true
					}
				}
			case ".fvmrc":
				if b, err := os.ReadFile(p); err == nil {
					if m := reFvm.FindStringSubmatch(string(b)); m != nil {
						u.Flutter[m[1]] = true
					}
				}
			}
			return nil
		})
	}
	// Flutter SDKs choose the NDK of the apps built with them.
	home, _ := os.UserHomeDir()
	sdks, _ := filepath.Glob(filepath.Join(home, "fvm", "versions", "*", "packages", "flutter_tools", "gradle", "src", "main", "kotlin", "FlutterExtension.kt"))
	if fl, err := exec.LookPath("flutter"); err == nil {
		real, _ := filepath.EvalSymlinks(fl)
		sdks = append(sdks, filepath.Join(filepath.Dir(filepath.Dir(real)), "packages", "flutter_tools", "gradle", "src", "main", "kotlin", "FlutterExtension.kt"))
	}
	for _, f := range sdks {
		if b, err := os.ReadFile(f); err == nil {
			if m := regexp.MustCompile(`ndkVersion: String = "([\d.]+)"`).FindStringSubmatch(string(b)); m != nil {
				u.NDK[m[1]] = true
			}
		}
	}
	if t, err := os.Readlink(filepath.Join(home, "fvm", "default")); err == nil {
		u.Flutter[filepath.Base(t)] = true
	}
	return u
}

// Scan lists everything Android work keeps on disk, sized, with what is unused and why.
func Scan(cfg *config.Config, paths config.Paths, adbBin string) ([]Item, Usage) {
	home, _ := os.UserHomeDir()
	u := ScanUsage(cfg.Roots)
	maxAge := time.Duration(cfg.Clean.MaxAgeDays) * 24 * time.Hour
	var items []Item
	add := func(it Item) {
		if _, err := os.Stat(it.Path); err == nil && !kept(cfg, it.Path) {
			items = append(items, it)
		}
	}
	sdk := cfg.SDK
	avds, orphans := emu.List(adbBin)
	images := map[string]bool{}
	for _, a := range avds {
		images[a.Image] = true
	}
	for _, d := range []string{"platform-tools", "emulator", "cmdline-tools/latest", "skins", "extras"} {
		add(Item{Cat: "sdk", Name: d, Path: filepath.Join(sdk, d)})
	}
	newestBT := newest(filepath.Join(sdk, "build-tools"))
	for _, group := range []string{"build-tools", "platforms", "ndk", "cmake", "sources"} {
		entries, _ := os.ReadDir(filepath.Join(sdk, group))
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			it := Item{Cat: "sdk", Name: group + "/" + e.Name(), Path: filepath.Join(sdk, group, e.Name()), SDKPkg: group + ";" + e.Name()}
			switch group {
			case "ndk":
				if !u.NDK[e.Name()] {
					it.Unused = "no Flutter SDK or project here pins this NDK"
				}
			case "build-tools":
				if e.Name() != newestBT {
					it.Unused = "older build-tools; Gradle downloads the one a project asks for"
				}
			case "sources":
				it.Regen = true
			}
			add(it)
		}
	}
	imgs, _ := filepath.Glob(filepath.Join(sdk, "system-images", "*", "*", "*"))
	for _, p := range imgs {
		rel, _ := filepath.Rel(filepath.Join(sdk, "system-images"), p)
		it := Item{Cat: "sdk", Name: "system-images/" + rel, Path: p, SDKPkg: "system-images;" + strings.ReplaceAll(rel, string(os.PathSeparator), ";")}
		if !images[rel] {
			it.Unused = "no AVD uses this image"
		}
		add(it)
	}
	for _, a := range avds {
		for _, s := range a.Snapshots {
			it := Item{Cat: "avd", Name: a.Name + " snapshot " + s.Name, Path: filepath.Join(a.Dir, "snapshots", s.Name), Regen: true}
			if s.Name == "default_boot" && cfg.Emulator.Snapshot != "none" && a.HasSnapshot(cfg.Emulator.Snapshot) {
				it.Unused = "quickboot state saved on exit; adbmap boots from " + cfg.Emulator.Snapshot + " and never saves it"
			}
			if a.Running != nil {
				it.Regen, it.Unused = false, ""
			}
			add(it)
		}
		add(Item{Cat: "avd", Name: a.Name + " (data and disks)", Path: a.Dir})
	}
	for _, o := range orphans {
		add(Item{Cat: "avd", Name: filepath.Base(o) + " (no AVD folder)", Path: o, Unused: "points to a deleted AVD", Auto: true})
	}
	gh := filepath.Join(home, ".gradle")
	vers, _ := os.ReadDir(filepath.Join(gh, "caches"))
	for _, e := range vers {
		p := filepath.Join(gh, "caches", e.Name())
		switch {
		case regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`).MatchString(e.Name()):
			it := Item{Cat: "gradle", Name: "caches/" + e.Name(), Path: p, Regen: true}
			if !u.GradleVer[e.Name()] {
				it.Unused, it.Auto = "no project here uses Gradle "+e.Name(), true
			}
			add(it)
		case e.Name() == "build-cache-1" || e.Name() == "modules-2" || strings.HasPrefix(e.Name(), "transforms-") || strings.HasPrefix(e.Name(), "jars-"):
			add(Item{Cat: "gradle", Name: "caches/" + e.Name(), Path: p, Regen: true})
		}
	}
	dists, _ := os.ReadDir(filepath.Join(gh, "wrapper", "dists"))
	for _, e := range dists {
		if !e.IsDir() {
			continue
		}
		it := Item{Cat: "gradle", Name: "wrapper/" + e.Name(), Path: filepath.Join(gh, "wrapper", "dists", e.Name()), Regen: true}
		if !u.Gradle[e.Name()] {
			it.Unused, it.Auto = "no project's wrapper downloads this distribution", true
		}
		add(it)
	}
	daemons, _ := os.ReadDir(filepath.Join(gh, "daemon"))
	for _, e := range daemons {
		if !e.IsDir() {
			continue
		}
		it := Item{Cat: "gradle", Name: "daemon logs " + e.Name(), Path: filepath.Join(gh, "daemon", e.Name()), Regen: true, Auto: true}
		if !u.GradleVer[e.Name()] {
			it.Unused = "logs of a Gradle version no project uses"
		}
		add(it)
	}
	fvms, _ := os.ReadDir(filepath.Join(home, "fvm", "versions"))
	for _, e := range fvms {
		it := Item{Cat: "flutter", Name: "fvm " + e.Name(), Path: filepath.Join(home, "fvm", "versions", e.Name()), Regen: true}
		if !u.Flutter[e.Name()] {
			it.Unused = "no .fvmrc here pins it and it is not fvm's global"
		}
		add(it)
	}
	add(Item{Cat: "flutter", Name: "pub cache", Path: filepath.Join(home, ".pub-cache"), Regen: true})
	for _, b := range u.Builds {
		it := Item{Cat: "build", Name: config.Short(b), Path: b, Regen: true, Touched: touched(b)}
		if !it.Touched.IsZero() && time.Since(it.Touched) > maxAge {
			it.Unused = "not built for " + strconv.Itoa(int(time.Since(it.Touched).Hours()/24)) + " days"
		}
		add(it)
	}
	cur := host.StudioVersion()
	for _, base := range studioDirs(home) {
		dirs, _ := filepath.Glob(filepath.Join(base.dir, "AndroidStudio*"))
		sort.Strings(dirs)
		// A new Studio imports the previous version's settings on its first launch: until its own
		// folder exists, the newest older one is still needed.
		migrated := exists(filepath.Join(base.dir, "AndroidStudio"+cur))
		for i, d := range dirs {
			it := Item{Cat: "studio", Name: base.kind + " " + filepath.Base(d), Path: d, Regen: base.kind != "settings", Auto: true}
			old := cur != "" && strings.TrimPrefix(filepath.Base(d), "AndroidStudio") != cur
			switch {
			case old && (migrated || base.kind != "settings" || i < len(dirs)-1):
				it.Unused = "Android Studio " + cur + " is installed; this is an older version's"
			default:
				it.Auto = false
			}
			add(it)
		}
	}
	add(Item{Cat: "android", Name: "~/.android/cache", Path: filepath.Join(home, ".android", "cache"), Regen: true, Auto: true})
	add(Item{Cat: "android", Name: "emulator temp and crash reports", Path: filepath.Join(os.TempDir(), "android-"+os.Getenv("USER")), Regen: true, Auto: true})
	if runtime.GOOS == "darwin" {
		add(Item{Cat: "android", Name: "emulator temp and crash reports", Path: "/tmp/android-" + os.Getenv("USER"), Regen: true, Auto: true})
	}
	subs, _ := os.ReadDir(paths.Cache)
	for _, e := range subs {
		if e.IsDir() {
			add(Item{Cat: "adbmap", Name: "cache/" + e.Name() + " older than " + strconv.Itoa(cfg.Clean.MaxAgeDays) + "d", Path: filepath.Join(paths.Cache, e.Name()), Regen: true, Auto: true, OldOnly: true})
		}
	}
	items = dedupe(items)
	sizes(items)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Cat != items[j].Cat {
			return items[i].Cat < items[j].Cat
		}
		return items[i].Size > items[j].Size
	})
	return items, u
}

type dirKind struct{ kind, dir string }

func studioDirs(home string) []dirKind {
	if runtime.GOOS == "darwin" {
		return []dirKind{{"settings", filepath.Join(home, "Library/Application Support/Google")},
			{"caches", filepath.Join(home, "Library/Caches/Google")}, {"logs", filepath.Join(home, "Library/Logs/Google")}}
	}
	return []dirKind{{"settings", filepath.Join(home, ".config/Google")}, {"caches", filepath.Join(home, ".cache/Google")},
		{"data", filepath.Join(home, ".local/share/Google")}}
}

func kept(cfg *config.Config, p string) bool {
	for _, k := range cfg.Clean.Keep {
		if strings.HasPrefix(p, config.Expand(k)) {
			return true
		}
	}
	return false
}

func dedupe(items []Item) []Item {
	seen := map[string]bool{}
	var out []Item
	for _, it := range items {
		real, err := filepath.EvalSymlinks(it.Path)
		if err != nil {
			real = it.Path
		}
		if !seen[real] {
			seen[real] = true
			out = append(out, it)
		}
	}
	return out
}

// sizes runs du over the items in parallel; du knows hard links and sparse files better than a walk.
func sizes(items []Item) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range items {
		wg.Add(1)
		sem <- struct{}{}
		go func(it *Item) {
			defer wg.Done()
			defer func() { <-sem }()
			out, err := exec.Command("du", "-sk", it.Path).Output()
			if err == nil {
				if f := strings.Fields(string(out)); len(f) > 0 {
					n, _ := strconv.ParseInt(f[0], 10, 64)
					it.Size = n * 1024
				}
			}
			if it.Touched.IsZero() {
				if fi, err := os.Stat(it.Path); err == nil {
					it.Touched = fi.ModTime()
				}
			}
		}(&items[i])
	}
	wg.Wait()
}

func touched(dir string) time.Time {
	var t time.Time
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.ModTime().After(t) {
			t = fi.ModTime()
		}
	}
	return t
}

func newest(dir string) string {
	entries, _ := os.ReadDir(dir)
	best := ""
	for _, e := range entries {
		if e.IsDir() && versionLess(best, e.Name()) {
			best = e.Name()
		}
	}
	return best
}

func versionLess(a, b string) bool {
	if a == "" {
		return true
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

type saved struct {
	At    time.Time `json:"at"`
	Items []Item    `json:"items"`
}

func cacheFile(paths config.Paths) string { return filepath.Join(paths.State, "disk.json") }

func Save(paths config.Paths, items []Item) {
	b, _ := json.Marshal(saved{At: time.Now(), Items: items})
	config.WriteAtomic(cacheFile(paths), b)
}

func Load(paths config.Paths) ([]Item, time.Time) {
	var s saved
	b, err := os.ReadFile(cacheFile(paths))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return nil, time.Time{}
	}
	return s.Items, s.At
}

type Plan struct {
	Remove []Item
	Total  int64
}

// Candidates picks what clean offers: unused items, plus stale caches with caches=true, and only
// the safe set with auto=true.
func Candidates(items []Item, cats []string, caches, auto bool, maxAge time.Duration) Plan {
	want := map[string]bool{}
	for _, c := range cats {
		want[c] = true
	}
	var p Plan
	for _, it := range items {
		if len(want) > 0 && !want[it.Cat] {
			continue
		}
		ok := it.Unused != "" || it.OldOnly
		if caches && it.Regen && !it.OldOnly && it.Cat != "avd" {
			ok = true
		}
		if it.Cat == "build" && !caches && it.Unused == "" {
			ok = false
		}
		if auto && !it.Auto {
			ok = false
		}
		if !ok || it.Size == 0 {
			continue
		}
		if it.OldOnly {
			it.Size = oldBytes(it.Path, maxAge)
			if it.Size == 0 {
				continue
			}
		}
		p.Remove = append(p.Remove, it)
		p.Total += it.Size
	}
	return p
}

func oldBytes(dir string, maxAge time.Duration) int64 {
	var n int64
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil && time.Since(fi.ModTime()) > maxAge {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// Remove deletes a plan. SDK packages go through sdkmanager so its records stay true.
func Remove(sdk string, p Plan, maxAge time.Duration) (freed int64, errs []string) {
	var pkgs []string
	for _, it := range p.Remove {
		switch {
		case it.SDKPkg != "":
			pkgs = append(pkgs, it.SDKPkg)
			freed += it.Size
		case it.OldOnly:
			filepath.WalkDir(it.Path, func(f string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if fi, err := d.Info(); err == nil && time.Since(fi.ModTime()) > maxAge {
						if os.Remove(f) == nil {
							freed += fi.Size()
						}
					}
				}
				return nil
			})
		default:
			if err := os.RemoveAll(it.Path); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", config.Short(it.Path), err))
			} else {
				freed += it.Size
			}
		}
	}
	if len(pkgs) > 0 {
		sm := filepath.Join(sdk, "cmdline-tools", "latest", "bin", "sdkmanager")
		if out, err := exec.Command(sm, append([]string{"--uninstall"}, pkgs...)...).CombinedOutput(); err != nil {
			errs = append(errs, "sdkmanager: "+strings.TrimSpace(string(out)))
		}
	}
	return freed, errs
}

const label = "com.github.marcosfons.adbmap.clean"

// Schedule installs (or removes) a weekly `adbmap clean --auto --yes` as a launchd agent.
func Schedule(on bool, bin, state string) (string, error) {
	if runtime.GOOS != "darwin" {
		if on {
			return "add to crontab -e:  0 10 * * 1 " + bin + " clean --auto --yes >> " + filepath.Join(state, "clean.log") + " 2>&1", nil
		}
		return "remove the adbmap line from crontab -e", nil
	}
	home, _ := os.UserHomeDir()
	plist := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	uid := strconv.Itoa(os.Getuid())
	exec.Command("launchctl", "bootout", "gui/"+uid+"/"+label).Run()
	if !on {
		os.Remove(plist)
		return "weekly clean removed", nil
	}
	log := filepath.Join(state, "clean.log")
	body := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + label + `</string>
<key>ProgramArguments</key><array><string>` + bin + `</string><string>clean</string><string>--auto</string><string>--yes</string></array>
<key>StartCalendarInterval</key><dict><key>Weekday</key><integer>1</integer><key>Hour</key><integer>10</integer><key>Minute</key><integer>0</integer></dict>
<key>StandardOutPath</key><string>` + log + `</string><key>StandardErrorPath</key><string>` + log + `</string>
<key>LowPriorityIO</key><true/><key>Nice</key><integer>10</integer>
</dict></plist>
`
	os.MkdirAll(filepath.Dir(plist), 0o755)
	if err := os.WriteFile(plist, []byte(body), 0o644); err != nil {
		return "", err
	}
	if out, err := exec.Command("launchctl", "bootstrap", "gui/"+uid, plist).CombinedOutput(); err != nil {
		return "", fmt.Errorf("launchctl: %s", strings.TrimSpace(string(out)))
	}
	return "weekly clean scheduled (Mondays 10:00, the safe set only); log " + config.Short(log), nil
}

func Scheduled() bool {
	home, _ := os.UserHomeDir()
	return exists(filepath.Join(home, "Library", "LaunchAgents", label+".plist"))
}
