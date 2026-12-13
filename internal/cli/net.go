package cli

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/dartvm"
	"github.com/marcosfons/adbmap/internal/device"
	"github.com/marcosfons/adbmap/internal/netcap"
	"github.com/marcosfons/adbmap/internal/render"
)

func cmdNet(c *ctx) error {
	verb := ""
	if len(c.args) > 0 {
		verb = c.args[0]
	}
	switch verb {
	case "on":
		cl, err := c.device()
		if err != nil {
			return err
		}
		msg, err := netcap.StartProxy(c.paths.Cache, c.paths.State, c.cfg.Proxy)
		if err != nil {
			return err
		}
		c.out.P("%s", msg)
		f, _ := device.Read(cl, false)
		if f != nil && f.Emulator {
			ca, err := netcap.InstallCA(cl)
			if err != nil {
				return err
			}
			c.out.P("%s", ca)
			if err := netcap.SetDeviceProxy(cl, fmt.Sprintf("10.0.2.2:%d", c.cfg.Proxy.Port)); err != nil {
				return err
			}
			c.out.P("emulator proxy set to the host; restart the app so it picks it up. Chrome keeps its own root store and refuses this CA (NET::ERR_CERT_AUTHORITY_INVALID)")
		} else {
			ip := netcap.HostIP()
			if err := netcap.SetDeviceProxy(cl, fmt.Sprintf("%s:%d", ip, c.cfg.Proxy.Port)); err != nil {
				return err
			}
			c.out.P("phone proxy set to %s:%d (same Wi-Fi needed). A phone does not trust mitmproxy's CA: HTTPS shows only for apps", ip, c.cfg.Proxy.Port)
			c.out.P("whose debug build trusts user CAs. Dart ignores the system proxy: use adbmap http for a held flutter run.")
		}
		c.out.P("adbmap net off when done: a proxy left set breaks the device's network when this machine leaves")
		return nil
	case "off":
		if cl, err := c.device(); err == nil {
			netcap.SetDeviceProxy(cl, "")
		}
		netcap.StopProxy(c.cfg.Proxy)
		c.out.P("proxy cleared on the device and mitmweb stopped")
		return nil
	case "show":
		if len(c.args) < 2 {
			return usage("adbmap net show ID (the [id] at the end of a line)")
		}
		fs, err := netcap.ReadFlows(c.paths.Cache, time.Time{}, nil)
		if err != nil {
			return err
		}
		for _, f := range fs {
			if strings.HasPrefix(f.ID, c.args[1]) && f.Kind == "http" {
				c.out.P("%s %s -> %d in %dms", f.Method, f.URL, f.Status, f.MS)
				c.out.P("request headers: %s", headers(f.ReqH))
				if f.ReqB != "" {
					c.out.P("request body: %s", f.ReqB)
				}
				c.out.P("response headers: %s", headers(f.RespH))
				c.out.P("response body (%s): %s", f.Type, f.RespB)
				return nil
			}
		}
		var ws []string
		for _, f := range fs {
			if strings.HasPrefix(f.ID, c.args[1]) {
				ws = append(ws, f.Line())
			}
		}
		if len(ws) > 0 {
			c.out.Raw(strings.Join(ws, "\n") + "\n")
			return nil
		}
		return fmt.Errorf("no flow %s", c.args[1])
	case "", "list":
		var grep *regexp.Regexp
		if g := c.flags["g"]; g != "" {
			var err error
			if grep, err = regexp.Compile("(?i)" + g); err != nil {
				return usage("-g takes a regular expression: %v", err)
			}
		}
		since := time.Now().Add(-c.dur("since", 10*time.Minute))
		fs, err := netcap.ReadFlows(c.paths.Cache, since, grep)
		if err != nil {
			return fmt.Errorf("nothing captured yet: adbmap net on (emulator: everything decrypted; phone: proxy-aware apps)")
		}
		var lines []string
		http, ws := 0, 0
		for _, f := range fs {
			if c.has("ws") && !strings.HasPrefix(f.Kind, "ws") {
				continue
			}
			if f.Kind == "http" {
				http++
			}
			if f.Kind == "ws" {
				ws++
			}
			lines = append(lines, f.Line())
		}
		c.out.P("%d requests, %d WebSocket messages since %s", http, ws, since.Format("15:04:05"))
		n := c.num("n", 80)
		if len(lines) > n {
			c.out.P("... %d earlier (-n, --since, -g HOST)", len(lines)-n)
			lines = lines[len(lines)-n:]
		}
		c.out.Raw(strings.Join(lines, "\n") + "\n")
		c.out.P("adbmap net show ID for headers and bodies")
		return nil
	}
	return usage("adbmap net [on|off|list [-g RE] [--since 10m] [--ws]|show ID]")
}

func headers(h map[string]string) string {
	var ks []string
	for k := range h {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var b []string
	for _, k := range ks {
		b = append(b, k+": "+render.Clip(h[k], 120))
	}
	return strings.Join(b, "; ")
}

func cmdHTTP(c *ctx) error {
	s, _, err := c.session()
	if err != nil {
		return err
	}
	vm, err := dartvm.Dial(s.VMService)
	if err != nil {
		return err
	}
	defer vm.Close()
	iso, err := vm.MainIsolate()
	if err != nil {
		return err
	}
	verb := ""
	if len(c.args) > 0 {
		verb = c.args[0]
	}
	switch verb {
	case "on", "off":
		if err := vm.HTTPProfiling(iso, verb == "on"); err != nil {
			return err
		}
		c.out.P("dart:io HTTP and socket profiling %s for the app's main isolate", verb)
		if verb == "on" {
			c.out.P("only requests from now on are recorded; adbmap http lists them, adbmap http sockets shows WebSocket and socket traffic")
		}
		return nil
	case "show":
		if len(c.args) < 2 {
			return usage("adbmap http show ID")
		}
		r, err := vm.HTTPRequest(iso, c.args[1])
		if err != nil {
			return err
		}
		c.out.P("%s %s", r.Method, r.URI)
		if r.Request != nil {
			c.out.P("request headers: %s", vmHeaders(r.Request.Headers))
		}
		if len(r.RequestBody) > 0 {
			c.out.P("request body: %s", render.Clip(string(r.RequestBody), 3000))
		}
		if r.Response != nil {
			c.out.P("status %d; response headers: %s", r.Response.StatusCode, vmHeaders(r.Response.Headers))
		}
		if len(r.ResponseBody) > 0 {
			c.out.P("response body: %s", render.Clip(string(r.ResponseBody), 5000))
		}
		return nil
	case "sockets":
		ss, err := vm.Sockets(iso)
		if err != nil {
			return err
		}
		clock, _ := vm.Clock()
		c.out.P("%d sockets (WebSockets and raw sockets; message contents are not recorded by Dart)", len(ss))
		for _, so := range ss {
			open := "open"
			if so.EndTime > 0 {
				open = "closed"
			}
			when := ""
			if clock != nil {
				when = clock(so.StartTime).Format("15:04:05")
			}
			c.out.P("%s %s %s:%d %s, read %s, written %s", when, so.SocketType, so.Address, so.Port, open, render.Bytes(so.ReadBytes), render.Bytes(so.WriteBytes))
		}
		return nil
	case "", "list":
		rs, err := vm.HTTPProfile(iso)
		if err != nil {
			return err
		}
		if len(rs) == 0 {
			c.out.P("no requests recorded: adbmap http on, then use the app")
			return nil
		}
		clock, _ := vm.Clock()
		var grep *regexp.Regexp
		if g := c.flags["g"]; g != "" {
			grep, _ = regexp.Compile("(?i)" + g)
		}
		var lines []string
		for _, r := range rs {
			if grep != nil && !grep.MatchString(r.Method+" "+r.URI) {
				continue
			}
			status, size := "...", ""
			if r.Response != nil {
				status = fmt.Sprint(r.Response.StatusCode)
				if r.Response.Error != "" {
					status = "ERR " + render.Clip(r.Response.Error, 40)
				}
				size = "?"
				if r.Response.ContentLength >= 0 {
					size = render.Bytes(r.Response.ContentLength)
				}
			}
			ms := ""
			if r.EndTime > 0 {
				ms = fmt.Sprintf("%dms", (r.EndTime-r.StartTime)/1000)
			}
			when := ""
			if clock != nil {
				when = clock(r.StartTime).Format("15:04:05")
			}
			lines = append(lines, fmt.Sprintf("%s %-6s %s %s %s %s [%s]", when, r.Method, status, render.Clip(r.URI, 140), size, ms, r.ID))
		}
		n := c.num("n", 80)
		if len(lines) > n {
			c.out.P("... %d earlier", len(lines)-n)
			lines = lines[len(lines)-n:]
		}
		c.out.P("%d Dart HTTP requests (from dart:io, no proxy needed):", len(lines))
		c.out.Raw(strings.Join(lines, "\n") + "\n")
		c.out.P("adbmap http show ID for headers and bodies")
		return nil
	}
	return usage("adbmap http [on|off|list [-g RE]|show ID|sockets]")
}

func vmHeaders(h map[string][]string) string {
	m := map[string]string{}
	for k, v := range h {
		val := strings.Join(v, ", ")
		switch strings.ToLower(k) {
		case "authorization", "cookie", "set-cookie", "x-api-key", "x-csrf-token":
			val = "***"
		}
		m[k] = val
	}
	return headers(m)
}
