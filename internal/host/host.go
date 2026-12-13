package host

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Info struct {
	Model     string
	Cores     int
	MemTotal  int64
	MemFree   int64 // free + inactive + speculative + purgeable: what a new process can get
	Load1     float64
	DiskFree  int64
	DiskTotal int64
}

func Read(home string) Info {
	i := Info{Cores: runtime.NumCPU()}
	var st syscall.Statfs_t
	if syscall.Statfs(home, &st) == nil {
		i.DiskFree = int64(st.Bavail) * int64(st.Bsize)
		i.DiskTotal = int64(st.Blocks) * int64(st.Bsize)
	}
	if runtime.GOOS == "darwin" {
		i.Model = strings.TrimSpace(run("sysctl", "-n", "machdep.cpu.brand_string"))
		i.MemTotal, _ = strconv.ParseInt(strings.TrimSpace(run("sysctl", "-n", "hw.memsize")), 10, 64)
		if f := strings.Fields(strings.ReplaceAll(strings.Trim(strings.TrimSpace(run("sysctl", "-n", "vm.loadavg")), "{}"), ",", ".")); len(f) > 0 {
			i.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
		i.MemFree = vmStatFree(run("vm_stat"))
		return i
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				switch f[0] {
				case "MemTotal:":
					i.MemTotal = n * 1024
				case "MemAvailable:":
					i.MemFree = n * 1024
				}
			}
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			i.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	return i
}

func vmStatFree(s string) int64 {
	page := int64(16384)
	if m := regexp.MustCompile(`page size of (\d+) bytes`).FindStringSubmatch(s); m != nil {
		page, _ = strconv.ParseInt(m[1], 10, 64)
	}
	var pages int64
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch k {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			n, _ := strconv.ParseInt(strings.Trim(strings.TrimSpace(v), "."), 10, 64)
			pages += n
		}
	}
	return pages * page
}

type Proc struct {
	PID     int
	RSS     int64
	CPU     float64
	Elapsed string
	Command string
}

func Procs(re *regexp.Regexp) []Proc {
	out := run("ps", "-axww", "-o", "pid=,rss=,%cpu=,etime=,command=")
	var ps []Proc
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 {
			continue
		}
		cmd := strings.Join(f[4:], " ")
		if !re.MatchString(cmd) {
			continue
		}
		p := Proc{Elapsed: f[3], Command: cmd}
		p.PID, _ = strconv.Atoi(f[0])
		kb, _ := strconv.ParseInt(f[1], 10, 64)
		p.RSS = kb * 1024
		p.CPU, _ = strconv.ParseFloat(strings.Replace(f[2], ",", ".", 1), 64)
		ps = append(ps, p)
	}
	return ps
}

// macOS compresses idle memory, so an emulator's RSS can read 400 MB while it holds 3 GB;
// the footprint is what Activity Monitor shows.
func Footprint(pid int) int64 {
	if runtime.GOOS != "darwin" {
		return 0
	}
	out := run("footprint", "-p", strconv.Itoa(pid), "--noCategories")
	m := regexp.MustCompile(`(?m)Footprint:\s+([\d.]+)\s+(KB|MB|GB)`).FindStringSubmatch(out)
	if m == nil {
		return 0
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	mult := map[string]float64{"KB": 1 << 10, "MB": 1 << 20, "GB": 1 << 30}[m[2]]
	return int64(v * mult)
}

type Tools struct {
	ADB, Emulator, CmdlineTools, AndroidCLI, Studio, Scrcpy, Mitmproxy, Sqlite string
}

func ReadTools(sdk string) Tools {
	t := Tools{
		ADB:          pkgRevision(filepath.Join(sdk, "platform-tools")),
		Emulator:     pkgRevision(filepath.Join(sdk, "emulator")),
		CmdlineTools: pkgRevision(filepath.Join(sdk, "cmdline-tools", "latest")),
	}
	if p := AndroidCLI(sdk); p != "" {
		t.AndroidCLI = "installed"
	}
	t.Studio = StudioVersion()
	if p, err := exec.LookPath("scrcpy"); err == nil && p != "" {
		t.Scrcpy = "installed"
	}
	if p, err := exec.LookPath("mitmdump"); err == nil && p != "" {
		t.Mitmproxy = "installed"
	}
	if p, err := exec.LookPath("sqlite3"); err == nil && p != "" {
		t.Sqlite = "installed"
	}
	return t
}

func pkgRevision(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "source.properties"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Pkg.Revision="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func AndroidCLI(sdk string) string {
	for _, p := range []string{filepath.Join(sdk, "cmdline-tools", "latest", "bin", "android")} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("android"); err == nil {
		return p
	}
	return ""
}

func StudioVersion() string {
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		"/Applications/Android Studio.app/Contents/Resources/product-info.json",
		filepath.Join(home, "Applications/Android Studio.app/Contents/Resources/product-info.json"),
		"/opt/android-studio/product-info.json",
		filepath.Join(home, "android-studio/product-info.json"),
	} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var pi struct {
			Name, Version, BuildNumber, DataDirectoryName string
		}
		if json.Unmarshal(b, &pi) == nil {
			return strings.TrimPrefix(pi.DataDirectoryName, "AndroidStudio")
		}
	}
	return ""
}

func run(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, name, args...).Output()
	return string(out)
}
