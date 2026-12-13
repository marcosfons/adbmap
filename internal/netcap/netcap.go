package netcap

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/config"
)

//go:embed addon.py
var addon []byte

func FlowsFile(cache string) string { return filepath.Join(cache, "net", "flows.jsonl") }

func listening(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// StartProxy runs mitmweb with the addon unless something already listens on the port.
func StartProxy(cache, state string, p config.Proxy) (string, error) {
	if listening(p.Port) {
		return fmt.Sprintf("proxy already listening on :%d", p.Port), nil
	}
	bin, err := exec.LookPath("mitmweb")
	if err != nil {
		return "", fmt.Errorf("mitmproxy is not installed (brew install mitmproxy, or pipx install mitmproxy)")
	}
	dir := filepath.Join(cache, "net")
	os.MkdirAll(dir, 0o755)
	script := filepath.Join(dir, "adbmap_addon.py")
	if err := os.WriteFile(script, addon, 0o644); err != nil {
		return "", err
	}
	log, err := os.Create(filepath.Join(state, "mitmweb.log"))
	if err != nil {
		return "", err
	}
	defer log.Close()
	cmd := exec.Command(bin, "--listen-port", fmt.Sprint(p.Port), "--web-port", fmt.Sprint(p.WebPort),
		"--set", "web_open_browser=false", "--set", "web_password="+p.Password, "-s", script)
	cmd.Env = append(os.Environ(), "ADBMAP_FLOWS="+FlowsFile(cache), "PYTHONUNBUFFERED=1")
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go cmd.Wait()
	for i := 0; i < 40; i++ {
		if listening(p.Port) {
			return fmt.Sprintf("mitmweb on :%d (UI http://127.0.0.1:%d, password %s)", p.Port, p.WebPort, p.Password), nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return "", fmt.Errorf("mitmweb did not start; see %s", config.Short(filepath.Join(state, "mitmweb.log")))
}

func StopProxy(p config.Proxy) {
	exec.Command("pkill", "-f", fmt.Sprintf("mitmweb .*--listen-port %d", p.Port)).Run()
}

func caPEM() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mitmproxy", "mitmproxy-ca-cert.pem")
}

// InstallCA puts mitmproxy's CA in an emulator's system trust store. On API 34+ that store is the
// conscrypt APEX, and zygote unshares its mount namespace: the overlay is bound into every live
// namespace, or apps forked earlier keep trusting the old store. It lives in tmpfs until reboot.
func InstallCA(c adb.Client) (string, error) {
	pem := caPEM()
	if _, err := os.Stat(pem); err != nil {
		return "", fmt.Errorf("no mitmproxy CA at %s yet (it appears after mitmweb's first start)", config.Short(pem))
	}
	hashOut, err := exec.Command("openssl", "x509", "-inform", "PEM", "-subject_hash_old", "-in", pem).Output()
	if err != nil {
		return "", fmt.Errorf("openssl: %w", err)
	}
	hash := strings.TrimSpace(strings.Split(string(hashOut), "\n")[0])
	wasRoot := false
	if out, err := c.Shell(5*time.Second, "id -u"); err == nil && strings.TrimSpace(out) == "0" {
		wasRoot = true
	}
	if out, err := c.Run(20*time.Second, "root"); err != nil || strings.Contains(string(out), "cannot run as root") {
		return "", fmt.Errorf("adb root refused: this image has Play Store; use a google_apis image for traffic capture")
	}
	time.Sleep(1500 * time.Millisecond)
	c.Run(30*time.Second, "wait-for-device")
	tmp := "/data/local/tmp/adbmap-ca"
	if _, err := c.Shell(20*time.Second, "rm -rf "+tmp+"; mkdir -p "+tmp+"; cp /apex/com.android.conscrypt/cacerts/* "+tmp+"/ 2>/dev/null || cp /system/etc/security/cacerts/* "+tmp+"/"); err != nil {
		return "", err
	}
	if _, err := c.Run(20*time.Second, "push", pem, tmp+"/"+hash+".0"); err != nil {
		return "", err
	}
	script := `grep -q ' /system/etc/security/cacerts tmpfs ' /proc/mounts || mount -t tmpfs tmpfs /system/etc/security/cacerts || exit 1
cp ` + tmp + `/* /system/etc/security/cacerts/ && chown root:root /system/etc/security/cacerts/* && chmod 644 /system/etc/security/cacerts/* && chcon u:object_r:system_security_cacerts_file:s0 /system/etc/security/cacerts/* || exit 1
seen=''
for pid in $(ls /proc | grep -E '^[0-9]+$'); do
  ns=$(readlink /proc/$pid/ns/mnt 2>/dev/null); [ -z "$ns" ] && continue
  case " $seen " in *" $ns "*) continue ;; esac
  seen="$seen $ns"
  nsenter -t $pid -m -- test -e /apex/com.android.conscrypt/cacerts/` + hash + `.0 2>/dev/null && continue
  nsenter -t $pid -m -- mount --bind /system/etc/security/cacerts /apex/com.android.conscrypt/cacerts 2>/dev/null
done
settings put global private_dns_mode off
n=0; for pid in $(ls /proc | grep -E '^[0-9]+$'); do [ -s /proc/$pid/cmdline ] || continue; nsenter -t $pid -m -- test -e /apex/com.android.conscrypt/cacerts/` + hash + `.0 2>/dev/null || n=$((n+1)); done
rm -rf ` + tmp + `; echo missed=$n`
	out, err := c.Shell(90*time.Second, script)
	if !wasRoot {
		// The overlay outlives adbd's restart; a root adbd breaks the Android CLI's screen reader.
		c.Run(20*time.Second, "unroot")
		time.Sleep(1500 * time.Millisecond)
		c.Run(30*time.Second, "wait-for-device")
	}
	if err != nil {
		return "", fmt.Errorf("CA overlay failed: %v", err)
	}
	if m := regexp.MustCompile(`missed=(\d+)`).FindStringSubmatch(out); m != nil && m[1] != "0" {
		return fmt.Sprintf("CA installed; %s processes still see the old store until they restart", m[1]), nil
	}
	return "CA trusted by every running process (until the next reboot)", nil
}

// HostIP is the address a device on the LAN reaches this machine at.
func HostIP() string {
	conn, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

func SetDeviceProxy(c adb.Client, hostPort string) error {
	if hostPort == "" {
		_, err := c.Shell(10*time.Second, "settings delete global http_proxy; settings put global http_proxy :0")
		return err
	}
	_, err := c.Shell(10*time.Second, "settings put global http_proxy "+adb.Quote(hostPort))
	return err
}

type Flow struct {
	T      float64           `json:"t"`
	Kind   string            `json:"kind"`
	ID     string            `json:"id"`
	Method string            `json:"method"`
	URL    string            `json:"url"`
	Status int               `json:"status"`
	Req    int64             `json:"req"`
	Resp   int64             `json:"resp"`
	MS     int64             `json:"ms"`
	Type   string            `json:"type"`
	ReqH   map[string]string `json:"reqh"`
	RespH  map[string]string `json:"resph"`
	ReqB   string            `json:"reqb"`
	RespB  string            `json:"respb"`
	Dir    string            `json:"dir"`
	Len    int64             `json:"len"`
	Body   string            `json:"body"`
	Error  string            `json:"error"`
	Code   int               `json:"code"`
}

func ReadFlows(cache string, since time.Time, grep *regexp.Regexp) ([]Flow, error) {
	f, err := os.Open(FlowsFile(cache))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var fs []Flow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		var fl Flow
		if json.Unmarshal(sc.Bytes(), &fl) != nil {
			continue
		}
		if fl.T < float64(since.Unix()) {
			continue
		}
		if grep != nil && !grep.MatchString(fl.Method+" "+fl.URL+" "+fl.Body) {
			continue
		}
		fs = append(fs, fl)
	}
	sort.SliceStable(fs, func(i, j int) bool { return fs[i].T < fs[j].T })
	return fs, nil
}

func (f Flow) When() string { return time.Unix(int64(f.T), 0).Format("15:04:05") }

func (f Flow) Line() string {
	switch f.Kind {
	case "http":
		return fmt.Sprintf("%s %-6s %d %s  %s>%s %dms  [%s]", f.When(), f.Method, f.Status, clip(f.URL, 140), size(f.Req), size(f.Resp), f.MS, short(f.ID))
	case "ws":
		arrow := "<-"
		if f.Dir == "out" {
			arrow = "->"
		}
		return fmt.Sprintf("%s WS %s %s  %s", f.When(), arrow, clip(f.Body, 160), hostPath(f.URL))
	case "ws-open":
		return fmt.Sprintf("%s WS open  %s  [%s]", f.When(), clip(f.URL, 140), short(f.ID))
	case "ws-close":
		return fmt.Sprintf("%s WS close %d  %s", f.When(), f.Code, clip(f.URL, 140))
	case "error":
		return fmt.Sprintf("%s ERROR %s  %s", f.When(), clip(f.Error, 100), clip(f.URL, 120))
	}
	return ""
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func hostPath(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "wss://"), "ws://")
	return clip(u, 60)
}

func size(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	}
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}
