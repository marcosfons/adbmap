package device

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/render"
)

// A zero value means the device does not let the shell read it.
type Facts struct {
	Serial, Maker, Model, Name, Android, Build string
	SDK                                        int
	ABI, SoC, Kernel                           string
	Emulator, Debuggable                       bool
	MemTotal, MemAvail, SwapTotal, SwapFree    int64
	Load1                                      float64
	Cores                                      int
	Clusters                                   string  // "4x2.0 3x2.6 1x3.2 GHz"
	PSICPU, PSIMem, PSIIO                      float64 // pressure stall "some" avg10, percent
	DataTotal, DataFree                        int64
	Storage                                    Storage
	Volumes                                    []Volume
	WriteKBs                                   int64
	WriteLatency                               string
	Battery                                    Battery
	Thermal                                    int
	Size, Density                              string
	FontScale                                  string
	UserApps, Running                          int
	Top                                        []Proc
	Uptime                                     time.Duration
	Airplane, Wifi                             string
	Focus                                      string
	LogBuffer                                  int64 // bytes of logcat's main ring buffer
	Took                                       time.Duration
}

type Storage struct {
	Kind              string
	Vendor, Model     string
	LifeA, LifeB, EOL string
}

type Volume struct {
	ID, State, UUID   string
	Total, Free       int64
	Kind, Name, Speed string
	Removable         bool
}

type Battery struct {
	Level   int
	TempC   float64
	Status  string
	Health  string
	Plugged string
}

type Proc struct {
	Name string
	RSS  int64
}

// Android's shell tools (sm, wm, pm, settings, dumpsys) start a runtime each, about 0.1 to 0.3 s:
// the facts are read by three shells at once.
func Scripts(full bool) []string {
	a := `
echo "## props"; for p in ro.product.manufacturer ro.product.model ro.product.marketname ro.product.name ro.build.version.release ro.build.version.sdk ro.build.display.id ro.product.cpu.abi ro.soc.model ro.board.platform ro.kernel.qemu ro.boot.qemu ro.debuggable; do echo "$p=$(getprop $p)"; done
echo "## mem"; grep -E '^(MemTotal|MemAvailable|SwapTotal|SwapFree):' /proc/meminfo
echo "## load"; cat /proc/loadavg; for k in cpu memory io; do echo "$k $(head -1 /proc/pressure/$k 2>/dev/null)"; done
echo "## cores"; for c in /sys/devices/system/cpu/cpu[0-9]*; do cat $c/cpufreq/cpuinfo_max_freq 2>/dev/null || echo 0; done
echo "## df"; df -k /data 2>/dev/null | tail -1
echo "## block"; ls /sys/block 2>/dev/null | grep -E '^(sd[a-z]|mmcblk[0-9]|vd[a-z])$' | tr '\n' ' '
echo; for b in sda mmcblk0 mmcblk1 vda; do [ -e /sys/block/$b/device ] && echo "$b|$(cat /sys/block/$b/device/vendor 2>/dev/null)|$(cat /sys/block/$b/device/model 2>/dev/null)|$(cat /sys/block/$b/device/name 2>/dev/null)|$(cat /sys/block/$b/device/type 2>/dev/null)|$(cat /sys/block/$b/device/life_time 2>/dev/null)|$(cat /sys/block/$b/device/pre_eol_info 2>/dev/null)|$(cat /sys/block/$b/size 2>/dev/null)|$(cat /sys/block/$b/removable 2>/dev/null)"; done
echo "## uptime"; cat /proc/uptime
echo "## apps"; ps -A -o USER= 2>/dev/null | grep -c '^u0_a'
`
	b := `
echo "## volumes"; sm list-volumes all 2>/dev/null
echo "## battery"; dumpsys battery 2>/dev/null | sed -n '2,20p' | grep -E '^  (level|temperature|status|health|AC powered|USB powered|Wireless powered):'
echo "## thermal"; dumpsys thermalservice 2>/dev/null | grep -m1 'Thermal Status'
echo "## net"; settings get global airplane_mode_on; ip -o -4 addr show wlan0 2>/dev/null | awk '{print $4}'
`
	c := `
echo "## display"; wm size; wm density; settings get system font_scale
echo "## userapps"; pm list packages -3 2>/dev/null | wc -l
`
	if full {
		c += `
echo "## diskstats"; dumpsys diskstats 2>/dev/null | grep -E '^(Latency|Recent Disk Write Speed)'
echo "## top"; ps -A -o RSS=,NAME= 2>/dev/null | sort -rn | head -8
echo "## focus"; dumpsys window 2>/dev/null | grep -m1 -E 'mCurrentFocus=Window'
echo "## kernel"; uname -r
echo "## logbuf"; logcat -g -b main 2>/dev/null | head -1
echo "## mmcinfo"; for b in mmcblk0 mmcblk1; do [ -e /sys/block/$b/device ] && echo "$b|$(cat /sys/block/$b/device/manfid 2>/dev/null)|$(cat /sys/block/$b/device/oemid 2>/dev/null)|$(cat /sys/block/$b/device/date 2>/dev/null)|$(cat /sys/block/$b/device/ssr 2>/dev/null | cut -c1-32)"; done
`
	}
	return []string{a, b, c}
}

func Read(c adb.Client, full bool) (*Facts, error) {
	start := time.Now()
	scripts := Scripts(full)
	outs := make([]string, len(scripts))
	errs := make([]error, len(scripts))
	var wg sync.WaitGroup
	for i, sc := range scripts {
		wg.Add(1)
		go func(i int, sc string) {
			defer wg.Done()
			outs[i], errs[i] = c.Shell(25*time.Second, sc)
		}(i, sc)
	}
	wg.Wait()
	if errs[0] != nil && outs[0] == "" {
		return nil, errs[0]
	}
	f := Parse(adb.Sections(strings.Join(outs, "\n")))
	f.Serial = c.Serial
	f.Took = time.Since(start)
	// /data's df does not cover an sdcard: each public volume needs a df of its mount point.
	var pub []string
	for _, v := range f.Volumes {
		if v.UUID != "" && v.State == "mounted" {
			pub = append(pub, "/storage/"+v.UUID)
		}
	}
	if len(pub) > 0 {
		if o, err := c.Shell(10*time.Second, "df -k "+strings.Join(pub, " ")+" 2>/dev/null | tail -n +2"); err == nil {
			for _, line := range strings.Split(o, "\n") {
				fs := strings.Fields(line)
				if len(fs) < 6 {
					continue
				}
				for i := range f.Volumes {
					if "/storage/"+f.Volumes[i].UUID == fs[5] {
						f.Volumes[i].Total = atoi64(fs[1]) * 1024
						f.Volumes[i].Free = atoi64(fs[3]) * 1024
					}
				}
			}
		}
	}
	return f, nil
}

func Parse(s map[string]string) *Facts {
	f := &Facts{}
	props := kv(s["props"], "=")
	f.Maker, f.Model, f.Name = props["ro.product.manufacturer"], props["ro.product.model"], props["ro.product.marketname"]
	f.Android, f.Build, f.ABI = props["ro.build.version.release"], props["ro.build.display.id"], props["ro.product.cpu.abi"]
	f.SDK = atoi(props["ro.build.version.sdk"])
	f.SoC = props["ro.soc.model"]
	if f.SoC == "" {
		f.SoC = props["ro.board.platform"]
	}
	f.Emulator = props["ro.kernel.qemu"] == "1" || props["ro.boot.qemu"] == "1" || strings.HasPrefix(props["ro.product.name"], "sdk_")
	f.Debuggable = props["ro.debuggable"] == "1"

	mem := kv(s["mem"], ":")
	f.MemTotal, f.MemAvail = kb(mem["MemTotal"]), kb(mem["MemAvailable"])
	f.SwapTotal, f.SwapFree = kb(mem["SwapTotal"]), kb(mem["SwapFree"])

	for i, line := range strings.Split(s["load"], "\n") {
		fs := strings.Fields(line)
		if i == 0 && len(fs) > 0 {
			f.Load1, _ = strconv.ParseFloat(fs[0], 64)
			continue
		}
		if len(fs) < 3 {
			continue
		}
		v := 0.0
		for _, x := range fs[1:] {
			if strings.HasPrefix(x, "avg10=") {
				v, _ = strconv.ParseFloat(strings.TrimPrefix(x, "avg10="), 64)
			}
		}
		switch fs[0] {
		case "cpu":
			f.PSICPU = v
		case "memory":
			f.PSIMem = v
		case "io":
			f.PSIIO = v
		}
	}

	freq := map[int]int{}
	for _, line := range strings.Split(s["cores"], "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f.Cores++
		freq[atoi(strings.TrimSpace(line))/100000]++ // kHz into 0.1 GHz buckets
	}
	var ks []int
	for k := range freq {
		ks = append(ks, k)
	}
	sort.Ints(ks)
	var parts []string
	for _, k := range ks {
		if k == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%dx%.1f", freq[k], float64(k)/10))
	}
	if len(parts) > 0 {
		f.Clusters = strings.Join(parts, " ") + " GHz"
	}

	if fs := strings.Fields(s["df"]); len(fs) >= 4 {
		f.DataTotal, f.DataFree = atoi64(fs[1])*1024, atoi64(fs[3])*1024
	}

	lines := strings.Split(s["block"], "\n")
	names := ""
	if len(lines) > 0 {
		names = lines[0]
	}
	switch {
	case strings.Contains(names, "vda"):
		f.Storage.Kind = "virtual"
	case strings.Contains(names, "sda"):
		f.Storage.Kind = "UFS"
	case strings.Contains(names, "mmcblk0"):
		f.Storage.Kind = "eMMC"
	}
	for _, line := range lines[1:] {
		p := strings.Split(line, "|")
		if len(p) < 9 {
			continue
		}
		switch {
		case p[0] == "sda" && f.Storage.Kind == "UFS", p[0] == "mmcblk0" && f.Storage.Kind == "eMMC":
			f.Storage.Vendor = strings.TrimSpace(p[1])
			f.Storage.Model = strings.TrimSpace(firstNonEmpty(p[2], p[3]))
			if lt := strings.Fields(p[5]); len(lt) == 2 {
				f.Storage.LifeA, f.Storage.LifeB = lifeTime(lt[0]), lifeTime(lt[1])
			}
			f.Storage.EOL = preEOL(strings.TrimSpace(p[6]))
		}
	}

	for _, line := range strings.Split(s["volumes"], "\n") {
		fs := strings.Fields(line)
		if len(fs) < 2 || !strings.HasPrefix(fs[0], "public") {
			continue
		}
		v := Volume{ID: fs[0], State: fs[1], Kind: "sdcard"}
		if len(fs) > 2 && fs[2] != "null" {
			v.UUID = fs[2]
		}
		f.Volumes = append(f.Volumes, v)
	}

	bat := kv(s["battery"], ":")
	f.Battery.Level = atoi(bat["level"])
	if t := atoi(bat["temperature"]); t > 0 {
		f.Battery.TempC = float64(t) / 10
	}
	f.Battery.Status = map[string]string{"1": "unknown", "2": "charging", "3": "discharging", "4": "not charging", "5": "full"}[bat["status"]]
	f.Battery.Health = map[string]string{"1": "unknown", "2": "good", "3": "overheat", "4": "dead", "5": "over voltage", "6": "failure", "7": "cold"}[bat["health"]]
	switch {
	case bat["AC powered"] == "true":
		f.Battery.Plugged = "ac"
	case bat["USB powered"] == "true":
		f.Battery.Plugged = "usb"
	case bat["Wireless powered"] == "true":
		f.Battery.Plugged = "wireless"
	}
	if fs := strings.Fields(s["thermal"]); len(fs) > 0 {
		f.Thermal = atoi(fs[len(fs)-1])
	}

	for _, line := range strings.Split(s["display"], "\n") {
		k, v, ok := strings.Cut(line, ":")
		v = strings.TrimSpace(v)
		switch {
		case ok && strings.Contains(k, "Override size"), ok && strings.Contains(k, "Physical size") && f.Size == "":
			f.Size = v
		case ok && strings.Contains(k, "Override density"), ok && strings.Contains(k, "Physical density") && f.Density == "":
			f.Density = v
		case !ok && strings.TrimSpace(line) != "" && f.FontScale == "":
			f.FontScale = strings.TrimSpace(line)
		}
	}
	f.Running = atoi(s["apps"])
	f.UserApps = atoi(s["userapps"])
	if u := strings.Fields(s["uptime"]); len(u) > 0 {
		sec, _ := strconv.ParseFloat(u[0], 64)
		f.Uptime = time.Duration(sec) * time.Second
	}
	if n := strings.Split(s["net"], "\n"); len(n) > 0 {
		f.Airplane = strings.TrimSpace(n[0])
		if len(n) > 1 {
			f.Wifi = strings.TrimSpace(n[1])
		}
	}
	for _, line := range strings.Split(s["diskstats"], "\n") {
		if strings.HasPrefix(line, "Latency:") {
			f.WriteLatency = strings.TrimSpace(strings.TrimPrefix(line, "Latency:"))
		}
		if i := strings.Index(line, "="); strings.HasPrefix(line, "Recent Disk Write Speed") && i > 0 {
			f.WriteKBs = atoi64(strings.TrimSpace(line[i+1:]))
		}
	}
	for _, line := range strings.Split(s["top"], "\n") {
		fs := strings.Fields(line)
		if len(fs) >= 2 {
			f.Top = append(f.Top, Proc{Name: fs[1], RSS: atoi64(fs[0]) * 1024})
		}
	}
	if fo := strings.TrimSpace(s["focus"]); fo != "" {
		if i := strings.LastIndex(fo, " "); i > 0 {
			f.Focus = strings.TrimSuffix(fo[i+1:], "}")
		}
	}
	f.Kernel = strings.TrimSpace(s["kernel"])
	if m := reLogBuf.FindStringSubmatch(s["logbuf"]); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		f.LogBuffer = n << map[string]uint{"B": 0, "KiB": 10, "MiB": 20, "GiB": 30}[m[2]]
	}
	for _, line := range strings.Split(s["mmcinfo"], "\n") {
		p := strings.Split(line, "|")
		if len(p) < 5 || p[0] != "mmcblk1" {
			continue
		}
		for i := range f.Volumes {
			f.Volumes[i].Name = strings.TrimSpace("manfid " + p[1] + " oem " + p[2] + " made " + p[3])
			f.Volumes[i].Speed = sdSpeed(strings.TrimSpace(p[4]))
		}
	}
	return f
}

func (f *Facts) Line() string {
	var b []string
	name := strings.TrimSpace(f.Maker + " " + f.Model)
	if f.Name != "" {
		name += " (" + f.Name + ")"
	}
	b = append(b, name, fmt.Sprintf("Android %s (API %d) %s", f.Android, f.SDK, f.ABI))
	if f.MemTotal > 0 {
		m := fmt.Sprintf("RAM %s free of %s", render.Bytes(f.MemAvail), render.Bytes(f.MemTotal))
		if f.SwapTotal > 0 && f.SwapTotal-f.SwapFree > f.SwapTotal*8/10 {
			m += fmt.Sprintf(", swap %d%% used", 100*(f.SwapTotal-f.SwapFree)/f.SwapTotal)
		}
		b = append(b, m)
	}
	if f.DataTotal > 0 {
		d := fmt.Sprintf("disk %s free of %s", render.Bytes(f.DataFree), render.Bytes(f.DataTotal))
		if f.Storage.Kind != "" {
			d += " " + f.Storage.Kind
		}
		b = append(b, d)
	}
	for _, v := range f.Volumes {
		b = append(b, fmt.Sprintf("sdcard %s %s free", v.State, render.Bytes(v.Free)))
	}
	b = append(b, fmt.Sprintf("cpu pressure %.0f%%", f.PSICPU))
	if f.Running > 0 {
		b = append(b, fmt.Sprintf("%d app processes", f.Running))
	}
	if f.Battery.Level > 0 && !f.Emulator {
		b = append(b, fmt.Sprintf("battery %d%% %.0fC", f.Battery.Level, f.Battery.TempC))
	}
	if f.Thermal >= 2 {
		b = append(b, "THERMAL "+thermalName(f.Thermal))
	}
	return strings.Join(b, " - ")
}

var reLogBuf = regexp.MustCompile(`ring buffer is (\d+) ?(B|KiB|MiB|GiB)`)

func (f *Facts) Warnings() []string {
	var w []string
	if f.MemTotal > 0 && f.MemAvail < f.MemTotal/8 {
		w = append(w, fmt.Sprintf("low memory: %s available of %s; apps in background get killed", render.Bytes(f.MemAvail), render.Bytes(f.MemTotal)))
	}
	if f.SwapTotal > 0 && f.SwapFree < f.SwapTotal/10 {
		w = append(w, fmt.Sprintf("swap almost full (%s free of %s)", render.Bytes(f.SwapFree), render.Bytes(f.SwapTotal)))
	}
	if f.DataTotal > 0 && f.DataFree < f.DataTotal/10 {
		w = append(w, fmt.Sprintf("storage %d%% used: installs, databases and caches may fail", 100*(f.DataTotal-f.DataFree)/f.DataTotal))
	}
	if f.LogBuffer > 0 && f.LogBuffer < 1<<20 {
		w = append(w, fmt.Sprintf("logcat keeps only %s: lines roll off between calls (Developer options > Logger buffer sizes; adbmap sets 16M on emulators)", render.Bytes(f.LogBuffer)))
	}
	if f.PSICPU >= 20 {
		w = append(w, fmt.Sprintf("cpu pressure %.0f%%: timings will be slow", f.PSICPU))
	}
	if f.PSIIO >= 10 {
		w = append(w, fmt.Sprintf("io pressure %.0f%%: storage is the bottleneck", f.PSIIO))
	}
	if f.Storage.EOL != "" && f.Storage.EOL != "normal" {
		w = append(w, "storage end of life: "+f.Storage.EOL)
	}
	if f.WriteKBs > 0 && f.WriteKBs < 5000 {
		w = append(w, fmt.Sprintf("slow storage: recent writes at %d KB/s", f.WriteKBs))
	}
	if f.Thermal >= 2 {
		w = append(w, "thermal throttling: "+thermalName(f.Thermal))
	}
	for _, v := range f.Volumes {
		if v.State != "mounted" {
			w = append(w, "sdcard "+v.ID+" is "+v.State)
		}
	}
	return w
}

func thermalName(n int) string {
	names := []string{"none", "light", "moderate", "severe", "critical", "emergency", "shutdown"}
	if n >= 0 && n < len(names) {
		return names[n]
	}
	return strconv.Itoa(n)
}

// eMMC DEVICE_LIFE_TIME_EST: 0x01 is 0-10% of the life used, each step 10% more, 0x0B exceeded.
func lifeTime(h string) string {
	n, err := strconv.ParseInt(strings.TrimPrefix(h, "0x"), 16, 64)
	if err != nil || n == 0 {
		return ""
	}
	if n >= 11 {
		return "exceeded"
	}
	return fmt.Sprintf("%d-%d%% used", (n-1)*10, n*10)
}

func preEOL(h string) string {
	switch strings.TrimPrefix(h, "0x") {
	case "01", "1":
		return "normal"
	case "02", "2":
		return "warning (80% of reserved blocks used)"
	case "03", "3":
		return "urgent (90% of reserved blocks used)"
	}
	return ""
}

// Byte 8 of the SD status register is the speed class (0, 2, 4, 6, 10).
func sdSpeed(ssr string) string {
	if len(ssr) < 18 {
		return ""
	}
	b, err := strconv.ParseUint(ssr[16:18], 16, 8)
	if err != nil {
		return ""
	}
	return map[uint64]string{0: "class 0", 1: "class 2", 2: "class 4", 3: "class 6", 4: "class 10"}[b]
}

func kv(s, sep string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, sep)
		if ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}

func kb(s string) int64 { return atoi64(strings.TrimSuffix(strings.TrimSpace(s), " kB")) * 1024 }

func atoi(s string) int { n, _ := strconv.Atoi(strings.TrimSpace(s)); return n }

func atoi64(s string) int64 { n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64); return n }

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
