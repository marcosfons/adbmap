package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/app"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/device"
	"github.com/marcosfons/adbmap/internal/emu"
	"github.com/marcosfons/adbmap/internal/host"
	"github.com/marcosfons/adbmap/internal/render"
	"github.com/marcosfons/adbmap/internal/screen"
)

const Version = "0.2.0"

type exitErr struct {
	code int
	msg  string
}

func (e *exitErr) Error() string { return e.msg }

func usage(format string, a ...any) error { return &exitErr{2, fmt.Sprintf(format, a...)} }

// A device the person must fix (unplugged, unauthorized) exits 3 so agents stop instead of retrying.
func blocked(what, why, fix string) error {
	return &exitErr{3, fmt.Sprintf("CANNOT REACH %s - %s\n  fix (person): %s\n  agent: stop here and ask the person; retrying will not help.", what, why, fix)}
}

var valueFlags = map[string]bool{"d": true, "s": true, "p": true, "since": true, "until": true, "gone": true, "into": true,
	"timeout": true, "secs": true, "every": true, "width": true, "crop": true, "port": true, "snapshot": true, "g": true,
	"l": true, "n": true, "nth": true, "quality": true, "max": true, "log": true, "schedule": true, "image": true, "name": true,
	"size": true, "fps": true, "for": true}

type ctx struct {
	cmd     string
	args    []string
	flags   map[string]string
	pass    []string
	paths   config.Paths
	cfg     *config.Config
	proj    *config.Project
	adb     string
	out     *render.Out
	devWord string
	devs    []adb.Device
	cwd     string
	stdin   io.Reader
	avds    map[string]string
	runLogs map[string]int64 // held run log sizes when this call started, by serial
}

func (c *ctx) avdSerials() map[string]string {
	if c.avds == nil {
		c.avds = emu.AVDSerials(c.adb)
	}
	return c.avds
}

type command struct {
	run    func(*ctx) error
	device bool
}

var commands map[string]command

func init() {
	commands = map[string]command{
		"":        {overview, false},
		"dev":     {cmdDev, true},
		"apps":    {cmdApps, true},
		"app":     {cmdApp, true},
		"emu":     {cmdEmu, false},
		"build":   {cmdBuild, true},
		"install": {cmdInstall, true},
		"run":     {cmdRun, true},
		"reload":  {cmdReload, true},
		"restart": {cmdRestart, true},
		"stop":    {cmdStop, true},
		"runs":    {cmdRuns, false},
		"ui":      {cmdUI, true},
		"tap":     {cmdTap, true},
		"type":    {cmdType, true},
		"key":     {cmdKey, true},
		"swipe":   {cmdSwipe, true},
		"wait":    {cmdWait, true},
		"shot":    {cmdShot, true},
		"watch":   {cmdWatch, true},
		"record":  {cmdRecord, true},
		"log":     {cmdLog, true},
		"db":      {cmdDB, true},
		"bench":   {cmdBench, true},
		"net":     {cmdNet, true},
		"http":    {cmdHTTP, true},
		"disk":    {cmdDisk, false},
		"clean":   {cmdClean, false},
		"sdk":     {cmdSDK, false},
		"config":  {cmdConfig, false},
		"prompt":  {cmdPrompt, false},
		"help":    {cmdHelp, false},
		"version": {cmdVersion, false},
		"update":  {cmdUpdate, false},
		"sh":      {cmdShell, true},
		"shell":   {cmdShell, true},
		"gps":     {cmdGPS, true},
		"set":     {cmdSet, true},
		"usage":   {cmdUsage, true},
		"startup": {cmdStartup, true},
	}
}

func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	c := &ctx{flags: map[string]string{}, paths: config.Resolve(), stdin: stdin}
	c.cwd, _ = os.Getwd()
	cfg, err := config.Load(c.paths)
	if err != nil {
		fmt.Fprintln(stderr, "adbmap:", err)
		return 2
	}
	c.cfg = cfg
	c.out = &render.Out{Max: cfg.Output}
	c.adb = adb.Bin(cfg.SDK)
	if err := c.parse(args); err != nil {
		return c.finish(stdout, err)
	}
	if n, err := strconv.Atoi(c.flags["max"]); err == nil && n > 0 {
		c.out.Max = n
	}
	c.proj, err = config.FindProject(c.cwd)
	if err != nil {
		return c.finish(stdout, err)
	}
	c.runLogs = map[string]int64{}
	for _, s := range app.Sessions(c.paths.State) {
		if fi, err := os.Stat(s.Log); err == nil {
			c.runLogs[s.Serial] = fi.Size()
		}
	}
	return c.finish(stdout, commands[c.cmd].run(c))
}

func (c *ctx) finish(w io.Writer, err error) int {
	code := 0
	if err != nil {
		var e *exitErr
		code = 1
		if errors.As(err, &e) {
			code = e.code
		}
		prefix := "error: "
		if code == 3 {
			prefix = "adbmap: "
		}
		c.out.P("%s%s", prefix, err.Error())
		if code == 2 {
			c.out.P("help: adbmap help")
		}
	}
	if c.cmd != "update" && c.cmd != "version" && c.cmd != "prompt" {
		var notes []string
		for _, n := range []string{c.updateNote(), c.promptNote()} {
			if n != "" {
				notes = append(notes, n)
			}
		}
		c.out.Tail = strings.Join(notes, "\n")
	}
	c.out.Flush(w)
	return code
}

func (c *ctx) parse(args []string) error {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			c.pass = args[i+1:]
			i = len(args)
		case strings.HasPrefix(a, "--") && len(a) > 2:
			k, v, has := strings.Cut(a[2:], "=")
			if !has {
				if valueFlags[k] && i+1 < len(args) {
					v = args[i+1]
					i++
				} else {
					v = "true"
				}
			}
			c.flags[k] = v
		case strings.HasPrefix(a, "-") && len(a) == 2 && !isDigit(a[1]):
			k := a[1:]
			if valueFlags[k] && i+1 < len(args) {
				c.flags[k] = args[i+1]
				i++
			} else {
				c.flags[k] = "true"
			}
		default:
			pos = append(pos, a)
		}
	}
	if d := firstOf(c.flags["d"], c.flags["s"]); d != "" {
		c.devWord = d
	}
	if len(pos) == 0 {
		return nil
	}
	emuVerbs := map[string]bool{"list": true, "up": true, "down": true, "snap": true, "snapshot": true, "create": true, "rm": true, "delete": true}
	if pos[0] == "emu" && len(pos) > 1 && !emuVerbs[pos[1]] && pos[1] != "emu" {
		if _, ok := commands[pos[1]]; ok {
			c.devWord, c.cmd, pos = "emu", pos[1], pos[2:]
			if len(pos) > 0 && c.isDeviceWord(pos[0], false) {
				c.devWord, pos = pos[0], pos[1:]
			}
			c.args = pos
			return nil
		}
	}
	if _, ok := commands[pos[0]]; ok {
		c.cmd, pos = pos[0], pos[1:]
	} else if c.isDeviceWord(pos[0], true) {
		c.devWord = pos[0]
		pos = pos[1:]
		if len(pos) > 0 {
			if _, ok := commands[pos[0]]; ok {
				c.cmd, pos = pos[0], pos[1:]
			} else {
				return usage("unknown command %q%s", pos[0], didYouMean(pos[0]))
			}
		} else {
			c.cmd = "dev"
		}
	} else {
		return usage("unknown command %q%s", pos[0], didYouMean(pos[0]))
	}
	if c.devWord == "" && len(pos) > 0 && commands[c.cmd].device && c.isDeviceWord(pos[0], false) {
		c.devWord, pos = pos[0], pos[1:]
	}
	c.args = pos
	return nil
}

// isDeviceWord accepts aliases, serials and running AVD names anywhere; a fragment of a serial or
// model only as the first word, where it cannot be an argument.
func (c *ctx) isDeviceWord(w string, first bool) bool {
	if _, ok := c.cfg.Devices[w]; ok {
		return true
	}
	if strings.ContainsAny(w, " /\"'") || len(w) < 4 {
		return false
	}
	for _, d := range c.devices() {
		if d.Serial == w {
			return true
		}
	}
	if c.avdSerials()[w] != "" {
		return true
	}
	return first && len(c.candidates(w)) > 0
}

func (c *ctx) devices() []adb.Device {
	if c.devs == nil {
		c.devs, _ = adb.Devices(c.adb)
		if c.devs == nil {
			c.devs = []adb.Device{}
		}
	}
	return c.devs
}

func (c *ctx) alias(serial string) string {
	for k, v := range c.cfg.Devices {
		if v == serial {
			return k
		}
	}
	return ""
}

func (c *ctx) name(serial string) string {
	if a := c.alias(serial); a != "" {
		return a + " (" + serial + ")"
	}
	if strings.HasPrefix(serial, "emulator-") {
		for avd, s := range c.avdSerials() {
			if s == serial {
				return serial + " (" + avd + ")"
			}
		}
	}
	return serial
}

// device picks the device for this call: named, the project's or the config's default, or the
// only one connected.
func (c *ctx) device() (adb.Client, error) {
	devs := c.devices()
	want := c.devWord
	if want == "" && c.proj != nil && c.proj.Device != "" {
		if s := c.resolve(c.proj.Device); s != "" {
			want = c.proj.Device
		}
	}
	if want == "" && c.cfg.Default != "" {
		if s := c.resolve(c.cfg.Default); s != "" {
			want = c.cfg.Default
		}
	}
	var pick *adb.Device
	if want != "" {
		serial := c.resolve(want)
		for i := range devs {
			if devs[i].Serial == serial {
				pick = &devs[i]
			}
		}
		if m := c.candidates(want); pick == nil && len(m) > 1 {
			var names []string
			for _, s := range m {
				names = append(names, c.name(s))
			}
			return adb.Client{}, usage("%q matches %d devices: %s; name one by alias, serial or AVD name", want, len(m), strings.Join(names, ", "))
		}
		if pick == nil {
			target := want
			if s, ok := c.cfg.Devices[want]; ok {
				target = want + " (" + s + ")"
			}
			return adb.Client{}, blocked(target, "it is not connected to adb", "plug it in and unlock it, allow USB debugging, or `adb connect HOST:PORT` for Wi-Fi debugging")
		}
	} else {
		var ok []adb.Device
		for _, d := range devs {
			ok = append(ok, d)
		}
		switch len(ok) {
		case 0:
			return adb.Client{}, blocked("a device", "adb sees no phone and no emulator", "connect a phone with USB debugging on, or start an emulator: adbmap emu up")
		case 1:
			pick = &ok[0]
		default:
			var names []string
			for _, d := range ok {
				names = append(names, c.name(d.Serial))
			}
			return adb.Client{}, usage("several devices are connected; name one (adbmap DEVICE %s ...): %s", c.cmd, strings.Join(names, ", "))
		}
	}
	switch pick.State {
	case "device":
	case "unauthorized":
		return adb.Client{}, blocked(c.name(pick.Serial), "it has not allowed this computer", "unlock the phone and accept the \"Allow USB debugging\" prompt")
	case "offline":
		return adb.Client{}, blocked(c.name(pick.Serial), "adb sees it offline", "unplug and plug the cable again; an emulator that just started needs a few seconds")
	default:
		return adb.Client{}, blocked(c.name(pick.Serial), "adb state "+pick.State, "check the cable and the USB debugging setting")
	}
	return adb.Client{Adb: c.adb, Serial: pick.Serial}, nil
}

func (c *ctx) resolve(w string) string {
	if m := c.candidates(w); len(m) == 1 {
		return m[0]
	}
	return ""
}

// candidates lists the serials a device word can mean: an alias, a serial, a fragment of a serial
// or model, an AVD name, or emu for any emulator.
func (c *ctx) candidates(w string) []string {
	if s, ok := c.cfg.Devices[w]; ok {
		return []string{s}
	}
	for _, d := range c.devices() {
		if d.Serial == w {
			return []string{w}
		}
	}
	if s := c.avdSerials()[w]; s != "" {
		return []string{s}
	}
	low := strings.ToLower(w)
	var hits []string
	for _, d := range c.devices() {
		if strings.Contains(strings.ToLower(d.Serial), low) || strings.Contains(strings.ToLower(d.Model), low) {
			hits = append(hits, d.Serial)
		}
	}
	if (low == "emu" || low == "emulator") && len(hits) == 0 {
		for _, d := range c.devices() {
			if d.Transport == "emulator" {
				hits = append(hits, d.Serial)
			}
		}
	}
	return hits
}

// pkg picks the app: -p, the project's package, the project's application id with the suffix
// that is installed, or the app in front when nothing else names one.
func (c *ctx) pkg(cl adb.Client) (string, error) {
	if p := c.flags["p"]; p != "" {
		return p, nil
	}
	if c.proj != nil && c.proj.Package != "" {
		return c.proj.Package, nil
	}
	if c.proj != nil && c.proj.AppID != "" {
		var cands []string
		for _, s := range c.proj.Suffixes {
			cands = append(cands, c.proj.AppID+s)
		}
		cands = append(cands, c.proj.AppID)
		if got := device.Installed(cl, cands); len(got) > 0 {
			return got[0], nil
		}
		return cands[0], nil
	}
	out, _ := cl.Shell(5*time.Second, "dumpsys window | grep -m1 -E 'mCurrentFocus|mFocusedApp'")
	if f := strings.Fields(out); len(f) > 0 {
		w := strings.TrimSuffix(f[len(f)-1], "}")
		if p, _, ok := strings.Cut(w, "/"); ok && strings.Contains(p, ".") {
			c.out.P("(no -p and no project here: using the app in front, %s)", p)
			return p, nil
		}
	}
	return "", usage("which app? pass -p PACKAGE or run from the project's folder")
}

func (c *ctx) app(cl adb.Client) (*device.App, error) {
	p, err := c.pkg(cl)
	if err != nil {
		return nil, err
	}
	a, err := device.ReadApp(cl, p)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, fmt.Errorf("%s is not installed on %s (adbmap apps lists what is)", p, c.name(cl.Serial))
	}
	return a, nil
}

func (c *ctx) androidCLI() string {
	if c.flags["no-android-cli"] != "" {
		return ""
	}
	return host.AndroidCLI(c.cfg.SDK)
}

func (c *ctx) dur(k string, def time.Duration) time.Duration {
	v := c.flags[k]
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Second
	}
	return def
}

func (c *ctx) num(k string, def int) int {
	if n, err := strconv.Atoi(c.flags[k]); err == nil {
		return n
	}
	return def
}

func (c *ctx) has(k string) bool { return c.flags[k] != "" && c.flags[k] != "false" }

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func firstOf(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func didYouMean(w string) string {
	best, bd := "", 3
	var names []string
	for k := range commands {
		if k != "" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		if d := levenshtein(w, k); d < bd {
			best, bd = k, d
		}
	}
	if best != "" {
		return "; did you mean " + best + "?"
	}
	return ""
}

func levenshtein(a, b string) int {
	ra, rb := []rune(screen.Fold(a)), []rune(screen.Fold(b))
	prev, prev2 := make([]int, len(rb)+1), make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev = prev, cur
	}
	return prev[len(rb)]
}
