package bench

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/render"
)

type Result struct {
	Samples                int
	Window                 time.Duration
	CPUAvg, CPUMax         float64 // percent of one core, summed over the app's processes
	DevCPU                 float64 // percent of all cores
	RSSAvg, RSSMax         int64
	Threads                int
	PSSStart, PSSEnd       int64
	Java, Native, Graphics int64
	Frames, Janky          int
	P50, P90, P99          string
	RxDelta, TxDelta       int64
	NetOK                  bool
	AppSize, DataSize      int64
	CacheSize              int64
	Restarted              bool
}

func Run(c adb.Client, pkg string, uid int, pids []string, d, every time.Duration) (*Result, error) {
	r := &Result{}
	q := adb.Quote(pkg)
	start, err := c.Shell(30*time.Second, fmt.Sprintf(`echo "## mem"; dumpsys meminfo %s | grep -E 'TOTAL PSS|Java Heap:|Native Heap:|Graphics:'
echo "## net"; dumpsys netstats detail 2>/dev/null | grep -E '^ +%d +[0-9]+ +[0-9]+ +[0-9]+ +[0-9]+ *$' | head -1
dumpsys gfxinfo %s reset >/dev/null 2>&1`, q, uid, q))
	if err != nil && start == "" {
		return nil, err
	}
	s0 := adb.Sections(start)
	r.PSSStart, _, _, _ = mem(s0["mem"])
	rx0, tx0, ok0 := net(s0["net"])
	script := "head -1 /proc/stat"
	for _, p := range pids {
		script += fmt.Sprintf("; echo P %s $(cat /proc/%s/stat 2>/dev/null); grep -E '^(VmRSS|Threads):' /proc/%s/status 2>/dev/null", p, p, p)
	}
	var prevTotal, prevBusy, prevApp float64
	var cpuSum, rssSum float64
	deadline := time.Now().Add(d)
	t0 := time.Now()
	for i := 0; ; i++ {
		out, err := c.Shell(10*time.Second, script)
		if err != nil && out == "" {
			return nil, err
		}
		total, busy, app, rss, threads, alive := parseSample(out)
		if alive < len(pids) {
			r.Restarted = true
		}
		if i > 0 && total > prevTotal {
			cores := float64(cpuCount(out))
			cpu := (app - prevApp) / (total - prevTotal) * cores * 100
			r.DevCPU += (busy - prevBusy) / (total - prevTotal) * 100
			cpuSum += cpu
			r.CPUMax = max(r.CPUMax, cpu)
			rssSum += float64(rss)
			r.RSSMax = max(r.RSSMax, rss)
			r.Threads = max(r.Threads, threads)
			r.Samples++
		}
		prevTotal, prevBusy, prevApp = total, busy, app
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(every)
	}
	r.Window = time.Since(t0)
	if r.Samples > 0 {
		r.CPUAvg = cpuSum / float64(r.Samples)
		r.RSSAvg = int64(rssSum / float64(r.Samples))
		r.DevCPU /= float64(r.Samples)
	}
	end, err := c.Shell(30*time.Second, fmt.Sprintf(`echo "## mem"; dumpsys meminfo %s | grep -E 'TOTAL PSS|Java Heap:|Native Heap:|Graphics:'
echo "## net"; dumpsys netstats detail 2>/dev/null | grep -E '^ +%d +[0-9]+ +[0-9]+ +[0-9]+ +[0-9]+ *$' | head -1
echo "## gfx"; dumpsys gfxinfo %s | grep -E 'Total frames rendered|Janky frames:|percentile'
echo "## disk"; dumpsys diskstats | grep -E '^(Package Names|App Sizes|App Data Sizes|Cache Sizes):'`, q, uid, q))
	if err != nil && end == "" {
		return r, err
	}
	s1 := adb.Sections(end)
	r.PSSEnd, r.Java, r.Native, r.Graphics = mem(s1["mem"])
	if rx1, tx1, ok1 := net(s1["net"]); ok0 && ok1 {
		r.RxDelta, r.TxDelta, r.NetOK = rx1-rx0, tx1-tx0, true
	}
	for _, line := range strings.Split(s1["gfx"], "\n") {
		k, v, _ := strings.Cut(line, ":")
		v = strings.TrimSpace(v)
		switch {
		case strings.HasPrefix(k, "Total frames"):
			r.Frames, _ = strconv.Atoi(v)
		case strings.HasPrefix(k, "Janky frames"):
			r.Janky, _ = strconv.Atoi(strings.Fields(v + " 0")[0])
		case strings.HasPrefix(k, "50th"):
			r.P50 = v
		case strings.HasPrefix(k, "90th"):
			r.P90 = v
		case strings.HasPrefix(k, "99th"):
			r.P99 = v
		}
	}
	r.AppSize, r.DataSize, r.CacheSize = diskstats(s1["disk"], pkg)
	return r, nil
}

func parseSample(out string) (total, busy, app float64, rss int64, threads, alive int) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) > 4 && f[0] == "cpu":
			for i, v := range f[1:] {
				n, _ := strconv.ParseFloat(v, 64)
				total += n
				if i != 3 && i != 4 { // idle, iowait
					busy += n
				}
			}
		case len(f) > 2 && f[0] == "P":
			rest := strings.Join(f[2:], " ")
			if i := strings.LastIndex(rest, ")"); i > 0 {
				g := strings.Fields(rest[i+1:])
				if len(g) > 13 {
					u, _ := strconv.ParseFloat(g[11], 64)
					s, _ := strconv.ParseFloat(g[12], 64)
					app += u + s
					alive++
				}
			}
		case len(f) >= 2 && f[0] == "VmRSS:":
			n, _ := strconv.ParseInt(f[1], 10, 64)
			rss += n * 1024
		case len(f) >= 2 && f[0] == "Threads:":
			n, _ := strconv.Atoi(f[1])
			threads += n
		}
	}
	return
}

var cores = 0

func cpuCount(string) int {
	if cores == 0 {
		cores = 1
	}
	return cores
}

func SetCores(n int) {
	if n > 0 {
		cores = n
	}
}

var reKB = regexp.MustCompile(`(\d+)`)

func mem(s string) (pss, java, native, gfx int64) {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		n := int64(0)
		if m := reKB.FindStringSubmatch(t[strings.Index(t, ":")+1:]); m != nil {
			n, _ = strconv.ParseInt(m[1], 10, 64)
		}
		switch {
		case strings.HasPrefix(t, "TOTAL PSS:"):
			pss = n * 1024
		case strings.HasPrefix(t, "Java Heap:"):
			java = n * 1024
		case strings.HasPrefix(t, "Native Heap:"):
			native = n * 1024
		case strings.HasPrefix(t, "Graphics:"):
			gfx = n * 1024
		}
	}
	return
}

// A row of netstats' eBPF map: uid rxBytes rxPackets txBytes txPackets.
func net(s string) (rx, tx int64, ok bool) {
	f := strings.Fields(s)
	if len(f) < 5 {
		return 0, 0, false
	}
	rx, _ = strconv.ParseInt(f[1], 10, 64)
	tx, _ = strconv.ParseInt(f[3], 10, 64)
	return rx, tx, true
}

func diskstats(s, pkg string) (app, data, cache int64) {
	arrays := map[string][]string{}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if ok {
			arrays[k] = strings.Split(strings.Trim(v, "[]"), ",")
		}
	}
	for i, n := range arrays["Package Names"] {
		if strings.Trim(n, `"`) != pkg {
			continue
		}
		get := func(k string) int64 {
			if a := arrays[k]; i < len(a) {
				v, _ := strconv.ParseInt(strings.TrimSpace(a[i]), 10, 64)
				return v
			}
			return 0
		}
		return get("App Sizes"), get("App Data Sizes"), get("Cache Sizes")
	}
	return 0, 0, 0
}

func (r *Result) Report() string {
	var b strings.Builder
	fmt.Fprintf(&b, "cpu     avg %.0f%%, max %.0f%% of one core (all its processes); device %.0f%% busy\n", r.CPUAvg, r.CPUMax, r.DevCPU)
	fmt.Fprintf(&b, "rss     avg %s, max %s; %d threads\n", render.Bytes(r.RSSAvg), render.Bytes(r.RSSMax), r.Threads)
	fmt.Fprintf(&b, "pss     %s -> %s (java %s, native %s, graphics %s)\n", render.Bytes(r.PSSStart), render.Bytes(r.PSSEnd), render.Bytes(r.Java), render.Bytes(r.Native), render.Bytes(r.Graphics))
	if r.Frames > 0 {
		fmt.Fprintf(&b, "frames  %d rendered, %d janky (%d%%); p50 %s, p90 %s, p99 %s\n", r.Frames, r.Janky, 100*r.Janky/r.Frames, r.P50, r.P90, r.P99)
	} else {
		b.WriteString("frames  none rendered in the window (nothing moved on screen)\n")
	}
	if r.NetOK {
		fmt.Fprintf(&b, "net     received %s, sent %s (every network, native and Dart traffic)\n", render.Bytes(r.RxDelta), render.Bytes(r.TxDelta))
	}
	if r.AppSize+r.DataSize > 0 {
		fmt.Fprintf(&b, "disk    app %s, data %s, cache %s (system's last count)\n", render.Bytes(r.AppSize), render.Bytes(r.DataSize), render.Bytes(r.CacheSize))
	}
	if r.Restarted {
		b.WriteString("note    a process of the app ended during the window: numbers after it are partial\n")
	}
	return b.String()
}
