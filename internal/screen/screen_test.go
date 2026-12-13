package screen

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

const layout = `Installing layout instrumentation server...
[{"window-title":"","type":"SYSTEM","layer":1,"bounds":"[0,0][540,128]","content":[
  {"class":"android.widget.TextView","resource-id":"com.android.systemui:id/clock","text":"12:55","bounds":"[50,52][121,76]"}]},
 {"window-title":"Keyboard","type":"INPUT_METHOD","bounds":"[0,751][540,1200]","content":[
  {"class":"android.widget.TextView","text":"q","bounds":"[0,800][40,840]"}]},
 {"window-title":"Shop","type":"APPLICATION","active":true,"bounds":"[0,0][540,1200]","content":[
  {"class":"android.view.View","content-desc":"Entrar na loja","bounds":"[20,500][520,540]"},
  {"class":"android.view.View","content-desc":"E-mail","bounds":"[20,640][520,680]"},
  {"class":"android.widget.EditText","bounds":"[20,700][520,750]"},
  {"class":"android.view.View","content-desc":"Não tenho conta\nBotão","bounds":"[20,900][520,950]"},
  {"class":"android.widget.Button","text":"Entrar","bounds":"[20,960][520,1010]"},
  {"class":"android.widget.Button","text":"Entrar com Google","bounds":"[20,1020][520,1070]"},
  {"class":"android.view.View","resource-id":"shop:id/spacer","bounds":"[0,0][540,1200]"},
  {"class":"android.view.View","text":"hidden","hidden":true,"bounds":"[0,0][10,10]"}]}]`

func read(t *testing.T) []Element {
	t.Helper()
	els, w, h, err := ParseLayoutJSON([]byte(layout))
	if err != nil {
		t.Fatal(err)
	}
	if w != 540 || h != 1200 {
		t.Fatalf("size %dx%d", w, h)
	}
	ShowBars = false
	return filter(els)
}

func TestLayoutFiltersBarsKeyboardAndContainers(t *testing.T) {
	els := read(t)
	var labels []string
	for _, e := range els {
		labels = append(labels, e.Kind()+":"+e.Label())
	}
	got := strings.Join(labels, ",")
	want := "text:Entrar na loja,text:E-mail,field:,text:Não tenho conta\nBotão,btn:Entrar,btn:Entrar com Google"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if !KeyboardOpen() {
		t.Error("keyboard window not noticed")
	}
}

func TestMatch(t *testing.T) {
	els := read(t)
	cases := []struct{ q, want, note string }{
		{"Entrar", "Entrar", ""},
		{"entrar com google", "Entrar com Google", ""},
		{"nao tenho conta", "Não tenho conta\nBotão", ""},
		{"Entar", "Entrar", "used"},
		{"#2", "E-mail", ""},
		{"Google", "Entrar com Google", ""},
	}
	for _, c := range cases {
		e, note, err := Match(els, c.q, 0)
		if err != nil || e.Label() != c.want || c.note != "" && !strings.Contains(note, c.note) {
			t.Errorf("%q: got %v %q %v", c.q, e, note, err)
		}
	}
	if _, _, err := Match(els, "Cadastrar", 0); err == nil || !strings.Contains(err.Error(), `#5 "Entrar"`) {
		t.Errorf("a miss lists what is on screen: %v", err)
	}
	if e, _, err := Match(els, "Entr", 2); err != nil || e.Label() != "Entrar com Google" {
		t.Errorf("--nth 2 among the buttons that start with it: %v %v", e, err)
	}
	if e, _, _ := Match(els, "120,300", 0); e.CX() != 120 || e.CY() != 300 {
		t.Errorf("coordinates: %v", e)
	}
}

func TestFieldBelowLabel(t *testing.T) {
	els := read(t)
	label, _, _ := Match(els, "E-mail", 0)
	f := FieldBelow(els, *label)
	if f == nil || f.Kind() != "field" || f.CY() != 725 {
		t.Fatalf("field under the label: %v", f)
	}
}

func TestUIAutomatorXML(t *testing.T) {
	x := `UI hierchary dumped to: /dev/tty<?xml version='1.0' encoding='UTF-8' standalone='yes' ?><hierarchy rotation="0"><node class="android.widget.FrameLayout" bounds="[0,0][540,1200]"><node text="Salvar" class="android.widget.Button" clickable="true" bounds="[10,10][110,60]" /><node text="" class="android.widget.EditText" focused="true" bounds="[10,80][500,130]" /></node></hierarchy>`
	els, err := ParseUIAutomator(x)
	if err != nil {
		t.Fatal(err)
	}
	els = filter(els)
	if len(els) != 2 || els[0].Label() != "Salvar" || !els[1].Focused || els[1].Kind() != "field" {
		t.Fatalf("%+v", els)
	}
}

func TestDownscaleAverages(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for x := 0; x < 4; x++ {
		for y := 0; y < 2; y++ {
			v := uint8(0)
			if x%2 == 1 {
				v = 200
			}
			src.Set(x, y, color.NRGBA{v, v, v, 255})
		}
	}
	d := Downscale(src, 2, 1).(*image.RGBA)
	if r := d.RGBAAt(0, 0).R; r != 100 {
		t.Fatalf("box average %d, want 100", r)
	}
}

func TestLayoutInteractions(t *testing.T) {
	js := `[{"window-title":"","package":"com.example.shop","type":"APPLICATION","bounds":"[0,0][540,1200]","active":true,"content":[
{"class":"android.widget.EditText","interactions":["CLICKABLE","FOCUSABLE","EDITABLE"],"bounds":"[24,228][516,312]"},
{"class":"android.widget.EditText","interactions":["PASSWORD","CLICKABLE","FOCUSABLE","EDITABLE"],"bounds":"[24,312][516,396]"},
{"class":"android.view.View","content-desc":"Entrar","interactions":["CLICKABLE"],"bounds":"[24,400][516,460]"}]}]`
	els, _, _, err := ParseLayoutJSON([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	els = filter(els)
	if len(els) != 3 {
		t.Fatalf("want 3 elements, got %d", len(els))
	}
	if !els[0].Editable || els[0].Password || !els[1].Password || !els[2].Clickable || els[2].Kind() != "btn" {
		t.Errorf("flags not read: %+v", els)
	}
	els[0].Hint = "E-mail"
	if e, _, err := Match(els, "e-mail", 0); err != nil || e.N != 1 {
		t.Errorf("hint not matched: %v %v", e, err)
	}
}
