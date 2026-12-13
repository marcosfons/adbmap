package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/render"
)

type mirror struct {
	PID     int       `json:"pid"`
	Serial  string    `json:"serial"`
	Kind    string    `json:"kind"`
	File    string    `json:"file,omitempty"`
	Log     string    `json:"log"`
	Started time.Time `json:"started"`
}

func (c *ctx) mirrorPath(serial, kind string) string {
	return filepath.Join(c.paths.State, "scrcpy", serial+"-"+kind+".json")
}

func (c *ctx) mirrors(kind string) []mirror {
	files, _ := filepath.Glob(filepath.Join(c.paths.State, "scrcpy", "*-"+kind+".json"))
	var out []mirror
	for _, f := range files {
		var m mirror
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &m) != nil || !scrcpyAlive(m.PID) {
			os.Remove(f)
			continue
		}
		out = append(out, m)
	}
	return out
}

// scrcpyAlive also checks the name: a pid from an old record may belong to another program now.
func scrcpyAlive(pid int) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	out, _ := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	return strings.Contains(string(out), "scrcpy")
}

func scrcpyBin() (string, error) {
	p, err := exec.LookPath("scrcpy")
	if err != nil {
		return "", usage("scrcpy is not installed: brew install scrcpy (or your package manager)")
	}
	return p, nil
}

func (c *ctx) startScrcpy(serial, kind, file string, args []string) (*mirror, error) {
	bin, err := scrcpyBin()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(c.paths.State, "scrcpy")
	os.MkdirAll(dir, 0o755)
	m := &mirror{Serial: serial, Kind: kind, File: file, Log: filepath.Join(dir, serial+"-"+kind+".log"), Started: time.Now()}
	lf, err := os.Create(m.Log)
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	cmd := exec.Command(bin, append([]string{"-s", serial, "--no-audio"}, args...)...)
	cmd.Env = append(os.Environ(), "ADB="+c.adb)
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	m.PID = cmd.Process.Pid
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	for i := 0; i < 30; i++ {
		select {
		case <-exited:
			return nil, fmt.Errorf("scrcpy exited: %s", tailFile(m.Log, 6))
		case <-time.After(100 * time.Millisecond):
		}
		if b, _ := os.ReadFile(m.Log); strings.Contains(string(b), "Device:") || strings.Contains(string(b), "Recording started") {
			break
		}
	}
	b, _ := json.Marshal(m)
	return m, config.WriteAtomic(c.mirrorPath(serial, kind), b)
}

func tailFile(path string, n int) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func stopScrcpy(m mirror) {
	syscall.Kill(m.PID, syscall.SIGINT) // SIGINT lets scrcpy finish the mp4's index
	for i := 0; i < 100 && scrcpyAlive(m.PID); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if scrcpyAlive(m.PID) {
		syscall.Kill(m.PID, syscall.SIGKILL)
	}
}

func (c *ctx) stopMirrors(kind string, all bool) ([]mirror, error) {
	ms := c.mirrors(kind)
	if !all && c.devWord != "" {
		cl, err := c.device()
		if err != nil {
			return nil, err
		}
		var keep []mirror
		for _, m := range ms {
			if m.Serial == cl.Serial {
				keep = append(keep, m)
			}
		}
		ms = keep
	}
	if len(ms) > 1 && !all {
		return nil, usage("%d run; name the device or --all", len(ms))
	}
	for _, m := range ms {
		stopScrcpy(m)
		os.Remove(c.mirrorPath(m.Serial, kind))
	}
	return ms, nil
}

// cmdWatch opens a scrcpy window on a device, a headless emulator included, so the person sees
// what the agent does; it runs on its own until closed or `adbmap watch stop`.
func cmdWatch(c *ctx) error {
	if len(c.args) > 0 && c.args[0] == "stop" {
		ms, err := c.stopMirrors("watch", c.has("all"))
		if err != nil {
			return err
		}
		if len(ms) == 0 {
			c.out.P("no adbmap window is open")
		}
		for _, m := range ms {
			c.out.P("closed the window of %s", m.Serial)
		}
		return nil
	}
	if len(c.args) > 0 && c.args[0] == "list" {
		ms := c.mirrors("watch")
		if len(ms) == 0 {
			c.out.P("no adbmap window is open")
		}
		for _, m := range ms {
			c.out.P("%s: window opened %s (pid %d)", m.Serial, render.Ago(m.Started), m.PID)
		}
		return nil
	}
	cl, err := c.device()
	if err != nil {
		return err
	}
	for _, m := range c.mirrors("watch") {
		if m.Serial == cl.Serial {
			c.out.P("%s already has a window (pid %d); adbmap watch stop closes it", cl.Serial, m.PID)
			return nil
		}
	}
	title := "adbmap " + firstOf(c.devWord, cl.Serial)
	args := []string{"--window-title", title, "--max-size", strconv.Itoa(c.num("size", 1024))}
	if c.has("view-only") {
		args = append(args, "--no-control")
	} else {
		args = append(args, "--stay-awake") // scrcpy refuses it without control
	}
	if c.has("top") {
		args = append(args, "--always-on-top")
	}
	if c.has("touches") {
		args = append(args, "--show-touches")
	}
	m, err := c.startScrcpy(cl.Serial, "watch", "", append(args, c.pass...))
	if err != nil {
		return err
	}
	c.out.P("window %q open for %s (pid %d)%s; adbmap watch stop closes it", title, cl.Serial, m.PID, map[bool]string{true: ", view only", false: ""}[c.has("view-only")])
	return nil
}

// cmdRecord records the screen to an mp4 with scrcpy, without a window: `--for DUR` waits for it,
// otherwise it runs until `adbmap record stop`.
func cmdRecord(c *ctx) error {
	if len(c.args) > 0 && c.args[0] == "stop" {
		ms, err := c.stopMirrors("record", c.has("all"))
		if err != nil {
			return err
		}
		if len(ms) == 0 {
			c.out.P("no recording runs")
		}
		for _, m := range ms {
			c.reportRecording(m)
		}
		return nil
	}
	cl, err := c.device()
	if err != nil {
		return err
	}
	for _, m := range c.mirrors("record") {
		if m.Serial == cl.Serial {
			return fmt.Errorf("%s is already recording to %s since %s; adbmap record stop", cl.Serial, config.Short(m.File), render.Ago(m.Started))
		}
	}
	name := "rec"
	if len(c.args) > 0 {
		name = strings.Join(c.args, "-")
	}
	dir := filepath.Join(c.paths.Cache, "recordings", cl.Serial, time.Now().Format("2006-01-02"))
	os.MkdirAll(dir, 0o755)
	file := filepath.Join(dir, name+"-"+time.Now().Format("150405")+".mp4")
	args := []string{"--no-window", "--no-control", "--record", file, "--max-size", strconv.Itoa(c.num("size", 720)), "--max-fps", strconv.Itoa(c.num("fps", 30))}
	limit := c.dur("for", 0)
	if limit > 0 {
		args = append(args, "--time-limit", strconv.Itoa(int(limit.Seconds()+0.5)))
	}
	m, err := c.startScrcpy(cl.Serial, "record", file, append(args, c.pass...))
	if err != nil {
		return err
	}
	if limit == 0 {
		c.out.P("recording %s to %s (pid %d); adbmap record stop ends it", cl.Serial, config.Short(file), m.PID)
		return nil
	}
	for deadline := time.Now().Add(limit + 20*time.Second); scrcpyAlive(m.PID) && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
	}
	if scrcpyAlive(m.PID) {
		stopScrcpy(*m)
	}
	os.Remove(c.mirrorPath(cl.Serial, "record"))
	c.reportRecording(*m)
	return nil
}

func (c *ctx) reportRecording(m mirror) {
	fi, err := os.Stat(m.File)
	if err != nil || fi.Size() == 0 {
		c.out.P("%s: no video was written; scrcpy said:\n%s", m.Serial, tailFile(m.Log, 6))
		return
	}
	c.out.P("%s: %s, recorded for %s, %s", m.Serial, config.Short(m.File), render.Dur(time.Since(m.Started)), render.Bytes(fi.Size()))
}
