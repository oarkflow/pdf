package font

import "testing"

func TestShapeDevanagariUsesOpenTypeFeatures(t *testing.T) {
	f, err := LoadTrueTypeFile("../examples/html_invoice/devanagari/Lohit-Devanagari.ttf")
	if err != nil {
		t.Skip(err)
	}
	// Conjunct क्ष (ka+virama+ssa) must form fewer glyphs than code points (GSUB).
	g, ok := f.ShapeText("क्ष")
	if !ok {
		t.Fatal("shaping unavailable")
	}
	if len(g) >= 3 {
		t.Errorf("क्ष produced %d glyphs; conjunct ligature (GSUB) not applied", len(g))
	}
	// Short-i matra ि is stored after the consonant but drawn before it.
	g, ok = f.ShapeText("कि")
	if !ok || len(g) < 2 {
		t.Fatalf("कि shaping: ok=%v glyphs=%d", ok, len(g))
	}
	if g[0].GlyphID == f.GlyphIndex('क') {
		t.Errorf("ि matra not reordered before the consonant")
	}
}
