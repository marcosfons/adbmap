package cli

import (
	"fmt"
	"image"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
	"github.com/marcosfons/adbmap/internal/app"
	"github.com/marcosfons/adbmap/internal/device"
	"github.com/marcosfons/adbmap/internal/logs"
	"github.com/marcosfons/adbmap/internal/render"
	"github.com/marcosfons/adbmap/internal/screen"
)

func (c *ctx) read(cl adb.Client) (*screen.Screen, error) {
	screen.ShowBars = c.has("all")
	screen.HintDir = filepath.Join(c.paths.State, "hints")
	return screen.Read(cl, c.androidCLI())
}

func (c *ctx) printScreen(cl adb.Client, s *screen.Screen) {
	c.out.Hint = "the rest is further down the list: adbmap swipe up, then adbmap ui"
	for _, e := range s.Elements {
		c.out.P("%s", screen.Line(e))
	}
	if screen.KeyboardOpen() && !c.has("all") {
		c.out.P("(keyboard open; adbmap key back hides it, --all lists its keys)")
	}
	if len(s.Elements) == 0 {
		c.out.P("(nothing readable: a game, a video, a WebView without accessibility, or the screen is off; adbmap shot shows it)")
	}
	screen.Remember(c.paths.State, cl.Serial, s)
}

func cmdUI(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	s, err := c.read(cl)
	if err != nil {
		return err
	}
	focus, _ := cl.Shell(5*time.Second, "dumpsys window | grep -m1 -E 'mCurrentFocus'")
	f := strings.Fields(focus)
	front := ""
	if len(f) > 0 {
		front = strings.TrimSuffix(f[len(f)-1], "}")
	}
	c.out.P("%s - %s - %d elements (%s, %s)", c.name(cl.Serial), firstOf(front, "?"), len(s.Elements), s.Source, render.Dur(s.Took))
	c.printScreen(cl, s)
	return nil
}

// step is what every action does after acting: wait for its condition, show what changed on
// screen and the app's log lines from the step.
func (c *ctx) step(cl adb.Client, since float64, what string, start time.Time) error {
	until, gone := c.flags["until"], c.flags["gone"]
	timeout := c.dur("timeout", 10*time.Second)
	var s *screen.Screen
	var err error
	waited := ""
	switch {
	case until != "" || gone != "":
		target := firstOf(until, gone)
		deadline := time.Now().Add(timeout)
		for {
			s, err = c.read(cl)
			if err == nil {
				_, _, merr := screen.Match(s.Elements, target, 0)
				if (until != "" && merr == nil) || (gone != "" && merr != nil) {
					word := "appeared"
					if gone != "" {
						word = "is gone"
					}
					waited = fmt.Sprintf("; %q %s after %s", target, word, render.Dur(time.Since(start)))
					break
				}
			}
			if time.Now().After(deadline) {
				prevKeys, _, _ := screen.Last(c.paths.State, cl.Serial)
				c.out.P("%s; waited %s and %q did not %s", what, render.Dur(timeout), target, map[bool]string{true: "appear", false: "go"}[until != ""])
				if s != nil {
					c.diff(cl, prevKeys, s)
				}
				c.appLog(cl, since)
				return fmt.Errorf("condition not met")
			}
			time.Sleep(250 * time.Millisecond)
		}
	default:
		s, err = c.settle(cl, 3*time.Second)
		if err != nil {
			return err
		}
	}
	prevKeys, _, _ := screen.Last(c.paths.State, cl.Serial)
	c.out.P("%s%s", what, waited)
	c.diff(cl, prevKeys, s)
	c.appLog(cl, since)
	return nil
}

// settle reads the screen until two readings agree, so the answer is not a frame mid-animation.
func (c *ctx) settle(cl adb.Client, max time.Duration) (*screen.Screen, error) {
	deadline := time.Now().Add(max)
	time.Sleep(300 * time.Millisecond)
	prev, err := c.read(cl)
	if err != nil {
		return nil, err
	}
	for time.Now().Before(deadline) {
		cur, err := c.read(cl)
		if err != nil {
			return prev, nil
		}
		if strings.Join(screen.ElementKeys(cur.Elements), "\n") == strings.Join(screen.ElementKeys(prev.Elements), "\n") {
			return cur, nil
		}
		prev = cur
	}
	return prev, nil
}

func (c *ctx) diff(cl adb.Client, prevKeys []string, s *screen.Screen) {
	added, _, gone := screen.Diff(prevKeys, s.Elements)
	if prevKeys == nil || len(added) > len(s.Elements)*6/10 {
		c.out.P("screen (%d elements):", len(s.Elements))
		c.printScreen(cl, s)
		return
	}
	if len(added) == 0 && len(gone) == 0 {
		c.out.P("screen unchanged (%d elements; adbmap ui lists them)", len(s.Elements))
		screen.Remember(c.paths.State, cl.Serial, s)
		return
	}
	c.out.P("screen: %d new, %d gone (%d elements; adbmap ui lists all)", len(added), len(gone), len(s.Elements))
	for _, e := range added {
		c.out.P("+ %s", screen.Line(e))
	}
	for i, k := range gone {
		if i == 8 {
			c.out.P("- ... %d more", len(gone)-8)
			break
		}
		p := strings.SplitN(k, "|", 3)
		c.out.P("- %s %q", p[0], render.Clip(strings.ReplaceAll(p[1], "\n", " / "), 60))
	}
	screen.Remember(c.paths.State, cl.Serial, s)
}

// appLog prints the app's warnings and errors logged during the step.
func (c *ctx) appLog(cl adb.Client, since float64) {
	if since == 0 {
		return
	}
	pkg := c.flags["p"]
	if pkg == "" && c.proj != nil {
		pkg, _ = c.pkg(cl)
	}
	if pkg == "" {
		return
	}
	a, _ := device.ReadApp(cl, pkg)
	if a == nil {
		return
	}
	ls, err := logs.Read(cl, since, "")
	if err != nil {
		return
	}
	ls = logs.Filter(ls, a.UID, a.PIDs, a.Package, c.tags())
	var keep []logs.Line
	for _, l := range ls {
		if !noise.MatchString(l.Tag) {
			keep = append(keep, l)
		}
	}
	r := logs.Render(keep, 'W', nil)
	var dart []string
	for _, s := range app.Sessions(c.paths.State) {
		if off, ok := c.runLogs[s.Serial]; ok && s.Serial == cl.Serial {
			dart = append(dart, app.ErrorsSince(s.Log, off)...)
		}
	}
	for _, e := range dart {
		c.out.P("flutter error during the step: %s", e)
	}
	if r.Total == 0 {
		return
	}
	c.out.P("app log during the step (%d warnings and errors):", r.Total)
	lines := r.Lines
	if len(lines) > 12 {
		c.out.P("  ... %d earlier lines (adbmap log -l W)", len(lines)-12)
		lines = lines[len(lines)-12:]
	}
	for _, l := range lines {
		c.out.P("  %s", l)
	}
}

// Renderer and driver chatter every app logs on start; adbmap log still shows it.
var noise = regexp.MustCompile(`^(HWUI|OpenGLRenderer|EGL_emulation|libEGL|Gralloc\d*|AdrenoGLES.*|IntentUtils|ziparchive|ImeTracker|InsetsController|WindowOnBackDispatcher|FrameTracker|VRI\[.*|BLASTBufferQueue.*)$`)

func (c *ctx) tags() []string {
	if c.proj != nil {
		return c.proj.Tags
	}
	return nil
}

func (c *ctx) target(cl adb.Client, t string) (*screen.Element, error) {
	if strings.HasPrefix(t, "#") {
		_, els, _ := screen.Last(c.paths.State, cl.Serial)
		e, note, err := screen.Match(els, t, 0)
		if note != "" {
			c.out.P("(%s)", note)
		}
		return e, err
	}
	s, err := c.read(cl)
	if err != nil {
		return nil, err
	}
	e, note, err := screen.Match(s.Elements, t, c.num("nth", 0))
	if note != "" {
		c.out.P("(%s)", note)
	}
	return e, err
}

func cmdTap(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	if len(c.args) == 0 {
		return usage("adbmap tap TARGET (text on screen, #N from adbmap ui, id=NAME or x,y) [--until TEXT|--gone TEXT] [--nth N] [--long]")
	}
	t := strings.Join(c.args, " ")
	start := time.Now()
	since := logs.DeviceNow(cl)
	e, err := c.target(cl, t)
	if err != nil {
		return err
	}
	if c.has("long") {
		_, err = cl.Shell(10*time.Second, fmt.Sprintf("input swipe %d %d %d %d 700", e.CX(), e.CY(), e.CX(), e.CY()))
	} else {
		err = screen.Tap(cl, e.CX(), e.CY())
	}
	if err != nil {
		return err
	}
	label := e.Label()
	if label == "" {
		label = t
	}
	return c.step(cl, since, fmt.Sprintf("tapped %q at %d,%d", render.Clip(strings.ReplaceAll(label, "\n", " / "), 60), e.CX(), e.CY()), start)
}

func cmdType(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	if len(c.args) == 0 && !c.has("clear") {
		return usage("adbmap type TEXT [--into TARGET] [--clear] [--enter]")
	}
	text := strings.Join(c.args, " ")
	start := time.Now()
	since := logs.DeviceNow(cl)
	clear := 0
	password := false
	if into := c.flags["into"]; into != "" {
		e, err := c.target(cl, into)
		if err != nil {
			return err
		}
		if !e.Editable && !strings.Contains(e.Class, "EditText") {
			_, els, _ := screen.Last(c.paths.State, cl.Serial)
			if f := screen.FieldBelow(els, *e); f != nil {
				e = f
			}
		}
		password = e.Password
		if err := screen.Tap(cl, e.CX(), e.CY()); err != nil {
			return err
		}
		time.Sleep(250 * time.Millisecond)
		if c.has("clear") {
			clear = len([]rune(e.Text)) + 2
		}
	} else if c.has("clear") {
		clear = 80
	}
	if err := screen.Type(cl, c.androidCLI(), text, clear, c.has("enter")); err != nil {
		return err
	}
	shown := text
	if password || regexp.MustCompile(`(?i)pass|senha|secret|token`).MatchString(c.flags["into"]) {
		shown = strings.Repeat("*", len([]rune(text)))
	}
	return c.step(cl, since, fmt.Sprintf("typed %q", render.Clip(shown, 60)), start)
}

func cmdKey(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	if len(c.args) == 0 {
		return usage("adbmap key KEY... (back home enter tab del menu power wake recents up down left right esc, or KEYCODE_X)")
	}
	start := time.Now()
	since := logs.DeviceNow(cl)
	if err := screen.PressKeys(cl, c.args); err != nil {
		return err
	}
	return c.step(cl, since, "pressed "+strings.Join(c.args, " "), start)
}

func cmdSwipe(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	if len(c.args) == 0 {
		return usage("adbmap swipe up|down|left|right [--on TARGET] [--times N]")
	}
	start := time.Now()
	since := logs.DeviceNow(cl)
	x1, y1, x2, y2 := 0, 0, 0, 0
	if on := c.flags["on"]; on != "" {
		e, err := c.target(cl, on)
		if err != nil {
			return err
		}
		x1, y1, x2, y2 = e.X1, e.Y1, e.X2, e.Y2
	} else {
		out, _ := cl.Shell(5*time.Second, "wm size")
		m := regexp.MustCompile(`(\d+)x(\d+)\s*$`).FindStringSubmatch(strings.TrimSpace(out))
		if m == nil {
			return fmt.Errorf("could not read the screen size")
		}
		x2, _ = strconv.Atoi(m[1])
		y2, _ = strconv.Atoi(m[2])
	}
	for i := 0; i < max(1, c.num("times", 1)); i++ {
		if err := screen.Swipe(cl, c.args[0], x1, y1, x2, y2, 250); err != nil {
			return err
		}
	}
	return c.step(cl, since, "swiped "+c.args[0], start)
}

func cmdWait(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	start := time.Now()
	timeout := c.dur("timeout", 15*time.Second)
	if re := c.flags["log"]; re != "" {
		rx, err := regexp.Compile(re)
		if err != nil {
			return usage("--log takes a regular expression: %v", err)
		}
		a, err := c.app(cl)
		if err != nil {
			return err
		}
		since := logs.DeviceNow(cl) - 1
		for time.Since(start) < timeout {
			ls, _ := logs.Read(cl, since, "")
			for _, l := range logs.Filter(ls, a.UID, a.PIDs, a.Package, c.tags()) {
				if rx.MatchString(l.Tag + ": " + l.Msg) {
					c.out.P("log line after %s: %s %s: %s", render.Dur(time.Since(start)), l.Time().Format("15:04:05.000"), l.Tag, render.Clip(l.Msg, 300))
					return nil
				}
			}
			time.Sleep(400 * time.Millisecond)
		}
		return fmt.Errorf("no %s log line matched %q in %s", a.Package, re, render.Dur(timeout))
	}
	if len(c.args) == 0 {
		return usage("adbmap wait TEXT [--gone] [--timeout 15s], or adbmap wait --log REGEX")
	}
	t := strings.Join(c.args, " ")
	if c.has("gone") {
		c.flags["gone"] = t
	} else {
		c.flags["until"] = t
	}
	c.flags["timeout"] = timeout.String()
	return c.step(cl, 0, "waited", start)
}

func cmdShot(c *ctx) error {
	cl, err := c.device()
	if err != nil {
		return err
	}
	name := ""
	if len(c.args) > 0 {
		name = strings.Join(c.args, "-")
	}
	var crop *image.Rectangle
	if cr := c.flags["crop"]; cr != "" {
		var r image.Rectangle
		if p := strings.Split(cr, ","); len(p) == 4 {
			n := make([]int, 4)
			for i := range p {
				n[i], _ = strconv.Atoi(strings.TrimSpace(p[i]))
			}
			r = image.Rect(n[0], n[1], n[0]+n[2], n[1]+n[3])
		} else {
			e, err := c.target(cl, cr)
			if err != nil {
				return err
			}
			r = image.Rect(e.X1-24, e.Y1-24, e.X2+24, e.Y2+24)
		}
		crop = &r
	}
	dir := filepath.Join(c.paths.Cache, "shots", cl.Serial, time.Now().Format("2006-01-02"))
	s, err := screen.Capture(cl, dir, name, c.num("width", c.cfg.Shot.Width), c.num("quality", c.cfg.Shot.Quality), c.has("full"), crop)
	if err != nil {
		return err
	}
	c.out.P("%s", s.Path)
	c.out.P("%dx%d from %dx%d, %s, %s (Read the path to see it; --full keeps every pixel)", s.Width, s.Height, s.SrcW, s.SrcH, render.Bytes(int64(s.Bytes)), render.Dur(s.Took))
	return nil
}
