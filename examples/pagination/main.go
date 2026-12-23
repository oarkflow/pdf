// Command pagination demonstrates content that flows across pages:
//
//   - long paragraphs that split between lines,
//   - a wrapping <div> that spans several pages,
//   - tables with repeated headers, colspan and rowspan cells that wrap text,
//   - a rowspan group that is cut at the page end and continues on the next page,
//   - a single table row taller than a whole page,
//   - Devanagari text shaped with OpenType (conjuncts, ि matra) and a subset font.
//
// Run from the repository root:
//
//	go run ./examples/pagination [outdir]
//
// It writes pagination.pdf and then verifies the result by reading it back.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/oarkflow/pdf"
	pdffont "github.com/oarkflow/pdf/font"
	"github.com/oarkflow/pdf/html"
)

const fontPath = "examples/html_invoice/devanagari/Lohit-Devanagari.ttf"

func main() {
	outDir := filepath.Join("examples", "pagination", "out")
	if len(os.Args) > 1 {
		outDir = os.Args[1]
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fatal(err)
	}
	out := filepath.Join(outDir, "pagination.pdf")

	opts := html.Options{
		DefaultFontSize: 11,
		Margins:         [4]float64{54, 54, 54, 54},
	}
	if face, err := pdffont.LoadTrueTypeFile(fontPath); err == nil {
		opts.FontFaces = map[string]pdffont.Face{"Lohit Devanagari": face}
	} else {
		fmt.Fprintf(os.Stderr, "note: %s not found, Devanagari section will use the fallback font\n", fontPath)
	}

	if err := pdf.FromHTML(buildHTML(), out, opts); err != nil {
		fatal(err)
	}
	fmt.Println("wrote", out)
	verify(out)
}

func buildHTML() string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><title>Pagination showcase</title>
<style>
 body { font-family: Helvetica; color:#222 }
 h1 { color:#1a3d7c } h2 { color:#1a3d7c; margin-top:18px }
 table { width:100%; border-collapse:collapse; margin:10px 0 }
 th { background:#1a3d7c; color:#fff }
 td, th { padding:4px }
 .card { border:1px solid #1a3d7c; padding:10px; background:#f4f7fc }
 .ne { font-family:"Lohit Devanagari"; font-size:14px }
</style></head><body>
<h1>Pagination showcase</h1>
<p>Everything below flows across pages without losing or duplicating content.</p>

<h2>1. A wrapping container with long paragraphs</h2>
<div class="card">`)
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&b, "<p><b>Paragraph %d.</b> %s</p>", i, strings.Repeat("Lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do eiusmod tempor incididunt ut labore et dolore magna aliqua. ", 9))
	}
	b.WriteString(`</div>

<h2>2. Table with repeating header</h2>
<table border="1"><thead><tr><th>#</th><th>Item</th><th>Qty</th><th>Amount</th></tr></thead><tbody>`)
	for i := 1; i <= 45; i++ {
		fmt.Fprintf(&b, "<tr><td>%d</td><td>Line item number %d</td><td>%d</td><td>%d.00</td></tr>", i, i, i%7+1, i*13)
	}
	b.WriteString(`</tbody></table>

<h2>3. Colspan and rowspan cells with wrapped text</h2>
<table border="1"><tr><th>Region</th><th>Product</th><th>Notes</th></tr>`)
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&b, `<tr><td rowspan="3">Region %d: %s</td><td>Product %dA</td><td>%s</td></tr>
<tr><td>Product %dB</td><td>Short note</td></tr>
<tr><td colspan="2">%s</td></tr>`, i, strings.Repeat("spanning text ", 6), i,
			strings.Repeat("wrapped note ", 8), i, strings.Repeat("A colspan cell that wraps over both columns. ", 4))
	}
	b.WriteString(`</table>

<h2>4. A rowspan group cut at the page end</h2>
<table border="1">`)
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&b, "<tr><td>filler %d</td><td>x</td></tr>", i)
	}
	b.WriteString(`<tr><td rowspan="9">` + strings.Repeat("This tall spanning cell continues on the next page where the group is cut. ", 70) + `</td><td>g1</td></tr>`)
	for i := 2; i <= 9; i++ {
		fmt.Fprintf(&b, "<tr><td>g%d</td></tr>", i)
	}
	b.WriteString(`</table>

<h2>5. One row taller than a page</h2>
<table border="1"><tr><td>Label</td><td>`)
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&b, "Line %d of a very tall cell.<br>", i)
	}
	b.WriteString(`</td></tr><tr><td>After</td><td>The table carries on after the tall row.</td></tr></table>

<h2>6. Devanagari</h2>
<div class="ne">`)
	for i := 0; i < 14; i++ {
		b.WriteString(`<p>नेपाल सरकार, गृह मन्त्रालय। श्रेष्ठ खत्री क्षत्रिय ज्ञान विद्यालय कार्यालय रूपन्देही बुटवल उपमहानगरपालिका मिति २०८२/०८३ पत्र संख्या।</p>`)
	}
	b.WriteString(`</div>
<p>The end.</p></body></html>`)
	return b.String()
}

// verify reads the PDF back and checks structural properties.
func verify(path string) {
	info, err := pdf.Info(path)
	if err != nil {
		fatal(err)
	}
	st, _ := os.Stat(path)
	fmt.Printf("pages: %d, size: %d bytes\n", info.Pages, st.Size())

	text, err := pdf.ToText(path)
	if err != nil {
		fatal(err)
	}
	failed := false
	check := func(ok bool, what string) {
		status := "ok  "
		if !ok {
			status = "FAIL"
			failed = true
		}
		fmt.Printf("  [%s] %s\n", status, what)
	}
	check(info.Pages >= 6, "document spans several pages")
	check(strings.Contains(text, "Paragraph 6."), "last paragraph of the wrapping container present")
	check(strings.Contains(text, "Line item number 45"), "last table row present")
	check(strings.Contains(text, "Region 8:"), "last rowspan region present")
	check(strings.Contains(text, "g9"), "rowspan group fully present")
	check(strings.Contains(text, "Line 120 of a very tall cell."), "tall row rendered to its last line")
	check(strings.Contains(text, "The table carries on after the tall row."), "table continues after the tall row")
	check(strings.Contains(text, "The end."), "document end reached")
	if strings.Contains(text, "नेपाल") {
		check(strings.Contains(text, "नेपाल सरकार"), "Devanagari clusters extracted without spurious spaces")
		check(strings.Contains(text, "क्षत्रिय") && strings.Contains(text, "ज्ञान"), "conjuncts extract correctly")
	}
	if failed {
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
