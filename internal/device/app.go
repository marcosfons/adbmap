package device

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
)

type App struct {
	Package     string
	UID         int
	Version     string
	Code        string
	TargetSDK   string
	Debuggable  bool
	ABI         string
	Installed   string
	Updated     string
	APKs        []string
	PIDs        []string
	Activity    string
	DataDir     string
	Permissions []string
	Denied      []string
}

func (a *App) UIDName() string {
	if a.UID >= 10000 {
		return fmt.Sprintf("u0_a%d", a.UID-10000)
	}
	return fmt.Sprint(a.UID)
}

var (
	reUID  = regexp.MustCompile(`(?:appId|userId)=(\d+)`)
	rePerm = regexp.MustCompile(`^\s+(android\.permission\.[A-Z_]+|[a-z][\w.]+\.permission\.[A-Z_]+): granted=(true|false)`)
)

func ReadApp(c adb.Client, pkg string) (*App, error) {
	q := adb.Quote(pkg)
	out, err := c.Shell(15*time.Second, `
echo "## pkg"; dumpsys package `+q+` 2>/dev/null | grep -E '(appId|userId)=|versionName=|versionCode=|pkgFlags=|primaryCpuAbi=|firstInstallTime=|lastUpdateTime=|dataDir=|: granted='
echo "## path"; pm path `+q+` 2>/dev/null
echo "## pid"; pidof `+q+`; ps -A -o PID=,NAME= | grep -E " `+regexp.QuoteMeta(pkg)+`(:|$)" | awk '{print $1}'
echo "## activity"; cmd package resolve-activity --brief `+q+` 2>/dev/null | tail -1`)
	if err != nil && out == "" {
		return nil, err
	}
	s := adb.Sections(out)
	if strings.TrimSpace(s["path"]) == "" {
		return nil, nil
	}
	a := &App{Package: pkg}
	seenPerm := map[string]bool{}
	for _, line := range strings.Split(s["pkg"], "\n") {
		t := strings.TrimSpace(line)
		if m := reUID.FindStringSubmatch(t); m != nil && a.UID == 0 {
			fmt.Sscan(m[1], &a.UID)
		}
		if m := rePerm.FindStringSubmatch(line); m != nil {
			name := strings.TrimPrefix(m[1], "android.permission.")
			if seenPerm[name] {
				continue
			}
			seenPerm[name] = true
			if m[2] == "true" {
				a.Permissions = append(a.Permissions, name)
			} else {
				a.Denied = append(a.Denied, name)
			}
			continue
		}
		for _, f := range strings.Fields(t) {
			k, v, ok := strings.Cut(f, "=")
			if !ok {
				continue
			}
			switch k {
			case "versionName":
				a.Version = v
			case "versionCode":
				a.Code = v
			case "targetSdk":
				a.TargetSDK = v
			case "primaryCpuAbi":
				a.ABI = v
			case "dataDir":
				a.DataDir = v
			}
		}
		if strings.HasPrefix(t, "pkgFlags=") && strings.Contains(t, "DEBUGGABLE") {
			a.Debuggable = true
		}
		if strings.HasPrefix(t, "firstInstallTime=") && a.Installed == "" {
			a.Installed = strings.TrimPrefix(t, "firstInstallTime=")
		}
		if strings.HasPrefix(t, "lastUpdateTime=") && a.Updated == "" {
			a.Updated = strings.TrimPrefix(t, "lastUpdateTime=")
		}
	}
	for _, line := range strings.Split(s["path"], "\n") {
		if p := strings.TrimPrefix(strings.TrimSpace(line), "package:"); p != "" {
			a.APKs = append(a.APKs, p)
		}
	}
	seen := map[string]bool{}
	for _, p := range strings.Fields(s["pid"]) {
		if !seen[p] {
			seen[p] = true
			a.PIDs = append(a.PIDs, p)
		}
	}
	sort.Strings(a.PIDs)
	if act := strings.TrimSpace(s["activity"]); strings.Contains(act, "/") {
		a.Activity = act
	}
	sort.Strings(a.Permissions)
	sort.Strings(a.Denied)
	return a, nil
}

func Installed(c adb.Client, candidates []string) []string {
	out, err := c.Shell(10*time.Second, "pm list packages 2>/dev/null")
	if err != nil {
		return nil
	}
	have := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		have[strings.TrimPrefix(strings.TrimSpace(line), "package:")] = true
	}
	var r []string
	for _, p := range candidates {
		if have[p] {
			r = append(r, p)
		}
	}
	return r
}

// Versions names the first installed candidate and its version, in one round trip.
func Versions(c adb.Client, candidates []string) string {
	var b strings.Builder
	for _, p := range candidates {
		fmt.Fprintf(&b, "v=$(dumpsys package %s 2>/dev/null | grep -m1 versionName=); [ -n \"$v\" ] && echo %s ${v#*=} && exit 0; ", adb.Quote(p), adb.Quote(p))
	}
	out, _ := c.Shell(10*time.Second, b.String())
	return strings.TrimSpace(out)
}

func Packages(c adb.Client, all bool, filter string) ([]string, error) {
	flag := "-3"
	if all {
		flag = ""
	}
	out, err := c.Shell(15*time.Second, "pm list packages "+flag+" 2>/dev/null")
	if err != nil {
		return nil, err
	}
	var r []string
	for _, line := range strings.Split(out, "\n") {
		p := strings.TrimPrefix(strings.TrimSpace(line), "package:")
		if p != "" && (filter == "" || strings.Contains(strings.ToLower(p), strings.ToLower(filter))) {
			r = append(r, p)
		}
	}
	sort.Strings(r)
	return r, nil
}

func APKHash(c adb.Client, a *App) string {
	if len(a.APKs) != 1 {
		return ""
	}
	out, err := c.Shell(30*time.Second, "sha256sum "+adb.Quote(a.APKs[0])+" 2>/dev/null")
	if err != nil {
		return ""
	}
	f := strings.Fields(out)
	if len(f) == 0 || len(f[0]) != 64 {
		return ""
	}
	return f[0]
}

func Start(c adb.Client, a *App, activity string) (time.Duration, error) {
	target := activity
	if target == "" {
		target = a.Activity
	}
	if strings.HasPrefix(target, ".") {
		target = a.Package + "/" + target
	}
	start := time.Now()
	var cmd string
	if target != "" {
		cmd = "am start -W -n " + adb.Quote(target) + " 2>&1 | grep -E 'Status|TotalTime|Error'"
	} else {
		cmd = "monkey -p " + adb.Quote(a.Package) + " -c android.intent.category.LAUNCHER 1 >/dev/null 2>&1; echo Status: ok"
	}
	out, err := c.Shell(30*time.Second, cmd)
	if err != nil {
		return 0, err
	}
	if strings.Contains(out, "Error") {
		return 0, fmt.Errorf("%s", strings.TrimSpace(out))
	}
	return time.Since(start), nil
}

// A force-stopped app gets no push until it is opened again; am kill on a backgrounded app
// is what the system does under memory pressure, so pushes still arrive.
func Kill(c adb.Client, pkg string) error {
	_, err := c.Shell(10*time.Second, "input keyevent KEYCODE_HOME; sleep 0.5; am kill "+adb.Quote(pkg))
	return err
}

func ForceStop(c adb.Client, pkg string) error {
	_, err := c.Shell(10*time.Second, "am force-stop "+adb.Quote(pkg))
	return err
}

func Clear(c adb.Client, pkg string) (string, error) {
	return c.Shell(20*time.Second, "pm clear "+adb.Quote(pkg))
}

func Permission(c adb.Client, pkg, perm string, grant bool) error {
	if !strings.Contains(perm, ".") {
		perm = "android.permission." + strings.ToUpper(perm)
	}
	verb := "revoke"
	if grant {
		verb = "grant"
	}
	out, err := c.Shell(10*time.Second, "pm "+verb+" "+adb.Quote(pkg)+" "+adb.Quote(perm)+" 2>&1")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("%s", strings.TrimSpace(out))
	}
	return nil
}

func AppOp(c adb.Client, pkg, op, mode string) (string, error) {
	if mode == "" {
		return c.Shell(10*time.Second, "appops get "+adb.Quote(pkg)+" "+adb.Quote(op)+" 2>&1")
	}
	return c.Shell(10*time.Second, "appops set "+adb.Quote(pkg)+" "+adb.Quote(op)+" "+adb.Quote(mode)+" 2>&1; appops get "+adb.Quote(pkg)+" "+adb.Quote(op))
}
