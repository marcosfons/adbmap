package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScanUsageFindsWhatProjectsPin(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s), 0o644)
	}
	write("shop/android/gradle/wrapper/gradle-wrapper.properties", "distributionUrl=https\\://services.gradle.org/distributions/gradle-9.5.0-bin.zip\n")
	write("shop/android/app/build.gradle.kts", `android { ndkVersion = "28.2.13676358" }`)
	write("shop/.fvmrc", `{"flutter": "3.50.3"}`)
	write("shop/pubspec.yaml", "name: shop\n")
	write("shop/build/app/x", "x")
	write("shop/node_modules/x/gradle-wrapper.properties", "distributionUrl=gradle-1.0-bin.zip\n")
	u := ScanUsage([]string{root})
	if !u.Gradle["gradle-9.5.0-bin"] || !u.GradleVer["9.5.0"] || u.GradleVer["1.0"] {
		t.Errorf("gradle %v", u.Gradle)
	}
	if !u.NDK["28.2.13676358"] || !u.Flutter["3.50.3"] {
		t.Errorf("ndk %v flutter %v", u.NDK, u.Flutter)
	}
	if len(u.Builds) != 1 {
		t.Errorf("builds %v", u.Builds)
	}
}

func TestCandidates(t *testing.T) {
	items := []Item{
		{Cat: "gradle", Name: "caches/8.0", Size: 100, Unused: "no project", Auto: true},
		{Cat: "gradle", Name: "build-cache-1", Size: 50, Regen: true},
		{Cat: "sdk", Name: "ndk/27", Size: 70, Unused: "not pinned"},
		{Cat: "avd", Name: "pixel snapshot", Size: 30, Regen: true},
		{Cat: "build", Name: "~/w/app/build", Size: 40, Regen: true},
	}
	if p := Candidates(items, nil, false, false, time.Hour); p.Total != 170 {
		t.Errorf("unused only: %d", p.Total)
	}
	if p := Candidates(items, nil, true, false, time.Hour); p.Total != 260 {
		t.Errorf("with caches (never AVD snapshots): %d", p.Total)
	}
	if p := Candidates(items, nil, false, true, time.Hour); p.Total != 100 {
		t.Errorf("auto keeps the safe set: %d", p.Total)
	}
	if p := Candidates(items, []string{"sdk"}, false, false, time.Hour); p.Total != 70 {
		t.Errorf("category: %d", p.Total)
	}
}
