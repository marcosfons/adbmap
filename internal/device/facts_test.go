package device

import (
	"strings"
	"testing"

	"github.com/marcosfons/adbmap/internal/adb"
)

const sample = `## props
ro.product.manufacturer=acme
ro.product.model=AX-100
ro.product.marketname=
ro.product.name=ax100
ro.build.version.release=14
ro.build.version.sdk=34
ro.product.cpu.abi=arm64-v8a
ro.soc.model=sm1234
ro.kernel.qemu=
ro.debuggable=0
## mem
MemTotal:        3800000 kB
MemAvailable:     300000 kB
SwapTotal:       2000000 kB
SwapFree:          50000 kB
## load
9.50 9.10 8.70 2/1234 5678
cpu some avg10=31.20 avg60=20.00 avg300=10.00 total=1
memory some avg10=4.00 avg60=1.00 avg300=1.00 total=1
io some avg10=12.50 avg60=1.00 avg300=1.00 total=1
## cores
1800000
1800000
2400000
## df
/dev/block/dm-1 50000000 47000000 3000000 94% /data
## block
mmcblk0 mmcblk1
mmcblk0||||MMC|0x0a 0x03|0x02|100000000|0
mmcblk1||||SD|||31000000|1
## volumes
emulated;0 mounted null
public:179,65 mounted 1A2B-3C4D
## battery
  AC powered: false
  USB powered: true
  status: 2
  health: 2
  level: 41
  temperature: 384
## thermal
Thermal Status: 3
## display
Physical size: 720x1600
Physical density: 320
1.15
## uptime
3600.5 100.0
## apps
47
## userapps
88
## net
0
192.168.0.20/24
## diskstats
Latency: 9ms [512B Data Write]
Recent Disk Write Speed (kB/s) = 3100
`

func TestParseLowEndDevice(t *testing.T) {
	f := Parse(adb.Sections(sample))
	if f.Model != "AX-100" || f.SDK != 34 || f.Cores != 3 || f.Clusters != "2x1.8 1x2.4 GHz" {
		t.Fatalf("identity: %+v", f)
	}
	if f.Storage.Kind != "eMMC" || f.Storage.LifeA != "90-100% used" || f.Storage.LifeB != "20-30% used" || !strings.HasPrefix(f.Storage.EOL, "warning") {
		t.Fatalf("storage: %+v", f.Storage)
	}
	if len(f.Volumes) != 1 || f.Volumes[0].UUID != "1A2B-3C4D" || f.Volumes[0].State != "mounted" {
		t.Fatalf("volumes: %+v", f.Volumes)
	}
	if f.Battery.Level != 41 || f.Battery.TempC != 38.4 || f.Battery.Plugged != "usb" || f.Battery.Status != "charging" {
		t.Fatalf("battery: %+v", f.Battery)
	}
	if f.Running != 47 || f.UserApps != 88 || f.Density != "320" || f.FontScale != "1.15" || f.Wifi != "192.168.0.20/24" {
		t.Fatalf("misc: %+v", f)
	}
	w := strings.Join(f.Warnings(), "\n")
	for _, want := range []string{"low memory", "swap almost full", "storage 94% used", "cpu pressure 31%", "io pressure", "end of life", "slow storage", "thermal throttling: severe"} {
		if !strings.Contains(w, want) {
			t.Errorf("warnings miss %q:\n%s", want, w)
		}
	}
}

func TestParseUFSAndEmulator(t *testing.T) {
	f := Parse(adb.Sections("## props\nro.product.name=sdk_gphone64_arm64\n## block\nvda vdb \n"))
	if !f.Emulator || f.Storage.Kind != "virtual" {
		t.Fatalf("emulator: %+v", f)
	}
	f = Parse(adb.Sections("## block\nsda sdb sdc \n"))
	if f.Storage.Kind != "UFS" {
		t.Fatalf("ufs: %+v", f.Storage)
	}
}

func TestUIDName(t *testing.T) {
	if (&App{UID: 10622}).UIDName() != "u0_a622" {
		t.Fatal("uid name")
	}
}
