package app

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/config"
	"github.com/marcosfons/adbmap/internal/device"
)

// A flutter on PATH may be a wrapper that already runs the SDK the project pins.
func FlutterCmd(root string) []string {
	if _, err := exec.LookPath("flutter"); err == nil {
		return []string{"flutter"}
	}
	if _, err := os.Stat(filepath.Join(root, ".fvmrc")); err == nil {
		if _, err := exec.LookPath("fvm"); err == nil {
			return []string{"fvm", "flutter"}
		}
	}
	return []string{"flutter"}
}

func TargetPlatform(abi string) string {
	switch abi {
	case "x86_64":
		return "android-x64"
	case "armeabi-v7a", "armeabi":
		return "android-arm"
	default:
		return "android-arm64"
	}
}

var skipDirs = map[string]bool{"build": true, ".dart_tool": true, ".git": true, "ios": true, "macos": true, "web": true,
	"linux": true, "windows": true, "test": true, "integration_test": true, "node_modules": true, ".gradle": true,
	".idea": true, ".cxx": true, "Pods": true, ".fvm": true, ".kotlin": true, "test_driver": true}

func Fingerprint(root string, extra ...string) (string, int) {
	h := sha256.New()
	n := 0
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") && d.Name() != ".adbmap.toml") {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\n", p, fi.Size(), fi.ModTime().UnixNano())
		n++
		return nil
	})
	for _, e := range extra {
		fmt.Fprintf(h, "%s\n", e)
	}
	return hex.EncodeToString(h.Sum(nil)), n
}

// A hot reload applies Dart only: plugin, Gradle and manifest changes need a new build.
func NativeChanges(root string, since time.Time) []string {
	var out []string
	check := func(p string) {
		if strings.HasSuffix(p, "local.properties") || strings.Contains(p, "GeneratedPluginRegistrant") {
			return
		}
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(since) {
			out = append(out, config.Short(p))
		}
	}
	check(filepath.Join(root, "pubspec.yaml"))
	check(filepath.Join(root, "pubspec.lock"))
	filepath.WalkDir(filepath.Join(root, "android"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(out) >= 6 {
			return filepath.SkipDir
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		check(p)
		return nil
	})
	return out
}

type BuildResult struct {
	APK     string
	Size    int64
	Took    time.Duration
	Waited  time.Duration
	Skipped bool
	Command string
}

type buildState struct {
	Fingerprint string    `json:"fingerprint"`
	APK         string    `json:"apk"`
	Size        int64     `json:"size"`
	At          time.Time `json:"at"`
}

func stateFile(stateDir, root string) string {
	s := sha256.Sum256([]byte(root))
	return filepath.Join(stateDir, "builds", hex.EncodeToString(s[:6])+".json")
}

func LastBuild(stateDir, root string) string {
	var st buildState
	if b, err := os.ReadFile(stateFile(stateDir, root)); err == nil && json.Unmarshal(b, &st) == nil {
		if fi, err := os.Stat(st.APK); err == nil && fi.Size() == st.Size {
			return st.APK
		}
	}
	return ""
}

// Build makes a debug, profile or release APK; profile is AOT like release, so timings are
// representative, while kReleaseMode stays false.
func Build(p *config.Project, abi, mode string, force bool, stateDir string, extra []string) (*BuildResult, error) {
	if mode == "profile" && p.Kind != "flutter" {
		return nil, fmt.Errorf("profile builds are Flutter's; a Gradle app builds debug or release")
	}
	args := buildArgs(p.RunArgs, extra)
	fp, _ := Fingerprint(p.Root, append([]string{abi, mode}, args...)...)
	sf := stateFile(stateDir, p.Root)
	var st buildState
	if b, err := os.ReadFile(sf); err == nil {
		json.Unmarshal(b, &st)
	}
	if !force && st.Fingerprint == fp {
		if fi, err := os.Stat(st.APK); err == nil && fi.Size() == st.Size {
			return &BuildResult{APK: st.APK, Size: st.Size, Skipped: true}, nil
		}
	}
	waitStart := time.Now()
	unlock, err := config.Lock(filepath.Join(stateDir, "build.lock"))
	if err != nil {
		return nil, err
	}
	defer unlock()
	r := &BuildResult{Waited: time.Since(waitStart)}
	var cmd *exec.Cmd
	var outDir string
	switch p.Kind {
	case "flutter":
		fc := FlutterCmd(p.Root)
		a := append([]string{"-n", "10"}, fc...)
		a = append(a, "build", "apk", "--"+mode, "--target-platform", TargetPlatform(abi))
		a = append(a, args...)
		cmd = exec.Command("nice", a...)
		outDir = filepath.Join(p.Root, "build", "app", "outputs", "flutter-apk")
	case "gradle":
		task := ":" + p.Module + ":assemble" + strings.ToUpper(mode[:1]) + mode[1:]
		a := []string{"-n", "10", "./gradlew", task, "-Pandroid.injected.build.abi=" + abi, "--console=plain"}
		a = append(a, args...)
		cmd = exec.Command("nice", a...)
		outDir = filepath.Join(p.Root, p.Module, "build", "outputs", "apk")
	default:
		return nil, fmt.Errorf("no Flutter or Gradle Android project here")
	}
	cmd.Dir = p.Root
	r.Command = strings.Join(cmd.Args[2:], " ")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	start := time.Now()
	err = cmd.Run()
	r.Took = time.Since(start)
	if err != nil {
		return r, fmt.Errorf("build failed after %s:\n%s", r.Took.Round(time.Second), errorLines(buf.String(), 30))
	}
	dirs := []string{outDir}
	if p.Kind == "gradle" {
		// With an injected ABI, as Android Studio deploys, AGP 9 leaves the APK in intermediates;
		// an up-to-date build rewrites neither.
		dirs = append(dirs, filepath.Join(p.Root, p.Module, "build", "intermediates", "apk"))
	}
	r.APK = newestAPK(dirs, mode)
	if r.APK == "" {
		return r, fmt.Errorf("the build passed but no %s APK is under %s", mode, config.Short(outDir))
	}
	fi, _ := os.Stat(r.APK)
	r.Size = fi.Size()
	b, _ := json.Marshal(buildState{Fingerprint: fp, APK: r.APK, Size: r.Size, At: time.Now()})
	config.WriteAtomic(sf, b)
	return r, nil
}

// Only arguments that change the APK reach a build: flavor, target, defines.
func buildArgs(runArgs, extra []string) []string {
	runOnly := map[string]bool{"--pid-file": true, "--hot": true, "--no-hot": true, "-d": true, "--device-id": true,
		"--use-application-binary": true, "--dds-port": true, "--host-vmservice-port": true}
	var out []string
	all := append(append([]string{}, runArgs...), extra...)
	for i := 0; i < len(all); i++ {
		a := all[i]
		k, _, _ := strings.Cut(a, "=")
		if runOnly[k] {
			if !strings.Contains(a, "=") && i+1 < len(all) && !strings.HasPrefix(all[i+1], "-") {
				i++
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

func newestAPK(dirs []string, mode string) string {
	best, bestT := "", time.Time{}
	for _, dir := range dirs {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".apk") || !strings.Contains(filepath.Base(p), mode) {
				return nil
			}
			fi, err := d.Info()
			if err == nil && fi.ModTime().After(bestT) {
				best, bestT = p, fi.ModTime()
			}
			return nil
		})
	}
	return best
}

func errorLines(s string, n int) string {
	var keep []string
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		l := sc.Text()
		low := strings.ToLower(l)
		if strings.Contains(l, "Error:") || strings.HasPrefix(l, "e: ") || strings.Contains(low, "failure:") ||
			strings.Contains(l, "What went wrong") || strings.Contains(low, "exception") || strings.Contains(l, ".dart:") {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 {
		lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		return strings.Join(lines, "\n")
	}
	if len(keep) > n {
		keep = keep[:n]
	}
	return strings.Join(keep, "\n")
}

// The APK says its own package; a flavor's suffix makes a guess from the build files wrong.
func APKPackage(sdk, apk string) string {
	tools, _ := filepath.Glob(filepath.Join(sdk, "build-tools", "*", "aapt2"))
	sort.Strings(tools)
	if len(tools) == 0 {
		return ""
	}
	out, err := exec.Command(tools[len(tools)-1], "dump", "packagename", apk).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

type InstallResult struct {
	How     string
	Took    time.Duration
	Package string
	Detail  string
}

func Install(c adb.Client, sdk, androidCLI, apk string, reinstall bool) (*InstallResult, error) {
	pkg := APKPackage(sdk, apk)
	r := &InstallResult{Package: pkg}
	start := time.Now()
	if pkg != "" && !reinstall {
		if a, _ := device.ReadApp(c, pkg); a != nil {
			if local, err := fileHash(apk); err == nil && local == device.APKHash(c, a) {
				r.How, r.Took = "skipped (the same APK is installed)", time.Since(start)
				return r, nil
			}
		}
	}
	if reinstall && pkg != "" {
		c.Run(30*time.Second, "uninstall", pkg)
	}
	if androidCLI != "" && !reinstall {
		out, err := exec.Command(androidCLI, "install", "--device="+c.Serial, "--apks="+apk).CombinedOutput()
		if err == nil {
			r.How, r.Took, r.Detail = "android install", time.Since(start), lastLine(string(out))
			return r, nil
		}
		r.Detail = "android install failed (" + lastLine(string(out)) + "), used adb"
	}
	out, err := c.Run(5*time.Minute, "install", "-r", "-t", "--streaming", apk)
	if err != nil || strings.Contains(string(out), "Failure") {
		msg := strings.TrimSpace(string(out))
		if err != nil {
			msg = err.Error()
		}
		if strings.Contains(msg, "UPDATE_INCOMPATIBLE") || strings.Contains(msg, "signatures do not match") {
			return r, fmt.Errorf("the installed app is signed with another key (debug vs release?): adbmap install --reinstall removes it first and wipes its data")
		}
		return r, fmt.Errorf("install failed: %s", msg)
	}
	r.How, r.Took = "full (adb install --streaming)", time.Since(start)
	if reinstall {
		r.How = "reinstall (data wiped)"
	}
	return r, nil
}

func fileHash(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
