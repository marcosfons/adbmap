package dartvm

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"
)

// VM is a JSON-RPC connection to a Dart VM service. The protocol needs only text frames, so a
// small WebSocket client here avoids a dependency.
type VM struct {
	conn net.Conn
	br   *bufio.Reader
	id   int
}

// Dial takes the URI flutter run prints (http://127.0.0.1:PORT/TOKEN=/).
func Dial(httpURI string) (*VM, error) {
	u, err := url.Parse(httpURI)
	if err != nil {
		return nil, err
	}
	path := strings.TrimSuffix(u.Path, "/") + "/ws"
	conn, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
	if err != nil {
		return nil, fmt.Errorf("the VM service at %s does not answer (did flutter run end?): %w", u.Host, err)
	}
	key := make([]byte, 16)
	rand.Read(key)
	k := base64.StdEncoding.EncodeToString(key)
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, u.Host, k)
	br := bufio.NewReader(conn)
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		conn.Close()
		return nil, fmt.Errorf("VM service refused the WebSocket: %s", strings.TrimSpace(status))
	}
	accept := ""
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, err
		}
		if line == "\r\n" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, "Sec-WebSocket-Accept") {
			accept = strings.TrimSpace(v)
		}
	}
	h := sha1.Sum([]byte(k + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if accept != base64.StdEncoding.EncodeToString(h[:]) {
		conn.Close()
		return nil, fmt.Errorf("VM service answered with a wrong WebSocket accept key")
	}
	return &VM{conn: conn, br: br}, nil
}

func (v *VM) Close() { v.conn.Close() }

func (v *VM) send(p []byte) error {
	// Client frames must be masked (RFC 6455 5.3).
	hdr := []byte{0x81}
	mask := make([]byte, 4)
	rand.Read(mask)
	switch n := len(p); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 1<<16:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		b := make([]byte, 8)
		binary.BigEndian.PutUint64(b, uint64(n))
		hdr = append(append(hdr, 0x80|127), b...)
	}
	hdr = append(hdr, mask...)
	m := make([]byte, len(p))
	for i := range p {
		m[i] = p[i] ^ mask[i%4]
	}
	_, err := v.conn.Write(append(hdr, m...))
	return err
}

func (v *VM) recv() ([]byte, error) {
	var msg []byte
	for {
		h := make([]byte, 2)
		if _, err := io.ReadFull(v.br, h); err != nil {
			return nil, err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		n := int64(h[1] & 0x7f)
		switch n {
		case 126:
			b := make([]byte, 2)
			io.ReadFull(v.br, b)
			n = int64(binary.BigEndian.Uint16(b))
		case 127:
			b := make([]byte, 8)
			io.ReadFull(v.br, b)
			n = int64(binary.BigEndian.Uint64(b))
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(v.br, p); err != nil {
			return nil, err
		}
		switch op {
		case 0x8:
			return nil, fmt.Errorf("VM service closed the connection")
		case 0x9:
			continue
		}
		msg = append(msg, p...)
		if fin {
			return msg, nil
		}
	}
}

// Call sends one request and waits for its answer, skipping the events in between.
func (v *VM) Call(method string, params map[string]any, timeout time.Duration) (json.RawMessage, error) {
	v.id++
	id := fmt.Sprint(v.id)
	if params == nil {
		params = map[string]any{}
	}
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	v.conn.SetDeadline(time.Now().Add(timeout))
	if err := v.send(req); err != nil {
		return nil, err
	}
	for {
		b, err := v.recv()
		if err != nil {
			return nil, err
		}
		var r struct {
			ID     any             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(b, &r) != nil || fmt.Sprint(r.ID) != id {
			continue
		}
		if r.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, r.Error.Message)
		}
		return r.Result, nil
	}
}

// MainIsolate is the isolate running the app's main(), which owns dart:io's profiles.
func (v *VM) MainIsolate() (string, error) {
	raw, err := v.Call("getVM", nil, 5*time.Second)
	if err != nil {
		return "", err
	}
	var vm struct {
		Isolates []struct{ ID, Name string } `json:"isolates"`
	}
	json.Unmarshal(raw, &vm)
	for _, i := range vm.Isolates {
		if i.Name == "main" {
			return i.ID, nil
		}
	}
	if len(vm.Isolates) > 0 {
		return vm.Isolates[0].ID, nil
	}
	return "", fmt.Errorf("the VM has no isolate")
}

type Request struct {
	ID        string `json:"id"`
	Method    string `json:"method"`
	URI       string `json:"uri"`
	StartTime int64  `json:"startTime"`
	EndTime   int64  `json:"endTime"`
	Request   *struct {
		ContentLength int64               `json:"contentLength"`
		Headers       map[string][]string `json:"headers"`
	} `json:"request"`
	Response *struct {
		StatusCode    int                 `json:"statusCode"`
		ContentLength int64               `json:"contentLength"`
		Headers       map[string][]string `json:"headers"`
		Error         string              `json:"error"`
	} `json:"response"`
	RequestBody  []byte `json:"requestBody"`
	ResponseBody []byte `json:"responseBody"`
}

// HTTPProfiling turns dart:io's HTTP recording on or off; only requests after "on" are kept.
func (v *VM) HTTPProfiling(iso string, on bool) error {
	_, err := v.Call("ext.dart.io.httpEnableTimelineLogging", map[string]any{"isolateId": iso, "enabled": on}, 5*time.Second)
	if err != nil {
		return err
	}
	_, err = v.Call("ext.dart.io.socketProfilingEnabled", map[string]any{"isolateId": iso, "enabled": on}, 5*time.Second)
	return err
}

func (v *VM) HTTPProfile(iso string) ([]Request, error) {
	raw, err := v.Call("ext.dart.io.getHttpProfile", map[string]any{"isolateId": iso}, 15*time.Second)
	if err != nil {
		return nil, err
	}
	var p struct {
		Requests []Request `json:"requests"`
	}
	return p.Requests, json.Unmarshal(raw, &p)
}

func (v *VM) HTTPRequest(iso, id string) (*Request, error) {
	raw, err := v.Call("ext.dart.io.getHttpProfileRequest", map[string]any{"isolateId": iso, "id": id}, 15*time.Second)
	if err != nil {
		return nil, err
	}
	r := &Request{}
	return r, json.Unmarshal(raw, r)
}

type Socket struct {
	ID         string `json:"id"`
	Address    string `json:"address"`
	Port       int    `json:"port"`
	SocketType string `json:"socketType"`
	StartTime  int64  `json:"startTime"`
	EndTime    int64  `json:"endTime"`
	ReadBytes  int64  `json:"readBytes"`
	WriteBytes int64  `json:"writeBytes"`
	LastRead   int64  `json:"lastReadTime"`
	LastWrite  int64  `json:"lastWriteTime"`
}

func (v *VM) Sockets(iso string) ([]Socket, error) {
	raw, err := v.Call("ext.dart.io.getSocketProfile", map[string]any{"isolateId": iso}, 15*time.Second)
	if err != nil {
		return nil, err
	}
	var p struct {
		Sockets []Socket `json:"sockets"`
	}
	return p.Sockets, json.Unmarshal(raw, &p)
}

// Socket profiles use the VM's monotonic timeline clock and newer HTTP profiles epoch microseconds;
// an epoch value is three orders of magnitude larger, which tells them apart.
func (v *VM) Clock() (func(int64) time.Time, error) {
	raw, err := v.Call("getVMTimelineMicros", nil, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var t struct {
		Timestamp int64 `json:"timestamp"`
	}
	json.Unmarshal(raw, &t)
	now := time.Now()
	return func(us int64) time.Time {
		if us > 1e15 {
			return time.UnixMicro(us)
		}
		return now.Add(time.Duration(us-t.Timestamp) * time.Microsecond)
	}, nil
}
