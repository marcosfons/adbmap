package device

import (
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
)

// Usage is an app's network traffic since boot, native stacks included, as the data plan bills it.
type Usage struct {
	RX, TX int64
	Split  map[string][2]int64 // "mobile fg", "mobile bg", "wifi fg", "wifi bg": rx, tx
	At     time.Time
}

var UsageKeys = []string{"mobile fg", "mobile bg", "wifi fg", "wifi bg"}

func ReadUsage(c adb.Client, uid int) (*Usage, error) {
	out, err := c.Shell(30*time.Second, "dumpsys netstats detail")
	if err != nil && out == "" {
		return nil, err
	}
	return ParseUsage(out, uid), nil
}

// ParseUsage reads what NetworkStatsManager reads: the eBPF per-uid map for the totals, and the
// per-uid history between "UID stats:" and "UID tag stats:" for the split. Only tag 0x0 rows count:
// tagged rows are subsets of it.
func ParseUsage(s string, uid int) *Usage {
	u := &Usage{Split: map[string][2]int64{}, At: time.Now()}
	id := strconv.Itoa(uid)
	inMap, inHist := false, false
	cur := ""
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		f := strings.Fields(t)
		if t == "mAppUidStatsMap:" {
			inMap = true
			continue
		}
		if inMap {
			if len(f) >= 5 && f[0] == id {
				u.RX, _ = strconv.ParseInt(f[1], 10, 64)
				u.TX, _ = strconv.ParseInt(f[3], 10, 64)
				inMap = false
				continue
			}
			if len(f) > 0 && f[0] != "uid" {
				if _, err := strconv.Atoi(f[0]); err != nil {
					inMap = false
				}
			}
		}
		switch {
		case strings.HasPrefix(t, "UID stats:"):
			inHist = true
			continue
		case strings.HasPrefix(t, "UID tag stats:"):
			inHist, cur = false, ""
		}
		if !inHist {
			continue
		}
		if strings.Contains(t, "ident=[{type=") && strings.Contains(t, "uid=") {
			cur = ""
			if strings.Contains(t+" ", "uid="+id+" ") && strings.Contains(t, "tag=0x0") {
				kind, set := "wifi", "bg"
				if strings.Contains(t, "type=0,") {
					kind = "mobile"
				}
				if strings.Contains(t, "set=FOREGROUND") {
					set = "fg"
				}
				cur = kind + " " + set
			}
			continue
		}
		if cur != "" && strings.Contains(t, "rb=") {
			v := u.Split[cur]
			for _, w := range f {
				if n, ok := strings.CutPrefix(w, "rb="); ok {
					x, _ := strconv.ParseInt(n, 10, 64)
					v[0] += x
				}
				if n, ok := strings.CutPrefix(w, "tb="); ok {
					x, _ := strconv.ParseInt(n, 10, 64)
					v[1] += x
				}
			}
			u.Split[cur] = v
		}
	}
	return u
}
