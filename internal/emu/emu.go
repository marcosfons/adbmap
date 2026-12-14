package emu

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/host"
)

type AVD struct {
	Name      string
	Dir       string
	Image     string
	RAM       int
	Display   string
	Size      int64
	Snapshots []Snapshot
	Running   *Running
}

type Snapshot struct {
	Name string
	Size int64
	When time.Time
}

type Running struct {
	Serial  string
	Port    int
	PID     int
	RSS     int64
	CPU     float64
	Elapsed string
	Window  bool
	AVD     string
}

func AVDHome() string {
	if h := os.Getenv("ANDROID_AVD_HOME"); h != "" {
		return h
	}
	if h := os.Getenv("ANDROID_USER_HOME"); h != "" {
		return filepath.Join(h, "avd")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".android", "avd")
}

func List(adbBin string) (avds []*AVD, orphans []string) {
	home := AVDHome()
	inis, _ := filepath.Glob(filepath.Join(home, "*.ini"))
	for _, ini := range inis {
		name := strings.TrimSuffix(filepath.Base(ini), ".ini")
		dir := iniValue(ini, "path")
		if dir == "" {
			dir = filepath.Join(home, name+".avd")
		}
		if _, err := os.Stat(dir); err != nil {
			orphans = append(orphans, ini)
			continue
		}
		cfg := filepath.Join(dir, "config.ini")
		a := &AVD{Name: name, Dir: dir}
		a.Image = strings.TrimSuffix(strings.TrimPrefix(iniValue(cfg, "image.sysdir.1"), "system-images/"), "/")
		a.RAM, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(iniValue(cfg, "hw.ramSize")), "M"))
		if w := iniValue(cfg, "hw.lcd.width"); w != "" {
			a.Display = w + "x" + iniValue(cfg, "hw.lcd.height") + "@" + iniValue(cfg, "hw.lcd.density")
		}
		snaps, _ := os.ReadDir(filepath.Join(dir, "snapshots"))
		for _, s := range snaps {
			if !s.IsDir() {
				continue
			}
			fi, _ := s.Info()
			a.Snapshots = append(a.Snapshots, Snapshot{Name: s.Name(), Size: dirSize(filepath.Join(dir, "snapshots", s.Name())), When: fi.ModTime()})
		}
		avds = append(avds, a)
	}
	for _, r := range RunningAll(adbBin) {
		for _, a := range avds {
			if a.Name == r.AVD {
				rr := r
				a.Running = &rr
			}
		}
	}
	sort.Slice(avds, func(i, j int) bool { return avds[i].Name < avds[j].Name })
	return avds, orphans
}

var reQemu = regexp.MustCompile(`qemu-system-\S+ .*-avd (\S+)`)

// AVDSerials maps each running AVD to its adb serial, without the footprint RunningAll measures.
func AVDSerials(adbBin string) map[string]string {
	m := map[string]string{}
	var ports map[string]int
	for _, p := range host.Procs(regexp.MustCompile(`qemu-system-`)) {
		q := reQemu.FindStringSubmatch(p.Command)
		if q == nil {
			continue
		}
		if pm := regexp.MustCompile(`-port (\d+)`).FindStringSubmatch(p.Command); pm != nil {
			m[q[1]] = "emulator-" + pm[1]
			continue
		}
		if ports == nil {
			ports = consolePorts(adbBin)
		}
		if ports[q[1]] != 0 {
			m[q[1]] = fmt.Sprintf("emulator-%d", ports[q[1]])
		}
	}
	return m
}

func RunningAll(adbBin string) []Running {
	var rs []Running
	for _, p := range host.Procs(regexp.MustCompile(`qemu-system-`)) {
		m := reQemu.FindStringSubmatch(p.Command)
		if m == nil {
			continue
		}
		r := Running{AVD: m[1], PID: p.PID, RSS: p.RSS, CPU: p.CPU, Elapsed: p.Elapsed, Window: !strings.Contains(p.Command, "-no-window")}
		if fp := host.Footprint(p.PID); fp > 0 {
			r.RSS = fp
		}
		r.Port = 5554
		if pm := regexp.MustCompile(`-port (\d+)`).FindStringSubmatch(p.Command); pm != nil {
			r.Port, _ = strconv.Atoi(pm[1])
		} else if ports := consolePorts(adbBin); ports[r.AVD] != 0 {
			r.Port = ports[r.AVD]
		}
		r.Serial = fmt.Sprintf("emulator-%d", r.Port)
		rs = append(rs, r)
	}
	return rs
}

func consolePorts(adbBin string) map[string]int {
	m := map[string]int{}
	ds, _ := adb.Devices(adbBin)
	for _, d := range ds {
		if !strings.HasPrefix(d.Serial, "emulator-") {
			continue
		}
		out, err := adb.Client{Adb: adbBin, Serial: d.Serial}.Run(3*time.Second, "emu", "avd", "name")
		if err != nil {
			continue
		}
		name := strings.TrimSpace(strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n")[0])
		port, _ := strconv.Atoi(strings.TrimPrefix(d.Serial, "emulator-"))
		m[name] = port
	}
	return m
}

type UpOptions struct {
	Window, Cold, Wipe, Force bool
	Snapshot                  string
	Port                      int
	ReadOnly                  bool // the emulator refuses a second instance of an AVD without it
	Extra                     []string
}

type UpResult struct {
	Serial   string
	Took     time.Duration
	Boot     string
	Log      string
	Setup    string
	Warnings []string
}

func Up(sdk, adbBin, stateDir string, a *AVD, cfg config.Emulator, o UpOptions) (*UpResult, error) {
	if a.Running != nil && !o.ReadOnly {
		return &UpResult{Serial: a.Running.Serial, Boot: "already running"}, nil
	}
	need := int64(a.RAM)
	if need == 0 {
		need = int64(cfg.Memory)
	}
	free := host.Read(os.TempDir()).MemFree
	if !o.Force && free > 0 && free < (need+int64(cfg.MinFreeM)+700)<<20 {
		return nil, fmt.Errorf("not enough free memory: the guest takes %d MB plus ~700 MB of emulator, the host has %d MB free and keeps %d MB (--force to start anyway, or stop another emulator)", need, free>>20, cfg.MinFreeM)
	}
	port := o.Port
	if port == 0 {
		port = freePort(adbBin)
	}
	args := []string{"-avd", a.Name, "-port", strconv.Itoa(port), "-no-boot-anim", "-no-audio", "-no-metrics",
		"-gpu", cfg.GPU, "-netdelay", "none", "-netspeed", "full"}
	if !o.Window {
		args = append(args, "-no-window")
	}
	if o.Snapshot == "" && !o.Cold && !o.Wipe && cfg.Snapshot != "none" && a.HasSnapshot(cfg.Snapshot) {
		o.Snapshot = cfg.Snapshot
	}
	// Saving quickboot on exit writes the whole guest RAM to disk and slows every shutdown.
	args = append(args, "-no-snapshot-save")
	switch {
	case o.Wipe:
		args = append(args, "-wipe-data", "-no-snapshot-load")
	case o.Cold:
		args = append(args, "-no-snapshot-load")
	case o.Snapshot != "":
		args = append(args, "-snapshot", o.Snapshot)
	default:
		args = append(args, "-no-snapshot-load")
	}
	if o.ReadOnly {
		args = append(args, "-read-only")
	}
	args = append(args, o.Extra...)
	log := filepath.Join(stateDir, "emulator", a.Name+"-"+strconv.Itoa(port)+".log")
	os.MkdirAll(filepath.Dir(log), 0o755)
	lf, err := os.Create(log)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(sdk, "emulator", "emulator"), args...)
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		lf.Close()
		return nil, fmt.Errorf("start emulator: %w", err)
	}
	lf.Close()
	go cmd.Wait()
	serial := fmt.Sprintf("emulator-%d", port)
	c := adb.Client{Adb: adbBin, Serial: serial}
	deadline := time.Now().Add(4 * time.Minute)
	for {
		if cmd.ProcessState != nil || !alive(cmd.Process.Pid) {
			return nil, fmt.Errorf("the emulator exited while booting:\n%s", tail(log, 12))
		}
		out, _ := c.Shell(5*time.Second, "getprop sys.boot_completed")
		if strings.TrimSpace(out) == "1" {
			break
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("no boot after 4 minutes (still running as %s); log %s:\n%s", serial, config.Short(log), tail(log, 8))
		}
		time.Sleep(500 * time.Millisecond)
	}
	r := &UpResult{Serial: serial, Took: time.Since(start), Log: log}
	r.Boot, r.Warnings = bootKind(log, o)
	if t, err := Prepare(c, cfg); err != nil {
		r.Warnings = append(r.Warnings, "setup for tests: "+err.Error())
	} else if t > 0 {
		r.Setup = fmt.Sprintf("set up for tests in %s", t.Round(100*time.Millisecond))
		// A snapshot only loads with the GPU mode and flags it was saved with: a boot with extra
		// flags, or an asked-for cold boot while the snapshot exists, leaves it as it is.
		loaded := strings.HasPrefix(r.Boot, "snapshot")
		save := cfg.Snapshot != "none" && !o.ReadOnly && len(o.Extra) == 0 &&
			(loaded && o.Snapshot == cfg.Snapshot || !loaded && (!o.Cold || !a.HasSnapshot(cfg.Snapshot)))
		if save {
			st := time.Now()
			if _, err := Snap(adbBin, serial, "save", cfg.Snapshot); err != nil {
				r.Warnings = append(r.Warnings, "snapshot save: "+err.Error())
			} else {
				r.Setup += fmt.Sprintf(", saved as snapshot %s in %s: the next emu up boots from it", cfg.Snapshot, time.Since(st).Round(100*time.Millisecond))
			}
		}
	}
	return r, nil
}

// prepared marks a guest already set up; debug.* properties are writable by the shell and live in
// RAM, so a snapshot keeps the mark and a cold boot clears it.
const prepared = "debug.adbmap.prepared"

// Prepare sets a booted emulator up for tests once per guest: screen awake and unlocked, the
// keyboard shown as on a phone, no install verification, autofill or spell checker popups, a
// logcat buffer that holds minutes of lines, and animations off unless the config keeps them.
func Prepare(c adb.Client, cfg config.Emulator) (time.Duration, error) {
	out, err := c.Shell(5*time.Second, "getprop "+prepared)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(out) == "1" {
		return 0, nil
	}
	start := time.Now()
	s := []string{
		"svc power stayon true",
		"settings put system screen_off_timeout 2147483647",
		"locksettings set-disabled true",
		"input keyevent KEYCODE_WAKEUP",
		"wm dismiss-keyguard",
		"settings put global package_verifier_enable 0",
		"settings put global verifier_verify_adb_installs 0",
		"settings put secure show_ime_with_hard_keyboard 1",
		"settings put secure spell_checker_enabled 0",
		"settings put secure autofill_service null",
		"logcat -G " + cfg.LogBuffer,
	}
	if !cfg.Animations {
		for _, k := range []string{"window_animation_scale", "transition_animation_scale", "animator_duration_scale"} {
			s = append(s, "settings put global "+k+" 0")
		}
	}
	s = append(s, "setprop "+prepared+" 1")
	if out, err := c.Shell(60*time.Second, strings.Join(s, " >/dev/null 2>&1; ")); err != nil {
		return 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(out))
	}
	return time.Since(start), nil
}

func (a *AVD) HasSnapshot(name string) bool {
	for _, s := range a.Snapshots {
		if s.Name == name {
			return true
		}
	}
	return false
}

// The emulator falls back to a cold boot without failing when a snapshot does not load; only
// its log says so.
var reGLES = regexp.MustCompile(`API level '(\d+)' requires GLES`)

func bootKind(log string, o UpOptions) (string, []string) {
	b, _ := os.ReadFile(log)
	s := string(b)
	var warn []string
	kind := "cold"
	if o.Wipe {
		kind = "cold, data wiped"
	}
	if m := regexp.MustCompile(`Loading snapshot '([^']+)'`).FindStringSubmatch(s); m != nil {
		kind = "snapshot " + m[1]
		if strings.Contains(s, "Failed to load snapshot") {
			why := ""
			if w := regexp.MustCompile(`WARNING\s*\|\s*(.*does not have the requested snapshot.*|.*[Ss]napshot.*(?:incompatible|mismatch).*)`).FindStringSubmatch(s); w != nil {
				why = ": " + strings.TrimSpace(w[1])
			}
			kind = "cold (snapshot " + m[1] + " failed to load" + why + ")"
		}
	}
	for _, line := range strings.Split(s, "\n") {
		// The GLES 3.1 warning holds for API 37 images only; docs/emulators.md has the measurements.
		if m := reGLES.FindStringSubmatch(line); m != nil {
			if n, _ := strconv.Atoi(m[1]); n < 37 {
				continue
			}
		}
		if strings.HasPrefix(line, "ERROR") || strings.Contains(line, "requires GLES") || strings.Contains(line, "HVF") && strings.Contains(line, "error") {
			warn = append(warn, strings.TrimSpace(line))
		}
	}
	if len(warn) > 4 {
		warn = warn[:4]
	}
	return kind, warn
}

// emu kill saves the quickboot snapshot unless booted with -no-snapshot-save, which takes seconds.
func Down(adbBin, serial string, pid int) (time.Duration, error) {
	start := time.Now()
	adb.Client{Adb: adbBin, Serial: serial}.Run(10*time.Second, "emu", "kill")
	for i := 0; i < 120; i++ {
		if pid == 0 || !alive(pid) {
			return time.Since(start), nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return time.Since(start), fmt.Errorf("still running after 60s (pid %d); it may be saving a large snapshot", pid)
}

func Snap(adbBin, serial, verb, name string) (string, error) {
	args := []string{"emu", "avd", "snapshot", verb}
	if name != "" {
		args = append(args, name)
	}
	out, err := adb.Client{Adb: adbBin, Serial: serial}.Run(3*time.Minute, args...)
	s := strings.TrimSpace(strings.ReplaceAll(string(out), "\r", ""))
	s = strings.TrimSuffix(s, "OK")
	if strings.Contains(s, "KO") {
		return s, fmt.Errorf("%s", s)
	}
	return strings.TrimSpace(s), err
}

func Create(sdk, name string, cfg config.Emulator) (string, error) {
	avdm := filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager")
	sdkm := filepath.Join(sdk, "cmdline-tools", "latest", "bin", "sdkmanager")
	imgDir := filepath.Join(append([]string{sdk}, strings.Split(cfg.Image, ";")...)...)
	var log strings.Builder
	if _, err := os.Stat(imgDir); err != nil {
		cmd := exec.Command(sdkm, cfg.Image)
		cmd.Stdin = strings.NewReader(strings.Repeat("y\n", 20))
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("install %s: %v: %s", cfg.Image, err, tailStr(string(out), 400))
		}
		log.WriteString("installed " + cfg.Image + "\n")
	}
	cmd := exec.Command(avdm, "create", "avd", "-n", name, "-k", cfg.Image, "-d", cfg.Device, "--force")
	cmd.Stdin = strings.NewReader("no\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("avdmanager: %v: %s", err, tailStr(string(out), 400))
	}
	set := map[string]string{
		"avd.id": name, "avd.name": name,
		"hw.ramSize": strconv.Itoa(cfg.Memory), "hw.cpu.ncore": strconv.Itoa(cfg.Cores), "vm.heapSize": "384",
		"hw.lcd.width": strconv.Itoa(cfg.Width), "hw.lcd.height": strconv.Itoa(cfg.Height), "hw.lcd.density": strconv.Itoa(cfg.Density),
		"hw.gpu.enabled": "yes", "hw.gpu.mode": cfg.GPU, "showDeviceFrame": "no", "hw.initialOrientation": "portrait",
		"disk.dataPartition.size": cfg.Data, "fastboot.forceColdBoot": "no", "hw.keyboard": "yes",
		"hw.audioInput": "no", "hw.audioOutput": "no", "hw.gps": "yes", "hw.camera.back": "emulated", "hw.camera.front": "emulated",
		"runtime.network.speed": "full", "runtime.network.latency": "none", "hw.mainKeys": "no",
	}
	if err := SetConfig(name, set); err != nil {
		return "", err
	}
	log.WriteString(fmt.Sprintf("created %s: %s, %d MB, %d cores, %dx%d@%d (%dx%d dp)\n", name, cfg.Image, cfg.Memory, cfg.Cores,
		cfg.Width, cfg.Height, cfg.Density, cfg.Width*160/cfg.Density, cfg.Height*160/cfg.Density))
	return log.String(), nil
}

// SetConfig writes keys into an AVD's config.ini; the emulator reads it at the next boot, and a
// snapshot saved with other hardware then fails to load, so that boot is cold.
func SetConfig(name string, set map[string]string) error {
	ini := filepath.Join(AVDHome(), name+".avd", "config.ini")
	b, err := os.ReadFile(ini)
	if err != nil {
		return err
	}
	var lines []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		k, _, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		// avdmanager's template pins userdata to a temporary partition: the AVD would forget
		// everything at every boot.
		if k == "disk.dataPartition.path" {
			continue
		}
		if v, found := set[k]; ok && found {
			lines = append(lines, k+"="+v)
			seen[k] = true
			continue
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	for k, v := range set {
		if !seen[k] {
			lines = append(lines, k+"="+v)
		}
	}
	sort.Strings(lines)
	return os.WriteFile(ini, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func freePort(adbBin string) int {
	used := map[int]bool{}
	ds, _ := adb.Devices(adbBin)
	for _, d := range ds {
		if p, err := strconv.Atoi(strings.TrimPrefix(d.Serial, "emulator-")); err == nil {
			used[p] = true
		}
	}
	for _, r := range RunningAll(adbBin) {
		used[r.Port] = true
	}
	for p := 5554; p < 5680; p += 2 {
		if !used[p] {
			return p
		}
	}
	return 5554
}

func iniValue(path, key string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

func tail(path string, n int) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func tailStr(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
