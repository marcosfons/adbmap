package screen

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/config"
)

type Element struct {
	N                                                  int
	Text, Desc, ID, Class, Hint, Package               string
	X1, Y1, X2, Y2                                     int
	Clickable, Checkable, Checked, Focused, Scrollable bool
	Disabled, Editable, Selected, Password, LongClick  bool
	Bar                                                bool `json:"-"`
}

func (e Element) CX() int { return (e.X1 + e.X2) / 2 }
func (e Element) CY() int { return (e.Y1 + e.Y2) / 2 }

// Flutter puts a widget's label in the content description, not the text.
func (e Element) Label() string {
	if e.Text != "" {
		return e.Text
	}
	return e.Desc
}

func (e Element) Kind() string {
	c := e.Class[strings.LastIndex(e.Class, ".")+1:]
	switch {
	case e.Editable || strings.Contains(c, "EditText"):
		return "field"
	case e.Checkable || strings.Contains(c, "CheckBox") || strings.Contains(c, "Switch") || strings.Contains(c, "Radio"):
		return "check"
	case strings.Contains(c, "Button") || e.Clickable:
		return "btn"
	case e.Scrollable || strings.Contains(c, "ScrollView") || strings.Contains(c, "RecyclerView") || strings.Contains(c, "ListView"):
		return "list"
	case strings.Contains(c, "Image"):
		return "img"
	default:
		return "text"
	}
}

func (e Element) key() string {
	l := e.Label()
	if l == "" && e.Hint != "" {
		l = "(" + e.Hint + ")"
	}
	return e.Kind() + "|" + l + "|" + e.ID
}

type Screen struct {
	Elements []Element
	Source   string
	Took     time.Duration
	Width    int
	Height   int
}

// Both readers wait for an idle screen by default and fail after 10 s on any animation; the
// Android CLI can skip that wait, uiautomator cannot.
func Read(c adb.Client, androidCLI string) (*Screen, error) {
	start := time.Now()
	var errs []string
	if androidCLI != "" {
		out, err := runCLI(c, androidCLI, "layout", "--device="+c.Serial, "--no-idle")
		if err == nil {
			els, w, h, perr := ParseLayoutJSON(out)
			if perr == nil {
				els = filter(els)
				fillHints(c, els)
				return &Screen{Elements: els, Source: "android-cli", Took: time.Since(start), Width: w, Height: h}, nil
			}
			errs = append(errs, "android layout: "+perr.Error())
		} else {
			errs = append(errs, "android layout: "+clip(strings.TrimSpace(string(out)), 200))
		}
	}
	out, err := c.Shell(20*time.Second, "f=/data/local/tmp/adbmap-ui.xml; uiautomator dump $f >/dev/null 2>&1; cat $f 2>/dev/null; rm -f $f")
	if err == nil && strings.Contains(out, "<hierarchy") {
		els, perr := ParseUIAutomator(out)
		if perr == nil {
			w, h := 0, 0
			for _, e := range els {
				w, h = max(w, e.X2), max(h, e.Y2)
			}
			return &Screen{Elements: filter(els), Source: "uiautomator", Took: time.Since(start), Width: w, Height: h}, nil
		}
		err = perr
	}
	if err == nil {
		err = fmt.Errorf("%s", strings.TrimSpace(out))
	}
	errs = append(errs, "uiautomator: "+err.Error())
	return nil, fmt.Errorf("could not read the screen: %s", strings.Join(errs, "; "))
}

// runCLI restarts the Android CLI's on-device helper once when it lost its connection, as it does
// whenever adbd restarts (adb root, unroot, a reconnected cable).
func runCLI(c adb.Client, androidCLI string, args ...string) ([]byte, error) {
	out, err := exec.Command(androidCLI, args...).CombinedOutput()
	if bytes.Contains(out, []byte("instrumentation server")) {
		c.Shell(5*time.Second, "am force-stop com.android.cli.interact.instrumentation")
		out, err = exec.Command(androidCLI, args...).CombinedOutput()
	}
	return out, err
}

var reBounds = regexp.MustCompile(`\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]`)

func parseBounds(s string, e *Element) bool {
	m := reBounds.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	e.X1, _ = strconv.Atoi(m[1])
	e.Y1, _ = strconv.Atoi(m[2])
	e.X2, _ = strconv.Atoi(m[3])
	e.Y2, _ = strconv.Atoi(m[4])
	return true
}

func ParseLayoutJSON(b []byte) ([]Element, int, int, error) {
	// The first call on a device prints an install notice before the JSON.
	if i := bytes.IndexAny(b, "[{"); i > 0 {
		b = b[i:]
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, 0, 0, err
	}
	var els []Element
	w, h := 0, 0
	var bar bool
	keyboard = false
	var walk func(x any, pkg string)
	walk = func(x any, pkg string) {
		switch t := x.(type) {
		case []any:
			for _, i := range t {
				walk(i, pkg)
			}
		case map[string]any:
			if p := str(t, "package"); p != "" {
				pkg = p
			}
			if _, isWin := t["window-title"]; isWin {
				e := Element{}
				if parseBounds(str(t, "bounds"), &e) {
					if boolOf(t, "active") {
						w, h = max(w, e.X2), max(h, e.Y2)
					}
					// The status and navigation bars are thin system windows: their clock and icons
					// would open every listing.
					bar = str(t, "type") == "SYSTEM" && e.Y2-e.Y1 < 220 || strings.Contains(str(t, "type"), "INPUT")
					if strings.Contains(str(t, "type"), "INPUT") {
						keyboard = true
					}
				}
			} else if bs := str(t, "bounds"); bs != "" && !boolOf(t, "hidden") && !boolOf(t, "off-screen") {
				e := Element{Text: str(t, "text"), Desc: first(str(t, "content-desc"), str(t, "contentDescription"), str(t, "desc")),
					ID: first(str(t, "resource-id"), str(t, "id")), Class: str(t, "class"), Hint: str(t, "hint"), Package: pkg,
					Clickable: boolOf(t, "clickable"), Checkable: boolOf(t, "checkable"), Checked: boolOf(t, "checked"),
					Focused: boolOf(t, "focused"), Scrollable: boolOf(t, "scrollable"), Disabled: boolOf(t, "disabled") || t["enabled"] == false,
					Editable: boolOf(t, "editable"), Selected: boolOf(t, "selected"), Password: boolOf(t, "password"), LongClick: boolOf(t, "long-clickable"), Bar: bar}
				if list, ok := t["interactions"].([]any); ok {
					for _, it := range list {
						switch it {
						case "CLICKABLE":
							e.Clickable = true
						case "LONG_CLICKABLE":
							e.LongClick = true
						case "EDITABLE":
							e.Editable = true
						case "PASSWORD":
							e.Password = true
						case "CHECKABLE":
							e.Checkable = true
						case "CHECKED":
							e.Checked = true
						case "SCROLLABLE":
							e.Scrollable = true
						case "SELECTED":
							e.Selected = true
						case "FOCUSED":
							e.Focused = true
						}
					}
				}
				if parseBounds(bs, &e) {
					els = append(els, e)
				}
			}
			for k, c := range t {
				if k != "bounds" {
					walk(c, pkg)
				}
			}
		}
	}
	walk(v, "")
	return els, w, h, nil
}

type xmlNode struct {
	Attrs []xml.Attr `xml:",any,attr"`
	Nodes []xmlNode  `xml:"node"`
}

func ParseUIAutomator(s string) ([]Element, error) {
	i := strings.Index(s, "<?xml")
	if i < 0 {
		i = strings.Index(s, "<hierarchy")
	}
	if j := strings.LastIndex(s, "</hierarchy>"); i >= 0 && j > i {
		s = s[i : j+len("</hierarchy>")]
	}
	var root xmlNode
	if err := xml.Unmarshal([]byte(s), &root); err != nil {
		return nil, err
	}
	var els []Element
	var walk func(n xmlNode)
	walk = func(n xmlNode) {
		a := map[string]string{}
		for _, at := range n.Attrs {
			a[at.Name.Local] = at.Value
		}
		if b, ok := a["bounds"]; ok {
			e := Element{Text: a["text"], Desc: a["content-desc"], ID: a["resource-id"], Class: a["class"], Hint: a["hint"], Package: a["package"],
				Clickable: a["clickable"] == "true", Checkable: a["checkable"] == "true", Checked: a["checked"] == "true",
				Focused: a["focused"] == "true", Scrollable: a["scrollable"] == "true", Disabled: a["enabled"] == "false",
				Selected: a["selected"] == "true", Password: a["password"] == "true", LongClick: a["long-clickable"] == "true"}
			e.Editable = strings.Contains(e.Class, "EditText")
			if parseBounds(b, &e) {
				els = append(els, e)
			}
		}
		for _, c := range n.Nodes {
			walk(c)
		}
	}
	walk(root)
	return els, nil
}

func filter(els []Element) []Element {
	var out []Element
	seen := map[string]bool{}
	for _, e := range els {
		if e.Bar && !ShowBars {
			continue
		}
		if e.X2 <= e.X1 || e.Y2 <= e.Y1 {
			continue
		}
		e.Text = strings.TrimSpace(e.Text)
		e.Desc = strings.TrimSpace(e.Desc)
		if e.Label() == "" && !e.Editable && !actionable(e) {
			continue
		}
		k := fmt.Sprintf("%s|%d|%d|%d|%d", e.Label(), e.X1, e.Y1, e.X2, e.Y2)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if abs(out[i].Y1-out[j].Y1) > 8 {
			return out[i].Y1 < out[j].Y1
		}
		return out[i].X1 < out[j].X1
	})
	for i := range out {
		out[i].N = i + 1
	}
	return out
}

var ShowBars bool

// HintDir keeps the hints uiautomator found, per device and screen position: the Android CLI's
// layout leaves a field's hint out, and Flutter puts a text field's label there.
var HintDir string

func fillHints(c adb.Client, els []Element) {
	var need []int
	for i, e := range els {
		if e.Editable && e.Text == "" && e.Desc == "" && e.Hint == "" {
			need = append(need, i)
		}
	}
	if len(need) == 0 || HintDir == "" {
		return
	}
	path := filepath.Join(HintDir, c.Serial+".json")
	cache := map[string]string{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &cache)
	}
	key := func(e Element) string { return fmt.Sprintf("%s|%d,%d,%d,%d", e.Package, e.X1, e.Y1, e.X2, e.Y2) }
	missing := false
	for _, i := range need {
		if h, ok := cache[key(els[i])]; ok {
			els[i].Hint = h
		} else {
			missing = true
		}
	}
	if !missing {
		return
	}
	// uiautomator cannot run while the Android CLI's instrumentation holds the accessibility
	// connection; the CLI starts it again on its next call.
	out, err := c.Shell(8*time.Second, "am force-stop com.android.cli.interact.instrumentation; f=/data/local/tmp/adbmap-ui.xml; uiautomator dump $f >/dev/null 2>&1; cat $f 2>/dev/null; rm -f $f")
	if err != nil {
		return
	}
	ui, err := ParseUIAutomator(out)
	if err != nil {
		return
	}
	for _, i := range need {
		k := key(els[i])
		if _, ok := cache[k]; ok {
			continue
		}
		for _, u := range ui {
			if u.X1 == els[i].X1 && u.Y1 == els[i].Y1 && u.X2 == els[i].X2 && u.Y2 == els[i].Y2 && strings.Contains(u.Class, "EditText") {
				cache[k] = u.Hint
				els[i].Hint = u.Hint
				break
			}
		}
	}
	if len(cache) > 1000 {
		cache = map[string]string{}
	}
	if b, err := json.Marshal(cache); err == nil {
		os.MkdirAll(HintDir, 0o755)
		config.WriteAtomic(path, b)
	}
}

// keyboard is set by the last layout read when an input method window was on screen.
var keyboard bool

func KeyboardOpen() bool { return keyboard }

func actionable(e Element) bool {
	if e.Clickable && e.Y2-e.Y1 < 400 || e.Checkable {
		return true
	}
	for _, k := range []string{"EditText", "Button", "CheckBox", "Switch", "RadioButton", "SeekBar", "Spinner"} {
		if strings.Contains(e.Class, k) {
			return true
		}
	}
	return false
}

func Line(e Element) string {
	label := e.Label()
	if e.Editable && e.Text == "" && e.Hint != "" {
		label = "(" + e.Hint + ")"
	}
	label = strings.ReplaceAll(label, "\n", " / ")
	var b strings.Builder
	fmt.Fprintf(&b, "%-3d %-5s %q", e.N, e.Kind(), clip(label, 90))
	if e.Editable && e.Desc != "" && e.Text != "" {
		fmt.Fprintf(&b, " (%s)", clip(e.Desc, 30))
	}
	if e.ID != "" {
		fmt.Fprintf(&b, " id=%s", e.ID[strings.LastIndex(e.ID, "/")+1:])
	}
	fmt.Fprintf(&b, " @%d,%d", e.CX(), e.CY())
	for _, f := range []struct {
		on   bool
		name string
	}{{e.Focused, "focused"}, {e.Checked, "checked"}, {e.Selected, "selected"}, {e.Disabled, "disabled"}, {e.Scrollable, "scrolls"}, {e.Password, "password"}} {
		if f.on {
			b.WriteString(" " + f.name)
		}
	}
	return b.String()
}

func Diff(prev []string, els []Element) (added, gone []Element, goneKeys []string) {
	have := map[string]bool{}
	for _, k := range prev {
		have[k] = true
	}
	now := map[string]bool{}
	for _, e := range els {
		now[e.key()] = true
		if !have[e.key()] {
			added = append(added, e)
		}
	}
	for _, k := range prev {
		if !now[k] {
			goneKeys = append(goneKeys, k)
		}
	}
	return added, nil, goneKeys
}

func ElementKeys(els []Element) []string {
	var k []string
	for _, e := range els {
		k = append(k, e.key())
	}
	return k
}

type saved struct {
	Keys     []string  `json:"keys"`
	Elements []Element `json:"elements"`
	At       time.Time `json:"at"`
}

func savedPath(state, serial string) string { return filepath.Join(state, "screens", serial+".json") }

func Remember(state, serial string, s *Screen) {
	b, _ := json.Marshal(saved{Keys: ElementKeys(s.Elements), Elements: s.Elements, At: time.Now()})
	config.WriteAtomic(savedPath(state, serial), b)
}

func Last(state, serial string) ([]string, []Element, time.Time) {
	var s saved
	b, err := os.ReadFile(savedPath(state, serial))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return nil, nil, time.Time{}
	}
	return s.Keys, s.Elements, s.At
}

func str(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func boolOf(m map[string]any, k string) bool {
	switch v := m[k].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

func first(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
