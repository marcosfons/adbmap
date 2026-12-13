package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcosfons/adbmap/internal/config"
)

func project(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0o755)
		os.WriteFile(filepath.Join(d, p), []byte(s), 0o644)
	}
	write("pubspec.yaml", "name: shop\nflutter:\n  uses-material-design: true\n")
	write("lib/main.dart", "void main() {}\n")
	write("android/app/build.gradle.kts", `android {
    defaultConfig {
        applicationId = "com.example.shop"
    }
    buildTypes {
        debug { applicationIdSuffix = ".dev" }
    }
}
`)
	write("build/app/outputs/x.apk", "old")
	return d
}

func TestFindFlutterProject(t *testing.T) {
	d := project(t)
	p, err := config.FindProject(filepath.Join(d, "lib"))
	if err != nil || p == nil {
		t.Fatalf("%v %v", p, err)
	}
	if p.Kind != "flutter" || p.AppID != "com.example.shop" || strings.Join(p.Suffixes, ",") != ".dev" {
		t.Fatalf("%+v", p)
	}
}

func TestFingerprintFollowsSourcesOnly(t *testing.T) {
	d := project(t)
	a, _ := Fingerprint(d, "arm64-v8a")
	os.WriteFile(filepath.Join(d, "build", "app", "outputs", "x.apk"), []byte("new"), 0o644)
	if b, _ := Fingerprint(d, "arm64-v8a"); a != b {
		t.Error("a build output changed the fingerprint")
	}
	time.Sleep(10 * time.Millisecond)
	os.WriteFile(filepath.Join(d, "lib", "main.dart"), []byte("void main() { print(1); }\n"), 0o644)
	if b, _ := Fingerprint(d, "arm64-v8a"); a == b {
		t.Error("a source change kept the fingerprint")
	}
	if b, _ := Fingerprint(d, "x86_64"); a == b {
		t.Error("the ABI is not part of the fingerprint")
	}
}

func TestNativeChangesSkipFlutterOwnFiles(t *testing.T) {
	d := project(t)
	old := time.Now().Add(-time.Hour)
	filepath.Walk(d, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })
	since := time.Now().Add(-time.Minute)
	os.WriteFile(filepath.Join(d, "android", "local.properties"), []byte("flutter.sdk=/x\n"), 0o644)
	if ch := NativeChanges(d, since); len(ch) != 0 {
		t.Fatalf("flutter's own file counted: %v", ch)
	}
	os.WriteFile(filepath.Join(d, "android", "app", "build.gradle.kts"), []byte("changed"), 0o644)
	if ch := NativeChanges(d, since); len(ch) != 1 {
		t.Fatalf("gradle change missed: %v", ch)
	}
}

func TestBuildArgsKeepWhatChangesTheAPK(t *testing.T) {
	got := strings.Join(buildArgs([]string{"--flavor", "dev", "-d", "R5CX", "--dart-define=STAGE=dev", "--pid-file=/x"}, []string{"-t", "lib/alt.dart"}), " ")
	if got != "--flavor dev --dart-define=STAGE=dev -t lib/alt.dart" {
		t.Fatalf("%q", got)
	}
}

func TestSummarizeKeepsResultsAndErrors(t *testing.T) {
	s := Summarize("I/flutter (1): noise\nPerforming hot reload...\nlib/main.dart:3:5: Error: Undefined name 'x'.\nReloaded 1 of 900 libraries in 120ms.\n")
	if !strings.Contains(s, "Error: Undefined") || !strings.Contains(s, "Reloaded 1 of 900") || strings.Contains(s, "noise") {
		t.Fatalf("%q", s)
	}
}
