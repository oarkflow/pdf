package html

import (
	"fmt"
	"strings"
	"testing"

	"github.com/oarkflow/pdf/layout"
)

func renderHTMLPages(t *testing.T, src string) []layout.PageResult {
	t.Helper()
	res, err := Convert(src, Options{})
	if err != nil {
		t.Fatal(err)
	}
	m := res.Config.Margins
	return layout.RenderPages(res.Elements, res.Config.Width, res.Config.Height, m[0], m[1], m[2], m[3])
}

func TestPaginate_WrappingDivFlowsToNextPages(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<html><body><div class="wrap" style="padding:10px;border:1px solid #000">`)
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, "<p>Paragraph %d lorem ipsum dolor sit amet consectetur adipiscing elit sed do eiusmod tempor incididunt ut labore et dolore magna aliqua.</p>", i)
	}
	b.WriteString(`</div></body></html>`)
	pages := renderHTMLPages(t, b.String())
	if len(pages) < 2 {
		t.Fatalf("got %d pages, want >= 2", len(pages))
	}
	if n := countTj(pages); n < 80 {
		t.Errorf("only %d text draws, want >= 80 (content dropped)", n)
	}
}

func TestPaginate_LongSingleParagraphSplits(t *testing.T) {
	words := strings.Repeat("word ", 3000)
	pages := renderHTMLPages(t, `<html><body><p>`+words+`END</p></body></html>`)
	if len(pages) < 2 {
		t.Fatalf("got %d pages, want >= 2", len(pages))
	}
	// 3000 words * ~5 chars at 12pt wraps to roughly 100+ lines.
	if n := countTj(pages); n < 100 {
		t.Errorf("only %d text draws, content dropped", n)
	}
	checkNoEmptyPages(t, pages)
}

func TestPaginate_LongWrappedParagraphInDiv(t *testing.T) {
	words := strings.Repeat("word ", 3000)
	pages := renderHTMLPages(t, `<html><body><div><p>`+words+`END</p></div></body></html>`)
	if len(pages) < 2 {
		t.Fatalf("got %d pages, want >= 2", len(pages))
	}
	// 3000 words * ~5 chars at 12pt wraps to roughly 100+ lines.
	if n := countTj(pages); n < 100 {
		t.Errorf("only %d text draws, content dropped", n)
	}
	checkNoEmptyPages(t, pages)
}

func TestPaginate_LongTable(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<html><body><div><table border="1"><thead><tr><th>A</th><th>B</th></tr></thead><tbody>`)
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&b, "<tr><td>row%d</td><td>val%d</td></tr>", i, i)
	}
	b.WriteString(`</tbody></table></div></body></html>`)
	pages := renderHTMLPages(t, b.String())
	if len(pages) < 2 {
		t.Fatalf("got %d pages, want >= 2", len(pages))
	}
	if n := countTj(pages); n < 300 {
		t.Errorf("only %d text draws, want >= 300 (rows dropped)", n)
	}
	checkNoEmptyPages(t, pages)
}

func countTj(pages []layout.PageResult) int {
	n := 0
	for _, p := range pages {
		n += strings.Count(string(p.Content), " Tj\n")
	}
	return n
}

func checkNoEmptyPages(t *testing.T, pages []layout.PageResult) {
	t.Helper()
	for i, p := range pages {
		if !strings.Contains(string(p.Content), " Tj") {
			t.Errorf("page %d has no text", i+1)
		}
	}
}

func tallRowHTML() string {
	return `<html><body><div><p>intro</p><table><tr><td>side</td><td>` +
		strings.Repeat("lorem ipsum dolor sit amet ", 900) +
		`</td></tr><tr><td>after</td><td>x</td></tr></table></div></body></html>`
}

func TestPaginate_TableRowTallerThanPage(t *testing.T) {
	src := tallRowHTML()
	// Reference: the same document on one enormous page.
	res, err := Convert(src, Options{PageSize: [2]float64{595.28, 100000}})
	if err != nil {
		t.Fatal(err)
	}
	m := res.Config.Margins
	ref := layout.RenderPages(res.Elements, res.Config.Width, res.Config.Height, m[0], m[1], m[2], m[3])
	if len(ref) != 1 {
		t.Fatalf("reference pages = %d", len(ref))
	}
	want := countTj(ref)

	pages := renderHTMLPages(t, src)
	if len(pages) < 3 {
		t.Fatalf("pages = %d, want >= 3", len(pages))
	}
	if got := countTj(pages); got != want {
		t.Errorf("text draws = %d, want %d (lost or duplicated lines)", got, want)
	}
	checkNoEmptyPages(t, pages)
}

func spanHTML(rows int) string {
	var b strings.Builder
	b.WriteString(`<html><body><table border="1"><tr><th>A</th><th>B</th><th>C</th></tr>`)
	for i := 0; i < rows; i++ {
		// rowspan cell with wrapped text covering two rows, then a colspan row.
		fmt.Fprintf(&b, `<tr><td rowspan="2">%s</td><td>b%d</td><td>c%d</td></tr><tr><td colspan="2">%s</td></tr>`,
			strings.Repeat("spanning wrapped text ", 12), i, i, strings.Repeat("colspan wrapped text ", 10))
	}
	b.WriteString(`</table></body></html>`)
	return b.String()
}

func tjOnOnePage(t *testing.T, src string) int {
	t.Helper()
	res, err := Convert(src, Options{PageSize: [2]float64{595.28, 200000}})
	if err != nil {
		t.Fatal(err)
	}
	m := res.Config.Margins
	ref := layout.RenderPages(res.Elements, res.Config.Width, res.Config.Height, m[0], m[1], m[2], m[3])
	if len(ref) != 1 {
		t.Fatalf("reference pages = %d", len(ref))
	}
	return countTj(ref)
}

func TestTable_RowspanColspanWrapAndPaginate(t *testing.T) {
	src := spanHTML(40)
	want := tjOnOnePage(t, src)
	pages := renderHTMLPages(t, src)
	if len(pages) < 2 {
		t.Fatalf("pages = %d, want >= 2", len(pages))
	}
	// Header row repeats on each continuation page: 3 cells each.
	if got, wantTotal := countTj(pages), want+3*(len(pages)-1); got != wantTotal {
		t.Errorf("text draws = %d, want %d: content lost or duplicated", got, wantTotal)
	}
	checkNoEmptyPages(t, pages)
}

func TestTable_RowspanAlignsColumnsAndGrowsRows(t *testing.T) {
	src := `<html><body><table><tr><td rowspan="2">` + strings.Repeat("tall ", 80) +
		`</td><td>b1</td></tr><tr><td>b2</td></tr></table></body></html>`
	res, err := Convert(src, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var tbl *TableElement
	var find func(el layout.Element)
	find = func(el layout.Element) {
		switch v := el.(type) {
		case *TableElement:
			tbl = v
		case *DivElement:
			for _, c := range v.Children {
				find(c)
			}
		}
	}
	for _, el := range res.Elements {
		find(el)
	}
	if tbl == nil {
		t.Fatal("no table element")
	}
	plan := tbl.PlanLayout(layout.LayoutArea{Width: 451, Height: 700})
	if plan.Status != layout.LayoutFull {
		t.Fatalf("status = %v", plan.Status)
	}
	// Table height must cover the tall spanning cell (80 words wrapped in a
	// narrow column) rather than just the two short rows.
	if plan.Consumed < 60 {
		t.Errorf("table height %.1f does not grow with the rowspan cell", plan.Consumed)
	}
	// 2 rows + 1 span overlay.
	if len(plan.Blocks) != 3 {
		t.Errorf("blocks = %d, want 3", len(plan.Blocks))
	}
}

func TestTable_HardLineBreaksSurviveSplit(t *testing.T) {
	var cell strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&cell, "line%d<br>", i)
	}
	src := `<html><body><table><tr><td>` + cell.String() + `</td></tr></table></body></html>`
	want := tjOnOnePage(t, src)
	pages := renderHTMLPages(t, src)
	if len(pages) < 2 {
		t.Fatalf("pages = %d", len(pages))
	}
	if got := countTj(pages); got != want {
		t.Errorf("text draws = %d, want %d (line breaks lost across the split)", got, want)
	}
}

func TestTable_ColumnsStayAlignedAcrossPages(t *testing.T) {
	// Early rows are narrow; a much wider cell appears only on a later page.
	rows := make([]TableRow, 0, 130)
	for i := 0; i < 120; i++ {
		rows = append(rows, TableRow{Cells: []TableCell{{Runs: []layout.TextRun{{Text: "a", FontSize: 10}}}, {Runs: []layout.TextRun{{Text: "b", FontSize: 10}}}}})
	}
	rows = append(rows, TableRow{Cells: []TableCell{{Runs: []layout.TextRun{{Text: strings.Repeat("wide ", 40), FontSize: 10}}}, {Runs: []layout.TextRun{{Text: "z", FontSize: 10}}}}})
	tbl := &TableElement{Rows: rows}
	first := tbl.PlanLayout(layout.LayoutArea{Width: 451, Height: 600})
	if first.Status != layout.LayoutPartial {
		t.Fatalf("status = %v", first.Status)
	}
	next, ok := first.Overflow.(*TableElement)
	if !ok || len(next.colWidths) != 2 {
		t.Fatalf("continuation does not carry column widths: %#v", first.Overflow)
	}
	second := next.PlanLayout(layout.LayoutArea{Width: 451, Height: 600})
	cont, ok := second.Overflow.(*TableElement)
	if !ok {
		t.Fatalf("expected a third page")
	}
	for i := range next.colWidths {
		if cont.colWidths[i] != next.colWidths[i] {
			t.Errorf("column %d width changed between pages", i)
		}
	}
}

func TestTable_RowspanGroupCutAcrossPages(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<html><body><table>`)
	for i := 0; i < 20; i++ {
		b.WriteString(`<tr><td>x</td><td>y</td></tr>`)
	}
	b.WriteString(`<tr><td rowspan="10">` + strings.Repeat("spanning text that wraps ", 60) + `</td><td>g0</td></tr>`)
	for i := 1; i < 10; i++ {
		fmt.Fprintf(&b, `<tr><td>g%d</td></tr>`, i)
	}
	b.WriteString(`<tr><td>tail</td><td>t</td></tr></table></body></html>`)
	src := b.String()

	want := tjOnOnePage(t, src)
	pages := renderHTMLPages(t, src)
	if len(pages) < 2 {
		t.Fatalf("pages = %d", len(pages))
	}
	if got := countTj(pages); got != want {
		t.Errorf("text draws = %d, want %d (spanning cell lost or duplicated text)", got, want)
	}
	// The group is cut instead of moved wholesale: page 1 must be full, i.e.
	// it holds more than the 20 plain rows' worth of text draws (40).
	if n := strings.Count(string(pages[0].Content), " Tj"); n <= 40 {
		t.Errorf("page 1 has only %d text draws: group was moved instead of cut", n)
	}
}

func TestHeadingKeptWithFollowingContent(t *testing.T) {
	res, err := Convert(`<html><body><h2>Title</h2><table><tr><td>row</td></tr></table></body></html>`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Elements) != 1 {
		t.Fatalf("elements = %d, want heading+table grouped", len(res.Elements))
	}
	el := res.Elements[0]
	full := el.PlanLayout(layout.LayoutArea{Width: 450, Height: 600})
	if full.Status != layout.LayoutFull {
		t.Fatalf("status = %v", full.Status)
	}
	kw, ok := el.(*keepWithNextElement)
	if !ok {
		t.Fatalf("element is %T, want *keepWithNextElement", el)
	}
	hh := kw.Head.PlanLayout(layout.LayoutArea{Width: 450, Height: 600}).Consumed
	// Room for the heading but not for any of the table: both must move on.
	tight := el.PlanLayout(layout.LayoutArea{Width: 450, Height: hh + 2})
	if tight.Status != layout.LayoutNothing {
		t.Errorf("status = %v, want LayoutNothing (heading must not be stranded)", tight.Status)
	}
	// On an empty page that is still too small the heading is placed anyway.
	forced := el.PlanLayout(layout.LayoutArea{Width: 450, Height: hh + 2, Force: true})
	if forced.Status == layout.LayoutNothing {
		t.Errorf("forced plan placed nothing")
	}
}
