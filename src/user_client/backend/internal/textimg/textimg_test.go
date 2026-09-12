package textimg

import (
	"os"
	"path/filepath"
	"testing"
)

const msyh = `C:\Windows\Fonts\msyh.ttc`

func skipIfNoFont(t *testing.T) {
	if _, err := os.Stat(msyh); err != nil {
		t.Skip("msyh.ttc 不存在")
	}
}

func TestExtractTTCAndRender(t *testing.T) {
	skipIfNoFont(t)
	data, err := os.ReadFile(msyh)
	if err != nil {
		t.Fatal(err)
	}
	ttf, err := ExtractTTF(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ttf) == 0 || len(ttf) >= len(data) {
		t.Fatalf("extracted size %d (src %d)", len(ttf), len(data))
	}
	out := filepath.Join(t.TempDir(), "t.png")
	w, h, err := Render("[爆] 高能名场面", 22, ParseColor("0xFFAAFF"), msyh, out, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if w <= 12 || h <= 12 {
		t.Fatalf("render size %dx%d too small", w, h)
	}
	st, err := os.Stat(out)
	if err != nil || st.Size() == 0 {
		t.Fatal("png not written")
	}
	t.Logf("rendered %dx%d", w, h)
}

func TestRenderMixed(t *testing.T) {
	skipIfNoFont(t)
	out := filepath.Join(t.TempDir(), "m.png")
	if _, _, err := Render("N刷123 abc[]", 20, ParseColor("white"), msyh, out, true, 1.5); err != nil {
		t.Fatal(err)
	}
}

func TestRenderBadFontFallsBack(t *testing.T) {
	out := filepath.Join(t.TempDir(), "x.png")
	if _, _, err := Render("abc", 20, ParseColor("white"), `C:\no\such\font.ttf`, out, false, 0); err == nil {
		t.Fatal("missing font should error (compose 层据此回退)")
	}
}

func TestParseColor(t *testing.T) {
	c := ParseColor("0x00FF00")
	if c.R != 0 || c.G != 255 || c.B != 0 || c.A != 255 {
		t.Fatalf("got %+v", c)
	}
	c = ParseColor("white")
	if c.R != 255 || c.G != 255 || c.B != 255 {
		t.Fatalf("white got %+v", c)
	}
	c = ParseColor("#FFCCAA")
	if c.R != 0xFF || c.G != 0xCC || c.B != 0xAA {
		t.Fatalf("#hex got %+v", c)
	}
	c = ParseColor("garbage")
	if c.R != 255 {
		t.Fatal("unknown color should default to white")
	}
}
