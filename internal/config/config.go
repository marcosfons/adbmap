package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
)

type Paths struct {
	Config string // config.toml
	Cache  string // only what can be made again: deleting it never breaks a live session
	State  string
}

func Resolve() Paths {
	if h := os.Getenv("ADBMAP_HOME"); h != "" {
		return Paths{Config: filepath.Join(h, "config"), Cache: filepath.Join(h, "cache"), State: filepath.Join(h, "state")}
	}
	home, _ := os.UserHomeDir()
	env := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return filepath.Join(home, def)
	}
	return Paths{
		Config: filepath.Join(env("XDG_CONFIG_HOME", ".config"), "adbmap"),
		Cache:  filepath.Join(env("XDG_CACHE_HOME", ".cache"), "adbmap"),
		State:  filepath.Join(env("XDG_STATE_HOME", ".local/state"), "adbmap"),
	}
}

type Config struct {
	SDK      string            `toml:"sdk"`
	Default  string            `toml:"default"`
	Devices  map[string]string `toml:"devices"`
	Roots    []string          `toml:"roots"`
	Emulator Emulator          `toml:"emulator"`
	Shot     Shot              `toml:"shot"`
	Clean    Clean             `toml:"clean"`
	Proxy    Proxy             `toml:"proxy"`
	Output   int               `toml:"output"`
}

type Emulator struct {
	AVD        string `toml:"avd"`
	Image      string `toml:"image"`
	Device     string `toml:"device"`
	Memory     int    `toml:"memory"`
	Cores      int    `toml:"cores"`
	GPU        string `toml:"gpu"`
	Window     bool   `toml:"window"`
	Width      int    `toml:"width"`
	Height     int    `toml:"height"`
	Density    int    `toml:"density"`
	Data       string `toml:"data"`
	MinFreeM   int    `toml:"min_free_mb"`
	Snapshot   string `toml:"snapshot"`
	Animations bool   `toml:"animations"`
	LogBuffer  string `toml:"log_buffer"`
}

type Shot struct {
	Width   int `toml:"width"`
	Quality int `toml:"quality"`
}

type Clean struct {
	MaxAgeDays int      `toml:"max_age_days"`
	Keep       []string `toml:"keep"`
}

type Proxy struct {
	Port     int    `toml:"port"`
	WebPort  int    `toml:"web_port"`
	Password string `toml:"password"`
}

type Project struct {
	Root     string   `toml:"-"`
	File     string   `toml:"-"`
	Kind     string   `toml:"-"`
	AppID    string   `toml:"-"`
	Suffixes []string `toml:"-"`
	Package  string   `toml:"package"`
	Device   string   `toml:"device"`
	RunArgs  []string `toml:"run_args"`
	Tags     []string `toml:"tags"`
	Activity string   `toml:"activity"`
	Module   string   `toml:"module"`
}

func (p Paths) ConfigFile() string { return filepath.Join(p.Config, "config.toml") }

func Load(p Paths) (*Config, error) {
	c := &Config{}
	if _, err := os.Stat(p.ConfigFile()); err == nil {
		if _, err := toml.DecodeFile(p.ConfigFile(), c); err != nil {
			return nil, fmt.Errorf("%s: %w", p.ConfigFile(), err)
		}
	}
	c.defaults()
	return c, nil
}

func (c *Config) defaults() {
	home, _ := os.UserHomeDir()
	if c.SDK == "" {
		c.SDK = firstExisting(os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"),
			filepath.Join(home, "Library/Android/sdk"), filepath.Join(home, "Android/Sdk"))
	}
	c.SDK = Expand(c.SDK)
	if c.Devices == nil {
		c.Devices = map[string]string{}
	}
	if len(c.Roots) == 0 {
		for _, r := range []string{"apps", "prog", "projects", "src", "code", "work", "dev"} {
			if fi, err := os.Stat(filepath.Join(home, r)); err == nil && fi.IsDir() {
				c.Roots = append(c.Roots, filepath.Join(home, r))
			}
		}
	}
	for i, r := range c.Roots {
		c.Roots[i] = Expand(r)
	}
	e := &c.Emulator
	if e.AVD == "" {
		e.AVD = "adbmap_dev"
	}
	if e.Image == "" {
		abi := "arm64-v8a"
		if runtime.GOARCH == "amd64" {
			abi = "x86_64"
		}
		e.Image = "system-images;android-36;google_apis;" + abi
	}
	if e.Device == "" {
		e.Device = "pixel_6"
	}
	if e.Memory == 0 {
		e.Memory = 3072
	}
	if e.Cores == 0 {
		e.Cores = 4
	}
	if e.GPU == "" {
		e.GPU = "host"
	}
	if e.Width == 0 {
		e.Width, e.Height, e.Density = 540, 1200, 240
	}
	if e.Data == "" {
		e.Data = "6G"
	}
	if e.Snapshot == "" {
		e.Snapshot = "ready"
	}
	if e.LogBuffer == "" {
		e.LogBuffer = "16M"
	}
	if e.MinFreeM == 0 {
		e.MinFreeM = 1024
	}
	if c.Shot.Width == 0 {
		c.Shot.Width = 540
	}
	if c.Shot.Quality == 0 {
		c.Shot.Quality = 80
	}
	if c.Clean.MaxAgeDays == 0 {
		c.Clean.MaxAgeDays = 30
	}
	if c.Proxy.Port == 0 {
		c.Proxy.Port = 8080
	}
	if c.Proxy.WebPort == 0 {
		c.Proxy.WebPort = 8081
	}
	if c.Proxy.Password == "" {
		c.Proxy.Password = "adbmap"
	}
	if c.Output == 0 {
		c.Output = 10000
	}
}

func FindProject(dir string) (*Project, error) {
	for d := dir; ; d = filepath.Dir(d) {
		p := &Project{Root: d}
		if f := filepath.Join(d, ".adbmap.toml"); exists(f) {
			p.File = f
			if _, err := toml.DecodeFile(f, p); err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
		}
		if b, err := os.ReadFile(filepath.Join(d, "pubspec.yaml")); err == nil && strings.Contains(string(b), "flutter:") && exists(filepath.Join(d, "android")) {
			p.Kind = "flutter"
			p.AppID, p.Suffixes = gradleAppID(filepath.Join(d, "android", "app"))
			return p, nil
		}
		if isGradleApp(d) {
			p.Kind = "gradle"
			if p.Module == "" {
				p.Module = "app"
			}
			p.AppID, p.Suffixes = gradleAppID(filepath.Join(d, p.Module))
			return p, nil
		}
		if p.File != "" {
			return p, nil
		}
		if d == filepath.Dir(d) || exists(filepath.Join(d, ".git")) && !exists(filepath.Join(d, "settings.gradle.kts")) && !exists(filepath.Join(d, "settings.gradle")) {
			return nil, nil
		}
	}
}

func isGradleApp(d string) bool {
	if !exists(filepath.Join(d, "settings.gradle.kts")) && !exists(filepath.Join(d, "settings.gradle")) {
		return false
	}
	for _, f := range []string{"app/build.gradle.kts", "app/build.gradle"} {
		if b, err := os.ReadFile(filepath.Join(d, f)); err == nil && strings.Contains(string(b), "com.android.application") || err == nil && strings.Contains(string(b), "android.application") {
			return true
		}
	}
	return false
}

var (
	reAppID  = regexp.MustCompile(`(?m)^[^/\n]*\bapplicationId\b\s*=?\s*["']([^"']+)["']`)
	reSuffix = regexp.MustCompile(`(?m)^[^/\n]*\bapplicationIdSuffix\b\s*=?\s*["']([^"']+)["']`)
)

func gradleAppID(module string) (string, []string) {
	var b []byte
	for _, f := range []string{"build.gradle.kts", "build.gradle"} {
		if x, err := os.ReadFile(filepath.Join(module, f)); err == nil {
			b = x
			break
		}
	}
	id := ""
	if m := reAppID.FindSubmatch(b); m != nil {
		id = string(m[1])
	}
	var suf []string
	for _, m := range reSuffix.FindAllSubmatch(b, -1) {
		suf = append(suf, string(m[1]))
	}
	return id, suf
}

func Expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

func Short(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && strings.HasPrefix(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func firstExisting(ps ...string) string {
	for _, p := range ps {
		if p != "" && exists(p) {
			return p
		}
	}
	for _, p := range ps {
		if p != "" {
			return p
		}
	}
	return ""
}

// Several sessions read these files at once: a rename never shows a reader half a file.
func WriteAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func Lock(path string) (func(), error) { return lock(path, true) }

var ErrBusy = errors.New("held by another session")

func TryLock(path string) (func(), error) { return lock(path, false) }

func lock(path string, wait bool) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

const Example = `# ~/.config/adbmap/config.toml (every key is optional)
# sdk = "~/Library/Android/sdk"        # default: ANDROID_HOME, then the usual places
# default = "phone"                     # device used when several are connected
# roots = ["~/work", "~/src"]           # where projects live (disk, clean)
# output = 10000                        # characters per answer

[devices]                               # aliases: adbmap phone ui
# phone = "R5CX00000AB"
# tablet = "192.168.0.20:5555"

[emulator]
# avd = "adbmap_dev"
# image = "system-images;android-36;google_apis;arm64-v8a"
# memory = 3072                         # MB for the guest; API 37 needs 4096
# cores = 4
# gpu = "host"                          # stays host when headless (auto falls back to software)
# window = false                        # headless unless asked
# width = 540                           # 540x1200 at 240 dpi is 360x800 dp
# height = 1200
# density = 240
# min_free_mb = 1024                    # free host memory kept when starting another emulator
# snapshot = "ready"                    # booted by emu up; a cold boot is set up for tests and saved as it ("none": never)
# animations = false                    # window, transition and animator scales at 0 after setup
# log_buffer = "16M"                    # logcat's ring buffers, so lines survive between adbmap log calls

[shot]
# width = 540                           # screenshots are scaled to this width unless --full
# quality = 80

[clean]
# max_age_days = 30                     # adbmap's own files and stale caches older than this
# keep = ["~/work/big-app/build"]       # never offered for deletion

[proxy]
# port = 8080
# web_port = 8081
# password = "adbmap"

# A project's .adbmap.toml (at its root, optional):
# package = "com.example.shop.dev"      # when the build files do not say it
# device = "phone"
# run_args = ["--flavor", "dev", "--dart-define=STAGE=dev"]
# tags = ["ShopNative"]                 # extra logcat tags that belong to the app
# activity = ".MainActivity"
`
