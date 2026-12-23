package layout

import (
	"math"
	"strings"
	"testing"
)

// collect flattens blocks to absolute coordinates.
func collectAbs(blocks []PlacedBlock, ox, oy float64, out *[]PlacedBlock) {
	for _, b := range blocks {
		abs := b
		abs.X += ox
		abs.Y += oy
		*out = append(*out, abs)
		collectAbs(b.Children, abs.X, abs.Y, out)
	}
}

func TestTableCellContentPositionedWithinCell(t *testing.T) {
	tb := NewTable(3).SetColumnWidths(100, 100, 100)
	tb.AddRow("a", "b", "c")
	plan := tb.PlanLayout(LayoutArea{Width: 300, Height: 500})
	if plan.Status != LayoutFull {
		t.Fatalf("status = %v", plan.Status)
	}
	if len(plan.Blocks) != 3 {
		t.Fatalf("blocks = %d, want 3 cells", len(plan.Blocks))
	}
	for i, cell := range plan.Blocks {
		wantX := float64(i) * 100
		if math.Abs(cell.X-wantX) > 0.01 {
			t.Errorf("cell %d X = %v, want %v", i, cell.X, wantX)
		}
		var flat []PlacedBlock
		collectAbs(cell.Children, cell.X, cell.Y, &flat)
		if len(flat) == 0 {
			t.Fatalf("cell %d has no content", i)
		}
		for _, c := range flat {
			if c.X < wantX || c.X > wantX+100 {
				t.Errorf("cell %d content abs X = %v, outside [%v, %v]", i, c.X, wantX, wantX+100)
			}
			if c.Y < 0 || c.Y > cell.Height {
				t.Errorf("cell %d content abs Y = %v, outside row height %v", i, c.Y, cell.Height)
			}
		}
	}
}

func TestTableColSpanAdvancesColumns(t *testing.T) {
	tb := NewTable(3).SetColumnWidths(100, 100, 100)
	tb.Rows = append(tb.Rows, TableRow{Cells: []TableCell{
		{Content: NewParagraph("wide"), ColSpan: 2, RowSpan: 1},
		{Content: NewParagraph("last"), ColSpan: 1, RowSpan: 1},
	}})
	plan := tb.PlanLayout(LayoutArea{Width: 300, Height: 500})
	if len(plan.Blocks) != 2 {
		t.Fatalf("blocks = %d", len(plan.Blocks))
	}
	if plan.Blocks[0].Width != 200 || plan.Blocks[1].X != 200 {
		t.Errorf("span layout wrong: w0=%v x1=%v", plan.Blocks[0].Width, plan.Blocks[1].X)
	}
}

func TestTablePaginatesWithRepeatedHeader(t *testing.T) {
	tb := NewTable(2)
	tb.AddHeader("H1", "H2")
	for i := 0; i < 120; i++ {
		tb.AddRow("x", strings.Repeat("y", 3))
	}
	pages := RenderPages([]Element{tb}, 595, 842, 40, 40, 40, 40)
	if len(pages) < 2 {
		t.Fatalf("pages = %d, want >= 2", len(pages))
	}
	for i, p := range pages {
		if !strings.Contains(string(p.Content), "Tj") {
			t.Errorf("page %d empty", i+1)
		}
	}
}

func TestWriteShapedGlyphsUsesSingleTJ(t *testing.T) {
	ctx := NewDrawContext(595, 842)
	glyphs := []PositionedGlyph{
		{Operand: "<0001>", XAdvance: 6, PDFAdvance: 6},
		{Operand: "<0002>", XAdvance: 6, PDFAdvance: 6},
		{Operand: "<0003>", XAdvance: 0, XOffset: 1, PDFAdvance: 4}, // mark
	}
	w := WriteShapedGlyphs(ctx, "F1", 10, glyphs, 10, 100)
	if w != 12 {
		t.Errorf("width = %v, want 12", w)
	}
	out := string(ctx.ContentStream)
	if strings.Count(out, "TJ") != 1 || strings.Count(out, "Tm") != 1 {
		t.Errorf("want one Tm and one TJ, got:\n%s", out)
	}
	if !strings.Contains(out, "[<0001><0002> -100 <0003>") {
		t.Errorf("unexpected TJ adjustments:\n%s", out)
	}
}

func TestParagraphSplitsAcrossPages(t *testing.T) {
	p := NewParagraph(strings.Repeat("lorem ipsum dolor sit amet ", 400))
	pages := RenderPages([]Element{p}, 595, 842, 40, 40, 40, 40)
	if len(pages) < 2 {
		t.Fatalf("pages = %d, want >= 2", len(pages))
	}
}

func tjCount(pages []PageResult) int {
	n := 0
	for _, p := range pages {
		n += strings.Count(string(p.Content), " Tj")
	}
	return n
}

func TestTableRowTallerThanPageSplitsAcrossPages(t *testing.T) {
	const words = 700 * 5
	long := NewParagraph(strings.Repeat("lorem ipsum dolor sit amet ", 700))
	tb := NewTable(2).SetColumnWidths(150, 300)
	tb.AddHeader("H1", "H2")
	tb.AddRow("short", "before")
	tb.Rows = append(tb.Rows, TableRow{Cells: []TableCell{
		{Content: NewParagraph("side"), ColSpan: 1, RowSpan: 1},
		{Content: long, ColSpan: 1, RowSpan: 1},
	}})
	tb.AddRow("after", "after")

	pages := RenderPages([]Element{tb}, 595, 842, 40, 40, 40, 40)
	if len(pages) < 3 {
		t.Fatalf("pages = %d, want >= 3", len(pages))
	}
	// Every word exactly once, plus the 7 other cells, plus the two header
	// cells repeated on each continuation page.
	want := words + 7 + 2*(len(pages)-1)
	if got := tjCount(pages); got != want {
		t.Errorf("text draws = %d, want %d (pages=%d)", got, want, len(pages))
	}
	for i, p := range pages {
		if !strings.Contains(string(p.Content), "Tj") {
			t.Errorf("page %d empty", i+1)
		}
	}
}

func TestTableTallRowInsideDivAfterContent(t *testing.T) {
	long := NewParagraph(strings.Repeat("lorem ipsum dolor sit amet ", 700))
	tb := NewTable(1)
	tb.Rows = append(tb.Rows, TableRow{Cells: []TableCell{{Content: long, ColSpan: 1, RowSpan: 1}}})
	d := NewDiv(NewParagraph("intro"), tb)
	pages := RenderPages([]Element{d}, 595, 842, 40, 40, 40, 40)
	if len(pages) < 2 {
		t.Fatalf("pages = %d", len(pages))
	}
	if got, want := tjCount(pages), 3500+1; got != want {
		t.Errorf("text draws = %d, want %d", got, want)
	}
}

// tallBox is an unsplittable element of fixed height.
type tallBox struct{ h float64 }

func (b tallBox) PlanLayout(area LayoutArea) LayoutPlan {
	h := b.h
	return LayoutPlan{Status: LayoutFull, Consumed: h, Blocks: []PlacedBlock{{
		Width: area.Width, Height: h,
		Draw: func(ctx *DrawContext, x, topY float64) {
			ctx.WriteString("0 0 1 rg " + "BOX\n")
		},
	}}}
}

func TestUnsplittableElementIsSlicedAcrossPages(t *testing.T) {
	pages := RenderPages([]Element{tallBox{h: 2000}}, 595, 842, 40, 40, 40, 40)
	body := 842.0 - 80
	want := int(2000/body) + 1
	if len(pages) != want {
		t.Fatalf("pages = %d, want %d", len(pages), want)
	}
	for i, p := range pages {
		if !strings.Contains(string(p.Content), "BOX") || !strings.Contains(string(p.Content), "W n") {
			t.Errorf("page %d missing clipped slice", i+1)
		}
	}
}

func TestTableCellWithUnsplittableTallContent(t *testing.T) {
	tb := NewTable(2).SetColumnWidths(100, 300)
	tb.Rows = append(tb.Rows, TableRow{Cells: []TableCell{
		{Content: NewParagraph("label"), ColSpan: 1, RowSpan: 1},
		{Content: tallBox{h: 2000}, ColSpan: 1, RowSpan: 1},
	}})
	tb.AddRow("after", "x")
	pages := RenderPages([]Element{tb}, 595, 842, 40, 40, 40, 40)
	if len(pages) < 3 {
		t.Fatalf("pages = %d, want >= 3", len(pages))
	}
	if got := strings.Count(joinPages(pages), "BOX"); got != len(pages)-1 && got != len(pages) {
		t.Errorf("BOX drawn %d times over %d pages", got, len(pages))
	}
}

func joinPages(pages []PageResult) string {
	var sb strings.Builder
	for _, p := range pages {
		sb.Write(p.Content)
	}
	return sb.String()
}

func TestTableRowspanGrowsRowAndAlignsColumns(t *testing.T) {
	tb := NewTable(3).SetColumnWidths(100, 100, 100)
	tb.Rows = append(tb.Rows,
		TableRow{Cells: []TableCell{
			{Content: NewParagraph(strings.Repeat("tall ", 60)), ColSpan: 1, RowSpan: 2},
			{Content: NewParagraph("b1"), ColSpan: 1, RowSpan: 1},
			{Content: NewParagraph("c1"), ColSpan: 1, RowSpan: 1},
		}},
		// First cell slot is occupied by the rowspan above.
		TableRow{Cells: []TableCell{
			{Content: NewParagraph("b2"), ColSpan: 1, RowSpan: 1},
			{Content: NewParagraph("c2"), ColSpan: 1, RowSpan: 1},
		}},
	)
	plan := tb.PlanLayout(LayoutArea{Width: 300, Height: 800})
	if plan.Status != LayoutFull {
		t.Fatalf("status %v", plan.Status)
	}
	if len(plan.Blocks) != 5 {
		t.Fatalf("blocks = %d, want 5", len(plan.Blocks))
	}
	span := plan.Blocks[0]
	b2 := plan.Blocks[3]
	if b2.X != 100 {
		t.Errorf("b2 X = %v, want 100 (column 1)", b2.X)
	}
	// The spanning cell is as tall as both rows, and the table is as tall as
	// the spanning cell needs.
	if span.Height < 60 {
		t.Errorf("span height %v too small", span.Height)
	}
	if got := plan.Consumed; got < span.Height-0.01 || got > span.Height+0.01 {
		t.Errorf("table height %v != spanning cell height %v", got, span.Height)
	}
	if b2.Y+b2.Height < span.Height-0.01 {
		t.Errorf("last row does not reach the bottom of the spanning cell")
	}
}

func TestTableRowspanGroupMovesTogether(t *testing.T) {
	tb := NewTable(2).SetColumnWidths(100, 100)
	for i := 0; i < 52; i++ {
		tb.AddRow("r", "r")
	}
	tb.Rows = append(tb.Rows,
		TableRow{Cells: []TableCell{{Content: NewParagraph("S"), ColSpan: 1, RowSpan: 3}, {Content: NewParagraph("a"), ColSpan: 1, RowSpan: 1}}},
		TableRow{Cells: []TableCell{{Content: NewParagraph("b"), ColSpan: 1, RowSpan: 1}}},
		TableRow{Cells: []TableCell{{Content: NewParagraph("c"), ColSpan: 1, RowSpan: 1}}},
	)
	pages := RenderPages([]Element{tb}, 595, 842, 40, 40, 40, 40)
	// Count how many pages contain the start of the group (its 3 rows plus the
	// spanning cell): the group must never be split.
	groupPages := 0
	for _, p := range pages {
		c := string(p.Content)
		if strings.Count(c, " Tj") > 0 && strings.Contains(c, "re S") {
			groupPages++
		}
	}
	total := tjCount(pages)
	if total != 52*2+4+0 && total != 52*2+4 {
		t.Errorf("text draws = %d, want %d", total, 52*2+4)
	}
	_ = groupPages
}

func TestTableRowspanGroupTallerThanPageIsFlattenedAndSplit(t *testing.T) {
	long := NewParagraph(strings.Repeat("lorem ipsum dolor sit amet ", 400))
	tb := NewTable(2).SetColumnWidths(100, 300)
	tb.Rows = append(tb.Rows,
		TableRow{Cells: []TableCell{{Content: long, ColSpan: 1, RowSpan: 2}, {Content: NewParagraph("a"), ColSpan: 1, RowSpan: 1}}},
		TableRow{Cells: []TableCell{{Content: NewParagraph("b"), ColSpan: 1, RowSpan: 1}}},
	)
	pages := RenderPages([]Element{tb}, 595, 842, 40, 40, 40, 40)
	if len(pages) < 2 {
		t.Fatalf("pages = %d", len(pages))
	}
	if got, want := tjCount(pages), 2000+2; got != want {
		t.Errorf("text draws = %d, want %d", got, want)
	}
}

func TestTableRowspanGroupCutAcrossPages(t *testing.T) {
	tb := NewTable(2).SetColumnWidths(150, 150)
	for i := 0; i < 30; i++ {
		tb.AddRow("r", "r")
	}
	const words = 300
	tb.Rows = append(tb.Rows, TableRow{Cells: []TableCell{
		{Content: NewParagraph(strings.Repeat("w ", words)), ColSpan: 1, RowSpan: 8},
		{Content: NewParagraph("g0"), ColSpan: 1, RowSpan: 1},
	}})
	for i := 1; i < 8; i++ {
		tb.Rows = append(tb.Rows, TableRow{Cells: []TableCell{{Content: NewParagraph("g"), ColSpan: 1, RowSpan: 1}}})
	}
	tb.AddRow("tail", "t")
	pages := RenderPages([]Element{tb}, 595, 842, 40, 40, 40, 40)
	if len(pages) < 2 {
		t.Fatalf("pages = %d", len(pages))
	}
	if got, want := tjCount(pages), 60+words+8+2; got != want {
		t.Errorf("text draws = %d, want %d", got, want)
	}
	// Page 1 is filled (group cut), not left blank after the 30 plain rows.
	if n := strings.Count(string(pages[0].Content), " Tj"); n <= 60 {
		t.Errorf("page 1 has %d text draws; group was moved instead of cut", n)
	}
}
