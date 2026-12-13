package screen

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
)

func Match(els []Element, target string, nth int) (*Element, string, error) {
	t := strings.TrimSpace(target)
	if strings.HasPrefix(t, "#") {
		n, err := strconv.Atoi(t[1:])
		if err == nil {
			for i := range els {
				if els[i].N == n {
					return &els[i], "", nil
				}
			}
			return nil, "", fmt.Errorf("no element #%d on the last listing (it has %d)", n, len(els))
		}
	}
	if x, y, ok := strings.Cut(t, ","); ok {
		xi, e1 := strconv.Atoi(strings.TrimSpace(x))
		yi, e2 := strconv.Atoi(strings.TrimSpace(y))
		if e1 == nil && e2 == nil {
			return &Element{X1: xi, Y1: yi, X2: xi, Y2: yi}, "", nil
		}
	}
	byID := strings.HasPrefix(t, "id=")
	q := Fold(strings.TrimPrefix(t, "id="))
	tiers := make([][]Element, 6)
	for _, e := range els {
		id := Fold(e.ID[strings.LastIndex(e.ID, "/")+1:])
		lab := Fold(e.Label())
		firstLine := Fold(strings.SplitN(e.Label(), "\n", 2)[0])
		hint := Fold(e.Hint)
		switch {
		case byID && id == q:
			tiers[0] = append(tiers[0], e)
		case byID:
		case lab == q || firstLine == q || hint == q || id == q:
			tiers[0] = append(tiers[0], e)
		case strings.HasPrefix(lab, q) || strings.HasPrefix(hint, q):
			tiers[1] = append(tiers[1], e)
		case len(q) >= 3 && (strings.Contains(lab, q) || strings.Contains(hint, q)):
			tiers[2] = append(tiers[2], e)
		case len(q) >= 4 && near(firstLine, q):
			tiers[3] = append(tiers[3], e)
		}
	}
	for ti, c := range tiers {
		if len(c) == 0 {
			continue
		}
		var act []Element
		for _, e := range c {
			if actionable(e) || e.Editable {
				act = append(act, e)
			}
		}
		if len(act) > 0 {
			c = act
		}
		pick := 0
		if nth > 0 {
			if nth > len(c) {
				return nil, "", fmt.Errorf("only %d elements match %q", len(c), target)
			}
			pick = nth - 1
		}
		e := c[pick]
		note := ""
		if ti == 3 {
			note = fmt.Sprintf("used %q for %q (the only close one)", e.Label(), target)
			if len(c) > 1 {
				return nil, "", fmt.Errorf("nothing says %q; close: %s", target, names(c, 8))
			}
		} else if len(c) > 1 && nth == 0 {
			note = fmt.Sprintf("1 of %d matches for %q (--nth N picks another): %s", len(c), target, names(c, 5))
		}
		return &e, note, nil
	}
	return nil, "", fmt.Errorf("nothing on screen says %q. On screen: %s", target, names(els, 14))
}

// Flutter fields often carry no label of their own; the text above them names them.
func FieldBelow(els []Element, label Element) *Element {
	var best *Element
	for i := range els {
		e := els[i]
		if !(e.Editable || strings.Contains(e.Class, "EditText")) || e.Y1 < label.Y1 || e.Y1-label.Y2 > 160 {
			continue
		}
		if best == nil || e.Y1 < best.Y1 {
			best = &els[i]
		}
	}
	return best
}

func names(els []Element, n int) string {
	var b []string
	for i, e := range els {
		if i == n {
			b = append(b, fmt.Sprintf("... %d more", len(els)-n))
			break
		}
		l := e.Label()
		if l == "" {
			l = e.ID
		}
		b = append(b, fmt.Sprintf("#%d %q", e.N, clip(strings.ReplaceAll(l, "\n", " / "), 40)))
	}
	return strings.Join(b, ", ")
}

func Fold(s string) string {
	r := strings.NewReplacer("á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e",
		"í", "i", "ì", "i", "î", "i", "ï", "i", "ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
		"ú", "u", "ù", "u", "û", "u", "ü", "u", "ç", "c", "ñ", "n")
	return strings.Join(strings.Fields(r.Replace(strings.ToLower(s))), " ")
}

func near(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	limit := 2
	if len(b) <= 5 {
		limit = 1
	}
	return lev(a, b) <= limit
}

func lev(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

func Tap(c adb.Client, x, y int) error {
	_, err := c.Shell(10*time.Second, fmt.Sprintf("input tap %d %d", x, y))
	return err
}

// adb's `input text` cannot type outside ASCII, and select-all does nothing in a Flutter field:
// clearing is End then one Delete per character, in one input call.
func Type(c adb.Client, androidCLI, text string, clear int, enter bool) error {
	var script []string
	if clear > 0 {
		keys := strings.TrimSpace(strings.Repeat("67 ", min(clear, 300)))
		script = append(script, "input keyevent KEYCODE_MOVE_END", "input keyevent "+keys)
	}
	if isASCII(text) {
		if text != "" {
			esc := strings.ReplaceAll(text, " ", "%s")
			script = append(script, "input text "+adb.Quote(esc))
		}
		if enter {
			script = append(script, "input keyevent KEYCODE_ENTER")
		}
		_, err := c.Shell(20*time.Second, strings.Join(script, "; "))
		return err
	}
	if len(script) > 0 {
		if _, err := c.Shell(20*time.Second, strings.Join(script, "; ")); err != nil {
			return err
		}
	}
	if androidCLI == "" {
		return fmt.Errorf("adb's input cannot type %q (not ASCII) and the Android CLI is not installed", text)
	}
	args := []string{"input", "text", "--device=" + c.Serial, text, "focused=true,clz=EditText", "--idle-interval=0"}
	if enter {
		args = append(args[:2], append([]string{"--submit"}, args[2:]...)...)
	}
	out, err := runCLI(c, androidCLI, args...)
	if err != nil || strings.Contains(string(out), `"status":"`) && !strings.Contains(string(out), `"status":"SUCCESS"`) && !strings.Contains(string(out), `"status":"OK"`) {
		return fmt.Errorf("android input text: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

var keyNames = map[string]string{"back": "BACK", "home": "HOME", "enter": "ENTER", "tab": "TAB", "del": "DEL", "delete": "FORWARD_DEL",
	"menu": "MENU", "power": "POWER", "wake": "WAKEUP", "wakeup": "WAKEUP", "sleep": "SLEEP", "recents": "APP_SWITCH",
	"up": "DPAD_UP", "down": "DPAD_DOWN", "left": "DPAD_LEFT", "right": "DPAD_RIGHT", "center": "DPAD_CENTER", "esc": "ESCAPE",
	"volup": "VOLUME_UP", "voldown": "VOLUME_DOWN", "mute": "VOLUME_MUTE", "search": "SEARCH", "space": "SPACE", "end": "MOVE_END", "start": "MOVE_HOME"}

func PressKeys(c adb.Client, keys []string) error {
	var codes []string
	for _, k := range keys {
		switch {
		case keyNames[strings.ToLower(k)] != "":
			codes = append(codes, "KEYCODE_"+keyNames[strings.ToLower(k)])
		case strings.HasPrefix(strings.ToUpper(k), "KEYCODE_"):
			codes = append(codes, strings.ToUpper(k))
		default:
			if _, err := strconv.Atoi(k); err != nil {
				return fmt.Errorf("unknown key %q (names: back home enter tab del menu power wake recents up down left right esc, or KEYCODE_X)", k)
			}
			codes = append(codes, k)
		}
	}
	_, err := c.Shell(10*time.Second, "input keyevent "+strings.Join(codes, " "))
	return err
}

func Swipe(c adb.Client, dir string, x1, y1, x2, y2, ms int) error {
	cx, cy, w, h := (x1+x2)/2, (y1+y2)/2, x2-x1, y2-y1
	var a [4]int
	switch dir {
	case "up":
		a = [4]int{cx, cy + h*3/10, cx, cy - h*3/10}
	case "down":
		a = [4]int{cx, cy - h*3/10, cx, cy + h*3/10}
	case "left":
		a = [4]int{cx + w*3/10, cy, cx - w*3/10, cy}
	case "right":
		a = [4]int{cx - w*3/10, cy, cx + w*3/10, cy}
	default:
		return fmt.Errorf("direction is up, down, left or right")
	}
	_, err := c.Shell(10*time.Second, fmt.Sprintf("input swipe %d %d %d %d %d", a[0], a[1], a[2], a[3], ms))
	return err
}

type Shot struct {
	Path          string
	Width, Height int
	SrcW, SrcH    int
	Bytes         int
	Took          time.Duration
}

func Capture(c adb.Client, dir, name string, width, quality int, full bool, crop *image.Rectangle) (*Shot, error) {
	start := time.Now()
	raw, err := c.ExecOut(20*time.Second, "screencap -p")
	if err != nil {
		return nil, err
	}
	os.MkdirAll(dir, 0o755)
	if name == "" {
		name = time.Now().Format("150405")
	}
	if full && crop == nil {
		p := filepath.Join(dir, name+".png")
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			return nil, err
		}
		cfg, _ := png.DecodeConfig(bytes.NewReader(raw))
		return &Shot{Path: p, Width: cfg.Width, Height: cfg.Height, SrcW: cfg.Width, SrcH: cfg.Height, Bytes: len(raw), Took: time.Since(start)}, nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("screencap gave no PNG (%d bytes): %w", len(raw), err)
	}
	src := img.Bounds()
	if crop != nil {
		r := crop.Intersect(src)
		if r.Empty() {
			return nil, fmt.Errorf("the crop is outside the screen")
		}
		img = subImage(img, r)
	}
	b := img.Bounds()
	short := min(b.Dx(), b.Dy())
	if !full && width > 0 && short > width {
		f := float64(width) / float64(short)
		img = Downscale(img, int(float64(b.Dx())*f+0.5), int(float64(b.Dy())*f+0.5))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, name+".jpg")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		return nil, err
	}
	nb := img.Bounds()
	return &Shot{Path: p, Width: nb.Dx(), Height: nb.Dy(), SrcW: src.Dx(), SrcH: src.Dy(), Bytes: buf.Len(), Took: time.Since(start)}, nil
}

func subImage(img image.Image, r image.Rectangle) image.Image {
	if s, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return s.SubImage(r)
	}
	return img
}

func Downscale(src image.Image, w, h int) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sw, sh := b.Dx(), b.Dy()
	nrgba, isN := src.(*image.NRGBA)
	rgba, isR := src.(*image.RGBA)
	for y := 0; y < h; y++ {
		y0, y1 := y*sh/h, max((y+1)*sh/h, y*sh/h+1)
		for x := 0; x < w; x++ {
			x0, x1 := x*sw/w, max((x+1)*sw/w, x*sw/w+1)
			var r, g, bl, n uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					switch {
					case isN:
						i := nrgba.PixOffset(b.Min.X+sx, b.Min.Y+sy)
						r += uint32(nrgba.Pix[i])
						g += uint32(nrgba.Pix[i+1])
						bl += uint32(nrgba.Pix[i+2])
					case isR:
						i := rgba.PixOffset(b.Min.X+sx, b.Min.Y+sy)
						r += uint32(rgba.Pix[i])
						g += uint32(rgba.Pix[i+1])
						bl += uint32(rgba.Pix[i+2])
					default:
						cr, cg, cb, _ := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
						r += cr >> 8
						g += cg >> 8
						bl += cb >> 8
					}
					n++
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return dst
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > 126 || r < 32 {
			return false
		}
	}
	return true
}
