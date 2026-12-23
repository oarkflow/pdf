package font

import "testing"

func TestSubsetWithMapRoundTrip(t *testing.T) {
	f, err := LoadTrueTypeFile("../examples/html_invoice/devanagari/Lohit-Devanagari.ttf")
	if err != nil {
		t.Skip(err)
	}
	gids := []uint16{f.GlyphIndex('क'), f.GlyphIndex('A'), f.GlyphIndex('ि')}
	data, m, err := SubsetWithMap(f.RawData(), gids)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > len(f.RawData())/10 {
		t.Errorf("subset is %d bytes of %d: too large", len(data), len(f.RawData()))
	}
	sub, err := LoadTrueType(data)
	if err != nil {
		t.Fatalf("subset does not parse: %v", err)
	}
	for _, g := range gids {
		ng, ok := m[g]
		if !ok {
			t.Fatalf("gid %d missing from map", g)
		}
		if got, want := sub.GlyphAdvance(ng), f.GlyphAdvance(g); got != want {
			t.Errorf("gid %d->%d advance %d, want %d", g, ng, got, want)
		}
	}
}
