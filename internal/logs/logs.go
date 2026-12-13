package logs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/config"
)

type Line struct {
	Epoch float64
	UID   string
	PID   string
	Level byte
	Tag   string
	Msg   string
}

func (l Line) Time() time.Time {
	return time.Unix(int64(l.Epoch), int64((l.Epoch-float64(int64(l.Epoch)))*1e9))
}

func Read(c adb.Client, since float64, buffers string) ([]Line, error) {
	if buffers == "" {
		buffers = "main,system,crash"
	}
	cmd := "logcat -d -v epoch,uid -b " + buffers
	if since > 0 {
		cmd += fmt.Sprintf(" -T %.3f", since)
	}
	out, err := c.Shell(60*time.Second, cmd)
	if err != nil && out == "" {
		return nil, err
	}
	return Parse(out), nil
}

// "-v epoch,uid" lines: EPOCH UID PID TID LEVEL TAG: MESSAGE.
func Parse(s string) []Line {
	var ls []Line
	for _, raw := range strings.Split(s, "\n") {
		f := strings.Fields(raw)
		if len(f) < 6 || strings.HasPrefix(raw, "-----") {
			continue
		}
		ep, err := strconv.ParseFloat(f[0], 64)
		if err != nil || len(f[4]) != 1 {
			continue
		}
		// The tag ends at the first ": " after the level; tags can carry padding spaces.
		i := strings.Index(raw, " "+f[4]+" ")
		rest := ""
		if i >= 0 {
			rest = raw[i+3:]
		}
		tag, msg, ok := strings.Cut(rest, ": ")
		if !ok {
			tag, msg = strings.TrimSuffix(rest, ":"), ""
		}
		ls = append(ls, Line{Epoch: ep, UID: f[1], PID: f[2], Level: f[4][0], Tag: strings.TrimSpace(tag), Msg: msg})
	}
	return ls
}

var systemTags = map[string]bool{"ActivityManager": true, "ActivityTaskManager": true, "AndroidRuntime": true, "libc": true,
	"DEBUG": true, "lowmemorykiller": true, "PackageManager": true, "InputDispatcher": true, "ProcessList": true,
	"tombstoned": true, "NotificationService": true}

// By uid, not pid: a restarted app keeps its earlier lines. logcat's own --uid filter returns
// nothing for the shell user, so the filter runs here.
func Filter(ls []Line, uid int, pids []string, pkg string, tags []string) []Line {
	uids := map[string]bool{strconv.Itoa(uid): true, fmt.Sprintf("u0_a%d", uid-10000): true}
	pidSet := map[string]bool{}
	for _, p := range pids {
		pidSet[p] = true
	}
	tagSet := map[string]bool{}
	for _, t := range tags {
		tagSet[t] = true
	}
	var out []Line
	for _, l := range ls {
		switch {
		case uid > 0 && uids[l.UID], pidSet[l.PID], tagSet[l.Tag]:
			out = append(out, l)
		case pkg != "" && systemTags[l.Tag] && l.Level != 'V' && l.Level != 'D' && strings.Contains(l.Msg, pkg):
			out = append(out, l)
		}
	}
	return out
}

var (
	reDartFrame = regexp.MustCompile(`^#\d+\s+\S`)
	reJavaFrame = regexp.MustCompile(`^\s*at [\w$.<>]+\(`)
	reCrash     = regexp.MustCompile(`FATAL EXCEPTION|ANR in |Fatal signal|EXCEPTION CAUGHT BY|Unhandled Exception|has died|Killing \d+:`)
	reInstall   = regexp.MustCompile(`killDueToPackageUpdate|pkg removed|installPackage|deletePackage`)
)

type Rendered struct {
	Lines           []string
	Total, E, W     int
	Crashes         []string
	First, Last     float64
	Folded, Repeats int
}

func Render(ls []Line, minLevel byte, grep *regexp.Regexp) Rendered {
	r := Rendered{}
	frames, lastKey, rep := 0, "", 0
	flushRep := func() {
		if rep > 0 {
			r.Lines = append(r.Lines, fmt.Sprintf("      (same line %d more times)", rep))
			r.Repeats += rep
			rep = 0
		}
	}
	for _, l := range ls {
		if levelRank(l.Level) < levelRank(minLevel) {
			continue
		}
		msg := strings.TrimRight(l.Msg, " ")
		if grep != nil && !grep.MatchString(l.Tag+": "+msg) {
			continue
		}
		r.Total++
		if r.First == 0 {
			r.First = l.Epoch
		}
		r.Last = l.Epoch
		switch l.Level {
		case 'E', 'F':
			r.E++
		case 'W':
			r.W++
		}
		if reCrash.MatchString(msg) && !reInstall.MatchString(msg) && len(r.Crashes) < 8 {
			r.Crashes = append(r.Crashes, l.Time().Format("15:04:05")+" "+l.Tag+": "+clip(msg, 160))
		}
		isFrame := reDartFrame.MatchString(msg) || reJavaFrame.MatchString(msg) || strings.Contains(msg, "<asynchronous suspension>")
		if isFrame {
			frames++
			if frames > 3 {
				r.Folded++
				continue
			}
		} else {
			if frames > 3 {
				r.Lines = append(r.Lines, fmt.Sprintf("      (%d more frames)", frames-3))
			}
			frames = 0
		}
		key := l.Tag + "|" + msg
		if key == lastKey {
			rep++
			continue
		}
		flushRep()
		lastKey = key
		r.Lines = append(r.Lines, fmt.Sprintf("%s %c %s: %s", l.Time().Format("15:04:05.000"), l.Level, l.Tag, clip(msg, 400)))
	}
	if frames > 3 {
		r.Lines = append(r.Lines, fmt.Sprintf("      (%d more frames)", frames-3))
	}
	flushRep()
	return r
}

func levelRank(b byte) int {
	return strings.IndexByte("VDIWEF", b)
}

type marks map[string]float64

func markFile(state string) string { return filepath.Join(state, "log-marks.json") }

func GetMark(state, serial, pkg string) float64 {
	m := marks{}
	if b, err := os.ReadFile(markFile(state)); err == nil {
		json.Unmarshal(b, &m)
	}
	return m[serial+"|"+pkg]
}

func SetMark(state, serial, pkg string, epoch float64) {
	unlock, err := config.Lock(markFile(state) + ".lock")
	if err != nil {
		return
	}
	defer unlock()
	m := marks{}
	if b, err := os.ReadFile(markFile(state)); err == nil {
		json.Unmarshal(b, &m)
	}
	m[serial+"|"+pkg] = epoch
	b, _ := json.Marshal(m)
	config.WriteAtomic(markFile(state), b)
}

// Marks use the device clock: logcat -T compares against it, and the host's may differ.
func DeviceNow(c adb.Client) float64 {
	out, err := c.Shell(5*time.Second, "date +%s")
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseFloat(strings.TrimSpace(out), 64)
	return n
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}
