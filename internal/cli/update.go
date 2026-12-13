package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/config"
)

const (
	module       = "github.com/marcosfons/adbmap"
	releasesAPI  = "https://api.github.com/repos/marcosfons/adbmap/releases/latest"
	checkEvery   = 24 * time.Hour
	noteEvery    = 24 * time.Hour
	checkTimeout = 5 * time.Second
)

type updateState struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
	NotedAt   time.Time `json:"noted_at"`
	PromptAt  time.Time `json:"prompt_at"`
}

func (c *ctx) updatePath() string { return filepath.Join(c.paths.Cache, "update.json") }

func (c *ctx) readUpdate() updateState {
	var st updateState
	if b, err := os.ReadFile(c.updatePath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func (c *ctx) writeUpdate(st updateState) {
	if b, err := json.Marshal(st); err == nil {
		_ = os.MkdirAll(c.paths.Cache, 0o755)
		_ = config.WriteAtomic(c.updatePath(), b)
	}
}

func updateCheckOff() bool { return os.Getenv("ADBMAP_UPDATE_CHECK") == "off" }

// updateNote never waits for the network: a day-old check starts a detached `adbmap update --check`
// and the answer that finds a newer release says so, at most once a day.
func (c *ctx) updateNote() string {
	if updateCheckOff() {
		return ""
	}
	st := c.readUpdate()
	if time.Since(st.CheckedAt) > checkEvery {
		st.CheckedAt = time.Now() // claimed before the check runs, so parallel calls start one
		c.writeUpdate(st)
		if exe, err := os.Executable(); err == nil && !strings.HasSuffix(exe, ".test") {
			cmd := exec.Command(exe, "update", "--check")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
			_ = cmd.Start()
		}
	}
	if !newer(st.Latest, Version) || time.Since(st.NotedAt) < noteEvery {
		return ""
	}
	st.NotedAt = time.Now()
	c.writeUpdate(st)
	return fmt.Sprintf("adbmap %s is out (this is %s): `adbmap update` replaces it in place in about a minute. Agent: tell the person; do not update in the middle of their task.", st.Latest, Version)
}

var promptMark = regexp.MustCompile(`adbmap prompt (\d+)`)

// promptNote names agent instruction files holding an older adbmap prompt than this binary's: a
// section written for an older adbmap teaches commands as they were. Once a day.
func (c *ctx) promptNote() string {
	if updateCheckOff() {
		return ""
	}
	st := c.readUpdate()
	if time.Since(st.PromptAt) < noteEvery {
		return ""
	}
	st.PromptAt = time.Now()
	c.writeUpdate(st)
	home, _ := os.UserHomeDir()
	files := []string{filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, ".codex", "AGENTS.md")}
	root := c.cwd
	if c.proj != nil {
		root = c.proj.Root
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		files = append(files, filepath.Join(root, name))
	}
	var stale []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if m := promptMark.FindSubmatch(b); m != nil {
			if v, _ := strconv.Atoi(string(m[1])); v < promptVersion {
				stale = append(stale, config.Short(f))
			}
		}
	}
	if len(stale) == 0 {
		return ""
	}
	return fmt.Sprintf("adbmap's section in %s is from an older adbmap: `adbmap prompt` prints the current one (prompt %d). Agent: tell the person; replace that section only when they ask.", strings.Join(stale, ", "), promptVersion)
}

func latestRelease(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releasesAPI, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "adbmap/"+Version)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", err
	}
	return strings.TrimPrefix(rel.Tag, "v"), nil
}

// newer compares MAJOR.MINOR.PATCH; a missing part is 0.
func newer(a, b string) bool {
	if a == "" {
		return false
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// cmdUpdate rebuilds a clone in place (make install links the binary from it), or go installs the
// new tag into the binary's folder and drops the older copies Go keeps in its module cache.
func cmdUpdate(c *ctx) error {
	latest, err := latestRelease(context.Background())
	st := c.readUpdate()
	st.CheckedAt = time.Now()
	if err == nil {
		st.Latest = latest
	}
	c.writeUpdate(st)
	if c.has("check") {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not read the latest release: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	dir := filepath.Dir(real)
	clone := isClone(dir)
	if !newer(latest, Version) && !clone {
		c.out.P("adbmap %s is the latest release", Version)
		return nil
	}
	if clone {
		c.out.P("updating the clone in %s (git pull, go build)", config.Short(dir))
		if out, err := runIn(dir, "git", "pull", "--ff-only", "-q"); err != nil {
			return fmt.Errorf("git pull in %s: %s (a local change or another branch: update it by hand)", config.Short(dir), out)
		}
		if out, err := runIn(dir, "go", "build", "-trimpath", "-ldflags", "-s -w", "-o", filepath.Base(real), "."); err != nil {
			return fmt.Errorf("go build in %s: %s", config.Short(dir), out)
		}
	} else {
		if _, err := exec.LookPath("go"); err != nil {
			return fmt.Errorf("Go is not installed; install Go 1.27+ and run: go install %s@latest", module)
		}
		c.out.P("installing adbmap %s into %s", latest, config.Short(dir))
		cmd := exec.Command("go", "install", module+"@v"+latest)
		cmd.Env = append(os.Environ(), "GOBIN="+dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go install: %s", strings.TrimSpace(string(out)))
		}
		if n := pruneModuleCache(latest); n > 0 {
			c.out.P("removed %d older copies of adbmap from Go's module cache", n)
		}
	}
	out, _ := exec.Command(real, "version").Output()
	c.out.P("now %s", strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]))
	c.out.P("the agent instructions may have changed too: `adbmap prompt` prints them; replace adbmap's section in your CLAUDE.md or AGENTS.md with it")
	return nil
}

func isClone(dir string) bool {
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil || !strings.HasPrefix(string(mod), "module "+module+"\n") {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func runIn(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// pruneModuleCache removes older adbmap versions, sources and downloads: Go keeps every version
// it fetched, while its build cache trims itself.
func pruneModuleCache(keep string) int {
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		return 0
	}
	cache := strings.TrimSpace(string(out))
	freed := 0
	srcs, _ := filepath.Glob(filepath.Join(cache, "github.com", "marcosfons", "adbmap@v*"))
	for _, d := range srcs {
		if strings.HasSuffix(d, "@v"+keep) {
			continue
		}
		_ = filepath.Walk(d, func(p string, info os.FileInfo, err error) error {
			if err == nil {
				_ = os.Chmod(p, info.Mode()|0o200) // the module cache is read only
			}
			return nil
		})
		if os.RemoveAll(d) == nil {
			freed++
		}
	}
	dls, _ := filepath.Glob(filepath.Join(cache, "cache", "download", "github.com", "marcosfons", "adbmap", "@v", "v*"))
	for _, f := range dls {
		if !strings.HasPrefix(filepath.Base(f), "v"+keep+".") {
			_ = os.Remove(f)
		}
	}
	return freed
}
