package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

type Pkg struct {
	ID, Installed, Available, Desc string
}

func sdkmanager(sdk string) string {
	return filepath.Join(sdk, "cmdline-tools", "latest", "bin", "sdkmanager")
}

// List is sdkmanager's installed packages and updates. The listing goes to the network and
// takes seconds, so it is kept a day unless refresh.
func List(sdk, cache string, refresh bool) (installed, updates []Pkg, at time.Time, err error) {
	f := filepath.Join(cache, "sdk-list.txt")
	fi, statErr := os.Stat(f)
	if refresh || statErr != nil || time.Since(fi.ModTime()) > 24*time.Hour {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		out, e := exec.CommandContext(ctx, sdkmanager(sdk), "--list").Output()
		if e != nil {
			return nil, nil, time.Time{}, fmt.Errorf("sdkmanager --list: %w", e)
		}
		os.MkdirAll(cache, 0o755)
		os.WriteFile(f, out, 0o644)
		fi, _ = os.Stat(f)
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	installed, updates = Parse(string(b))
	return installed, updates, fi.ModTime(), nil
}

func Parse(s string) (installed, updates []Pkg) {
	section := ""
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		low := strings.ToLower(t)
		switch {
		case strings.HasPrefix(low, "installed packages:"):
			section = "i"
			continue
		case strings.HasPrefix(low, "available packages:"):
			section = "a"
			continue
		case strings.HasPrefix(low, "available updates:"):
			section = "u"
			continue
		}
		if section != "i" && section != "u" || t == "" || strings.HasPrefix(t, "Path") || strings.HasPrefix(t, "---") {
			continue
		}
		var cols []string
		if strings.Contains(t, "|") {
			for _, c := range strings.Split(t, "|") {
				cols = append(cols, strings.TrimSpace(c))
			}
		} else {
			cols = reWide.Split(t, -1)
		}
		if len(cols) < 2 || cols[0] == "ID" || cols[0] == "Path" {
			continue
		}
		p := Pkg{ID: strings.ReplaceAll(cols[0], "/", ";"), Installed: cols[1]}
		rest := cols[2:]
		if len(rest) > 1 && rest[0] == "->" {
			p.Available, rest = rest[1], rest[2:]
		} else if section == "u" && len(rest) > 0 {
			p.Available, rest = rest[0], rest[1:]
		}
		if len(rest) > 0 {
			p.Desc = rest[0]
		}
		if section == "i" {
			installed = append(installed, p)
		}
		if p.Available != "" && p.Available != p.Installed && !hasID(updates, p.ID) {
			updates = append(updates, p)
		}
	}
	return installed, updates
}

// sdkmanager separates columns with two or more spaces; descriptions hold single spaces.
var reWide = regexp.MustCompile(`\s{2,}`)

func hasID(ps []Pkg, id string) bool {
	for _, p := range ps {
		if p.ID == id {
			return true
		}
	}
	return false
}

// Install installs or updates packages, accepting their licenses.
func Install(sdk string, ids []string) (string, error) {
	cmd := exec.Command(sdkmanager(sdk), ids...)
	cmd.Stdin = strings.NewReader(strings.Repeat("y\n", 30))
	out, err := cmd.CombinedOutput()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var keep []string
	for _, l := range lines {
		if !strings.Contains(l, "[=") && !strings.Contains(l, "Unzipping") && strings.TrimSpace(l) != "" {
			keep = append(keep, strings.TrimSpace(l))
		}
	}
	return strings.Join(keep, "\n"), err
}

// CLIInfo is the Android CLI's version and, when it says so, the newer one out.
func CLIInfo(path string) (version, newer string) {
	out, _ := exec.Command(path, "--version").CombinedOutput()
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if m := regexp.MustCompile(`new version .*\(([\d.]+)\)`).FindStringSubmatch(l); m != nil {
			newer = m[1]
		} else if regexp.MustCompile(`^[\d.]+$`).MatchString(l) && version == "" {
			version = l
		}
	}
	return
}

// CLIPublished is when Google published the latest Android CLI: its download's Last-Modified.
func CLIPublished() time.Time {
	plat := map[string]string{"darwin/arm64": "darwin_arm64", "darwin/amd64": "darwin_x86_64", "linux/amd64": "linux_x86_64"}[runtime.GOOS+"/"+runtime.GOARCH]
	if plat == "" {
		return time.Time{}
	}
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Head("https://dl.google.com/android/cli/latest/" + plat + "/android")
	if err != nil {
		return time.Time{}
	}
	resp.Body.Close()
	t, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return t
}

// StudioLatest is the version Homebrew's cask offers, "" without Homebrew.
func StudioLatest() string {
	if _, err := exec.LookPath("brew"); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "brew", "info", "--cask", "--json=v2", "android-studio")
	cmd.Env = append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	var v struct {
		Casks []struct {
			Version string `json:"version"`
		} `json:"casks"`
	}
	if json.Unmarshal(out, &v) != nil || len(v.Casks) == 0 {
		return ""
	}
	return strings.Split(v.Casks[0].Version, ",")[0]
}
