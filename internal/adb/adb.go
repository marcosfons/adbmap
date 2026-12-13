package adb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The SDK's adb first: a client of another version restarts the server and drops every device.
func Bin(sdk string) string {
	if p := filepath.Join(sdk, "platform-tools", "adb"); sdk != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("adb"); err == nil {
		return p
	}
	return "adb"
}

type Device struct {
	Serial    string
	State     string
	Model     string
	Product   string
	Transport string
}

func Devices(adb string) ([]Device, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, adb, "devices", "-l").Output()
	if err != nil {
		return nil, fmt.Errorf("adb devices: %w", err)
	}
	return ParseDevices(string(out)), nil
}

func ParseDevices(out string) []Device {
	var ds []Device
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || strings.HasPrefix(line, "List of") || strings.HasPrefix(line, "*") {
			continue
		}
		d := Device{Serial: f[0], State: f[1]}
		if f[1] == "no" && len(f) > 2 {
			d.State = "no permissions"
		}
		for _, kv := range f[2:] {
			k, v, ok := strings.Cut(kv, ":")
			if !ok {
				continue
			}
			switch k {
			case "model":
				d.Model = v
			case "product":
				d.Product = v
			}
		}
		switch {
		case strings.HasPrefix(d.Serial, "emulator-"):
			d.Transport = "emulator"
		case strings.Contains(d.Serial, ":") || strings.Contains(d.Serial, "._adb-tls-connect"):
			d.Transport = "wifi"
		default:
			d.Transport = "usb"
		}
		ds = append(ds, d)
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].Serial < ds[j].Serial })
	return ds
}

type Client struct {
	Adb    string
	Serial string
}

func (c Client) Run(timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Adb, append([]string{"-s", c.Serial}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("adb %s: no answer in %s", strings.Join(args, " "), timeout)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		return out, fmt.Errorf("adb %s: %v: %s", firstWord(args), err, clip(msg, 300))
	}
	return out, nil
}

func (c Client) Shell(timeout time.Duration, script string) (string, error) {
	out, err := c.Run(timeout, "shell", script)
	return strings.ReplaceAll(string(out), "\r\n", "\n"), err
}

// exec-out keeps binary output intact; shell would turn \n into \r\n on old devices.
func (c Client) ExecOut(timeout time.Duration, cmd string) ([]byte, error) {
	return c.Run(timeout, "exec-out", cmd)
}

func Sections(out string) map[string]string {
	m := map[string]string{}
	name := ""
	var b strings.Builder
	flush := func() {
		if name != "" {
			m[name] = strings.TrimRight(b.String(), "\n")
		}
		b.Reset()
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			name = strings.TrimSpace(line[3:])
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	flush()
	return m
}

func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var ErrNoDevice = errors.New("no device")

func firstWord(a []string) string {
	if len(a) == 0 {
		return ""
	}
	if len(a) > 1 && (a[0] == "shell" || a[0] == "exec-out" || a[0] == "emu") {
		return a[0] + " " + clip(a[1], 40)
	}
	return a[0]
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
