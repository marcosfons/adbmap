package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/marcosfons/adbmap/internal/config"
)

type Session struct {
	ID        string    `json:"id"`
	Serial    string    `json:"serial"`
	Root      string    `json:"root"`
	Package   string    `json:"package"`
	PID       int       `json:"pid"`
	PIDFile   string    `json:"pid_file"`
	FIFO      string    `json:"fifo"`
	Log       string    `json:"log"`
	Started   time.Time `json:"started"`
	Ready     time.Time `json:"ready"`
	VMService string    `json:"vm_service"`
	DevTools  string    `json:"devtools"`
	Args      []string  `json:"args"`
	Reloads   int       `json:"reloads"`
	Restarts  int       `json:"restarts"`
}

func runsDir(state string) string { return filepath.Join(state, "runs") }

func SessionID(serial, root string) string {
	s := sha256.Sum256([]byte(root))
	return serial + "-" + hex.EncodeToString(s[:4])
}

func Sessions(state string) []*Session {
	files, _ := filepath.Glob(filepath.Join(runsDir(state), "*.json"))
	var out []*Session
	for _, f := range files {
		s := &Session{}
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, s) != nil {
			continue
		}
		if !s.Alive() {
			s.cleanup()
			continue
		}
		out = append(out, s)
	}
	return out
}

func Find(state, serial, root string) *Session {
	for _, s := range Sessions(state) {
		if s.Serial == serial && (root == "" || s.Root == root) {
			return s
		}
	}
	return nil
}

func (s *Session) Alive() bool {
	pid := s.toolPID()
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

// Signals must reach the flutter tool's Dart process, which the pid file names; the process
// started here is a wrapper script.
func (s *Session) toolPID() int {
	if b, err := os.ReadFile(s.PIDFile); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			return n
		}
	}
	return s.PID
}

func (s *Session) save(state string) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	return config.WriteAtomic(filepath.Join(runsDir(state), s.ID+".json"), b)
}

func (s *Session) cleanup() {
	os.Remove(s.FIFO)
	os.Remove(s.PIDFile)
	os.Remove(strings.TrimSuffix(s.Log, ".log") + ".json")
}

var (
	reVM       = regexp.MustCompile(`(?:Dart VM Service|VM Service|Observatory) .*available at: (http://\S+)`)
	reDevTools = regexp.MustCompile(`DevTools debugger and profiler .*available at: (http://\S+)`)
)

// flutter run quits at the end of its input, so stdin is a FIFO this process also holds open;
// writing q to it stops the run cleanly.
func Start(state string, p *config.Project, serial, pkg string, extra []string, timeout time.Duration) (*Session, error) {
	id := SessionID(serial, p.Root)
	dir := runsDir(state)
	os.MkdirAll(dir, 0o755)
	s := &Session{ID: id, Serial: serial, Root: p.Root, Package: pkg, Started: time.Now(),
		PIDFile: filepath.Join(dir, id+".pid"), FIFO: filepath.Join(dir, id+".in"), Log: filepath.Join(dir, id+".log")}
	os.Remove(s.FIFO)
	os.Remove(s.PIDFile)
	if err := syscall.Mkfifo(s.FIFO, 0o600); err != nil {
		return nil, fmt.Errorf("mkfifo: %w", err)
	}
	in, err := os.OpenFile(s.FIFO, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	lf, err := os.Create(s.Log)
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	args := append([]string{"-n", "10"}, FlutterCmd(p.Root)...)
	args = append(args, "run", "-d", serial, "--pid-file", s.PIDFile)
	args = append(args, p.RunArgs...)
	args = append(args, extra...)
	s.Args = args[2:]
	cmd := exec.Command("nice", args...)
	cmd.Dir = p.Root
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start flutter run: %w", err)
	}
	s.PID = cmd.Process.Pid
	go cmd.Wait()
	if err := s.save(state); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(400 * time.Millisecond)
		log, _ := os.ReadFile(s.Log)
		text := string(log)
		if m := reVM.FindStringSubmatch(text); m != nil && s.VMService == "" {
			s.VMService = m[1]
		}
		if m := reDevTools.FindStringSubmatch(text); m != nil {
			s.DevTools = m[1]
		}
		if s.VMService != "" && (strings.Contains(text, "Flutter run key commands") || strings.Contains(text, "To hot reload")) {
			s.Ready = time.Now()
			s.save(state)
			return s, nil
		}
		if cmd.ProcessState != nil || syscall.Kill(s.PID, 0) != nil {
			s.cleanup()
			return nil, fmt.Errorf("flutter run exited:\n%s", errorLines(text, 25))
		}
	}
	return s, fmt.Errorf("flutter run did not report a running app within %s (still running, pid %d); its log: %s", timeout, s.PID, config.Short(s.Log))
}

// flutter run takes SIGUSR1 as a hot reload and SIGUSR2 as a hot restart (its --pid-file help).
func Signal(state string, s *Session, restart bool) (string, time.Duration, error) {
	off := fileSize(s.Log)
	sig, want := syscall.SIGUSR1, regexp.MustCompile(`Reloaded \d+ of \d+ librar|Reloaded \d+ librar`)
	if restart {
		sig, want = syscall.SIGUSR2, regexp.MustCompile(`Restarted application in`)
	}
	pid := s.toolPID()
	start := time.Now()
	if err := syscall.Kill(pid, sig); err != nil {
		return "", 0, fmt.Errorf("signal flutter run (pid %d): %w", pid, err)
	}
	bad := regexp.MustCompile(`(?i)hot reload was rejected|try performing a hot restart|compilation failed|Error: |was not able to|Lost connection to device`)
	for time.Since(start) < 90*time.Second {
		time.Sleep(150 * time.Millisecond)
		text := readFrom(s.Log, off)
		if want.MatchString(text) || (bad.MatchString(text) && time.Since(start) > 600*time.Millisecond) {
			time.Sleep(200 * time.Millisecond)
			text = readFrom(s.Log, off)
			if restart {
				s.Restarts++
			} else {
				s.Reloads++
			}
			s.save(state)
			took := time.Since(start)
			if !want.MatchString(text) {
				return Summarize(text), took, fmt.Errorf("not applied")
			}
			return Summarize(text), took, nil
		}
		if !s.Alive() {
			return Summarize(readFrom(s.Log, off)), time.Since(start), fmt.Errorf("flutter run ended")
		}
	}
	return Summarize(readFrom(s.Log, off)), time.Since(start), fmt.Errorf("no answer from flutter run in 90s")
}

func Stop(s *Session) error {
	if f, err := os.OpenFile(s.FIFO, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
		f.WriteString("q")
		f.Close()
	}
	for i := 0; i < 40 && s.Alive(); i++ {
		time.Sleep(250 * time.Millisecond)
	}
	if s.Alive() {
		syscall.Kill(s.toolPID(), syscall.SIGTERM)
		time.Sleep(time.Second)
	}
	s.cleanup()
	return nil
}

func Summarize(text string) string {
	var keep []string
	inExc := 0
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		switch {
		case strings.Contains(t, "EXCEPTION CAUGHT BY"):
			inExc = 12
			keep = append(keep, t)
		case inExc > 0:
			inExc--
			if !strings.HasPrefix(t, "#") || inExc > 8 {
				keep = append(keep, "  "+t)
			}
		case strings.Contains(t, "Reloaded") || strings.Contains(t, "Restarted application") || strings.Contains(t, "Error") ||
			strings.Contains(t, ".dart:") || strings.Contains(t, "rejected") || strings.Contains(t, "hot restart") || strings.Contains(t, "Lost connection"):
			keep = append(keep, t)
		}
	}
	if len(keep) > 40 {
		keep = append(keep[:40], fmt.Sprintf("(%d more lines in the run log)", len(keep)-40))
	}
	return strings.Join(keep, "\n")
}

func LogSince(s *Session, off int64) string { return Summarize(readFrom(s.Log, off)) }

func fileSize(p string) int64 {
	if fi, err := os.Stat(p); err == nil {
		return fi.Size()
	}
	return 0
}

func readFrom(p string, off int64) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	f.Seek(off, 0)
	b := make([]byte, 1<<20)
	n, _ := f.Read(b)
	return string(b[:n])
}

// ErrorsSince returns the Flutter error blocks written to a held run's log after offset, each cut
// to its title, message and the app's own frames: flutter run prints them to its console only,
// never to logcat.
func ErrorsSince(log string, offset int64) []string {
	f, err := os.Open(log)
	if err != nil {
		return nil
	}
	defer f.Close()
	if _, err := f.Seek(offset, 0); err != nil {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(f, 4<<20))
	var out []string
	var cur []string
	in, frames := false, 0
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "══╡"):
			in, frames = true, 0
			cur = []string{strings.Trim(t, "═╡╞ ")}
		case strings.HasPrefix(t, "Another exception was thrown:"):
			out = append(out, t)
		case !in:
		case strings.HasPrefix(t, "════"):
			in = false
			out = append(out, strings.Join(cur, "\n  "))
		case strings.HasPrefix(t, "#"):
			if frames < 3 && !strings.Contains(t, "package:flutter/") && !strings.Contains(t, "(dart:") && !strings.Contains(t, "package:material_ui/") {
				cur = append(cur, t)
				frames++
			}
		case t == "" || strings.HasPrefix(t, "When the exception") || strings.HasPrefix(t, "The following") || strings.HasPrefix(t, "Handler:") || strings.HasPrefix(t, "Recognizer:") || strings.HasPrefix(t, "(elided"):
		case len(cur) < 4:
			cur = append(cur, t)
		}
	}
	if in && len(cur) > 0 {
		out = append(out, strings.Join(cur, "\n  "))
	}
	return out
}
