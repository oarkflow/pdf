package pdf_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oarkflow/pdf"
	pdffont "github.com/oarkflow/pdf/font"
	"github.com/oarkflow/pdf/html"
)

const lohitPath = "examples/html_invoice/devanagari/Lohit-Devanagari.ttf"

func TestEmbeddedFontIsSubset(t *testing.T) {
	face, err := pdffont.LoadTrueTypeFile(lohitPath)
	if err != nil {
		t.Skipf("font unavailable: %v", err)
	}
	out := filepath.Join(t.TempDir(), "o.pdf")
	err = pdf.FromHTML(`<html><body><p>नमस्ते संसार Hello</p></body></html>`, out, html.Options{
		DefaultFontFamily: "Lohit",
		FontFaces:         map[string]pdffont.Face{"Lohit": face},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	full := len(face.RawData())
	if len(data) > full/3 {
		t.Errorf("pdf is %d bytes for a %d byte font: font not subset", len(data), full)
	}
	if !bytes.Contains(data, []byte("+")) {
		t.Errorf("no subset tag in BaseFont")
	}
	txt, err := pdf.ToText(out)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("extracted: %q", txt)
	for _, want := range []string{"Hello", "नमस्ते", "संसार"} {
		if !strings.Contains(txt, want) {
			t.Errorf("extracted text %q missing %q", txt, want)
		}
	}
}

func TestCFFOpenTypeEmbeds(t *testing.T) {
	face, err := pdffont.LoadTrueTypeFile("font/testdata/CFFTest.otf")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "cff.pdf")
	err = pdf.FromHTML(`<html><body><p style="font-family:CFF">000</p></body></html>`, out, html.Options{
		DefaultFontFamily: "CFF",
		FontFaces:         map[string]pdffont.Face{"CFF": face},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	for _, want := range []string{"/FontFile3", "/OpenType", "/CIDFontType0"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("pdf missing %s", want)
		}
	}
	if bytes.Contains(data, []byte("/FontFile2")) || bytes.Contains(data, []byte("/CIDToGIDMap")) {
		t.Errorf("CFF font must not use FontFile2/CIDToGIDMap")
	}
}
