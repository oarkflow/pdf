package layout

import (
	"fmt"
	"sort"
)

// Table is a table layout element.
type Table struct {
	Columns     int
	Rows        []TableRow
	ColWidths   []float64 // explicit column widths (0 = auto)
	HeaderRows  int       // number of rows to repeat on each page
	Box         BoxModel
	CellPadding float64
	BorderWidth float64
	BorderColor [3]float64
	HeaderBg    *[3]float64
	StripedBg   *[3]float64
}

// TableRow is a row in a table.
type TableRow struct {
	Cells []TableCell
}

// TableCell is a cell in a table row.
type TableCell struct {
	Content Element
	ColSpan int
	RowSpan int
	Align   Alignment
	VAlign  VAlignment
	Bg      *[3]float64
}

// VAlignment is vertical alignment.
type VAlignment int

const (
	VAlignTop VAlignment = iota
	VAlignMiddle
	VAlignBottom
)

// NewTable creates a new table with the given number of columns.
func NewTable(columns int) *Table {
	return &Table{
		Columns:     columns,
		CellPadding: 4,
		BorderWidth: 0.5,
		BorderColor: [3]float64{0, 0, 0},
	}
}

// AddHeader adds a header row with string cells.
func (t *Table) AddHeader(cells ...string) *Table {
	row := TableRow{}
	for _, text := range cells {
		row.Cells = append(row.Cells, TableCell{
			Content: NewParagraph(text),
			ColSpan: 1,
			RowSpan: 1,
		})
	}
	// Insert at position HeaderRows (append to header section)
	t.Rows = append(t.Rows[:t.HeaderRows], append([]TableRow{row}, t.Rows[t.HeaderRows:]...)...)
	t.HeaderRows++
	return t
}

// AddRow adds a data row with string cells.
func (t *Table) AddRow(cells ...string) *Table {
	row := TableRow{}
	for _, text := range cells {
		row.Cells = append(row.Cells, TableCell{
			Content: NewParagraph(text),
			ColSpan: 1,
			RowSpan: 1,
		})
	}
	t.Rows = append(t.Rows, row)
	return t
}

// AddElementRow adds a row with Element cells.
func (t *Table) AddElementRow(cells ...Element) *Table {
	row := TableRow{}
	for _, el := range cells {
		row.Cells = append(row.Cells, TableCell{
			Content: el,
			ColSpan: 1,
			RowSpan: 1,
		})
	}
	t.Rows = append(t.Rows, row)
	return t
}

// SetColumnWidths sets explicit column widths.
func (t *Table) SetColumnWidths(widths ...float64) *Table {
	t.ColWidths = widths
	return t
}

// resolveColWidths computes column widths for the available width.
func (t *Table) resolveColWidths(availWidth float64) []float64 {
	widths := make([]float64, t.Columns)
	totalFixed := 0.0
	autoCount := 0

	for i := 0; i < t.Columns; i++ {
		if i < len(t.ColWidths) && t.ColWidths[i] > 0 {
			widths[i] = t.ColWidths[i]
			totalFixed += widths[i]
		} else {
			autoCount++
		}
	}

	if autoCount > 0 {
		autoWidth := (availWidth - totalFixed) / float64(autoCount)
		if autoWidth < 0 {
			autoWidth = 0
		}
		for i := 0; i < t.Columns; i++ {
			if widths[i] == 0 {
				widths[i] = autoWidth
			}
		}
	}

	return widths
}

// placedCell is a table cell resolved to grid coordinates.
type placedCell struct {
	cell    TableCell
	row     int // starting row
	col     int // starting column
	colSpan int
	rowSpan int
}

// placeGrid assigns every cell its starting column, skipping slots occupied by
// rowspans from earlier rows, and clamps spans to the table.
func (t *Table) placeGrid(rows []TableRow) (grid [][]placedCell, occ [][]bool) {
	grid = make([][]placedCell, len(rows))
	occ = make([][]bool, len(rows))
	for r := range occ {
		occ[r] = make([]bool, t.Columns)
	}
	for r, row := range rows {
		col := 0
		for _, cell := range row.Cells {
			for col < t.Columns && occ[r][col] {
				col++
			}
			if col >= t.Columns {
				break
			}
			cs := cell.ColSpan
			if cs < 1 {
				cs = 1
			}
			if col+cs > t.Columns {
				cs = t.Columns - col
			}
			rs := cell.RowSpan
			if rs < 1 {
				rs = 1
			}
			if r+rs > len(rows) {
				rs = len(rows) - r
			}
			for rr := r; rr < r+rs; rr++ {
				for cc := col; cc < col+cs; cc++ {
					occ[rr][cc] = true
				}
			}
			grid[r] = append(grid[r], placedCell{cell: cell, row: r, col: col, colSpan: cs, rowSpan: rs})
			col += cs
		}
	}
	return grid, occ
}

func sumWidths(w []float64, from, n int) float64 {
	s := 0.0
	for i := from; i < from+n && i < len(w); i++ {
		s += w[i]
	}
	return s
}

// cellHeight is the height a cell needs, padding included.
func (t *Table) cellHeight(pc placedCell, colWidths []float64) float64 {
	pad := t.CellPadding * 2
	if pc.cell.Content == nil {
		return pad
	}
	w := sumWidths(colWidths, pc.col, pc.colSpan) - pad
	if w < 0 {
		w = 0
	}
	return pc.cell.Content.PlanLayout(LayoutArea{Width: w, Height: 1e6}).Consumed + pad
}

// rowHeights returns the height of every row. A row grows to fit its tallest
// single-row cell; a cell spanning several rows grows the last row it covers
// when the rows together are too short for it.
func (t *Table) rowHeights(grid [][]placedCell, colWidths []float64) []float64 {
	h := make([]float64, len(grid))
	for r, cells := range grid {
		for _, pc := range cells {
			if pc.rowSpan == 1 {
				if ch := t.cellHeight(pc, colWidths); ch > h[r] {
					h[r] = ch
				}
			}
		}
		if h[r] == 0 {
			h[r] = t.CellPadding*2 + 12 // minimum row height
		}
	}
	var spans []placedCell
	for _, cells := range grid {
		for _, pc := range cells {
			if pc.rowSpan > 1 {
				spans = append(spans, pc)
			}
		}
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].row+spans[i].rowSpan < spans[j].row+spans[j].rowSpan })
	for _, pc := range spans {
		have := 0.0
		for r := pc.row; r < pc.row+pc.rowSpan; r++ {
			have += h[r]
		}
		if need := t.cellHeight(pc, colWidths); need > have {
			// Share the shortfall between all spanned rows so the group can be
			// cut between any two of them.
			extra := (need - have) / float64(pc.rowSpan)
			for r := pc.row; r < pc.row+pc.rowSpan; r++ {
				h[r] += extra
			}
		}
	}
	return h
}

// rowGroup is a run of rows tied together by rowspans; it is never broken
// across pages unless it is taller than a page.
type rowGroup struct{ start, end int }

func rowGroups(grid [][]placedCell) []rowGroup {
	var gs []rowGroup
	for start := 0; start < len(grid); {
		end := start + 1
		for r := start; r < end; r++ {
			for _, pc := range grid[r] {
				if e := r + pc.rowSpan; e > end {
					end = e
				}
			}
		}
		gs = append(gs, rowGroup{start, end})
		start = end
	}
	return gs
}

// PlanLayout implements Element.
func (t *Table) PlanLayout(area LayoutArea) LayoutPlan {
	contentWidth := area.Width - t.Box.TotalHorizontal()
	if contentWidth < 0 {
		contentWidth = 0
	}
	colWidths := t.resolveColWidths(contentWidth)
	grid, occ := t.placeGrid(t.Rows)
	heights := t.rowHeights(grid, colWidths)
	groups := rowGroups(grid)

	// Header rows repeat on every page. If they would eat more than half of an
	// empty page they are not repeated, so tall rows always have room to flow.
	hdr := t.HeaderRows
	if hdr > len(t.Rows) {
		hdr = len(t.Rows)
	}
	if area.Force {
		headerHeight := 0.0
		for i := 0; i < hdr; i++ {
			headerHeight += heights[i]
		}
		if headerHeight > (area.Height-t.Box.TotalVertical())/2 {
			hdr = 0
		}
	}

	var blocks []PlacedBlock
	curY := t.Box.ContentTop()
	remaining := area.Height - t.Box.TotalVertical()
	tail := t.Box.PaddingBottom + t.Box.BorderBottomWidth + t.Box.MarginBottom

	for _, g := range groups {
		gh := 0.0
		for r := g.start; r < g.end; r++ {
			gh += heights[r]
		}
		var cuts map[[2]int]bool // cells whose content was cut at the page end
		var contCells []cutCell
		cutAt := -1
		if gh > remaining {
			// How many whole rows of the group still fit?
			k, acc := g.start, 0.0
			for k < g.end && heights[k] <= remaining-acc {
				acc += heights[k]
				k++
			}
			canCut := g.end-g.start > 1 && k > g.start && k < g.end && (g.start > hdr || area.Force)
			switch {
			case canCut:
				// A rowspan group straddles the page end: cut it between rows
				// and continue the spanning cells on the next page.
				cuts, contCells = t.cutGroup(&grid, heights, colWidths, g.start, k)
				cutAt = k
				g.end = k
				gh = acc
			case g.start <= hdr:
				// A header or the first body row does not fit. Moving to a
				// fresh page is right unless we are already on one (Force).
				if !area.Force {
					return LayoutPlan{Status: LayoutNothing}
				}
				if g.end-g.start > 1 {
					// Not even the group's first row fits: drop the spans
					// so the rows can split individually.
					return t.flattened(g, grid, occ).PlanLayout(area)
				}
				return t.splitTallRow(g.start, hdr, grid[g.start], colWidths, blocks, curY, remaining)
			default:
				return LayoutPlan{
					Status:   LayoutPartial,
					Consumed: curY + tail,
					Blocks:   blocks,
					Overflow: t.continuation(hdr, nil, g.start),
				}
			}
		}

		y := curY
		for r := g.start; r < g.end; r++ {
			for i, pc := range grid[r] {
				cellH := sumFloat(heights, r, pc.rowSpan)
				p := pc
				if cuts[[2]int{r, i}] && cellH-t.CellPadding*2 <= 0 {
					p.cell.Content = nil
				}
				blocks = append(blocks, t.placeCell(p, r, colWidths, cellH, y, cuts[[2]int{r, i}]))
			}
			y += heights[r]
		}
		curY += gh
		remaining -= gh

		if cutAt >= 0 {
			// Row cutAt receives the continuation of the spanning cells, in
			// column order.
			type entry struct {
				col  int
				cell TableCell
			}
			var ents []entry
			for _, pc := range grid[cutAt] {
				ents = append(ents, entry{pc.col, pc.cell})
			}
			for _, c := range contCells {
				ents = append(ents, entry{c.col, c.cell})
			}
			sort.SliceStable(ents, func(a, b int) bool { return ents[a].col < ents[b].col })
			nr := TableRow{}
			for _, en := range ents {
				nr.Cells = append(nr.Cells, en.cell)
			}
			return LayoutPlan{
				Status:   LayoutPartial,
				Consumed: curY + tail,
				Blocks:   blocks,
				Overflow: t.continuation(hdr, []TableRow{nr}, cutAt+1),
			}
		}
	}

	return LayoutPlan{
		Status:   LayoutFull,
		Consumed: curY + tail,
		Blocks:   blocks,
	}
}

type cutCell struct {
	col  int
	cell TableCell
}

// cutGroup ends the rowspan group starting at start before row k. Spanning
// cells crossing k are shortened to the rows above k, keep as much of their
// content as fits there, and hand the rest back as continuation cells for row
// k of the next page.
func (t *Table) cutGroup(grid *[][]placedCell, heights, colWidths []float64, start, k int) (map[[2]int]bool, []cutCell) {
	cuts := map[[2]int]bool{}
	var cont []cutCell
	for r := start; r < k; r++ {
		for i := range (*grid)[r] {
			pc := &(*grid)[r][i]
			if r+pc.rowSpan <= k {
				continue
			}
			h1 := sumFloat(heights, r, k-r)
			rest := pc.cell
			rest.Content = nil
			rest.RowSpan = r + pc.rowSpan - k
			if pc.cell.Content != nil {
				cw := sumWidths(colWidths, pc.col, pc.colSpan) - t.CellPadding*2
				if cw < 0 {
					cw = 0
				}
				if ch := h1 - t.CellPadding*2; ch > 0 {
					plan := PlanForced(pc.cell.Content, LayoutArea{Width: cw, Height: ch})
					switch plan.Status {
					case LayoutPartial:
						rest.Content = plan.Overflow
					case LayoutFull:
					default:
						rest.Content = pc.cell.Content
					}
				} else {
					rest.Content = pc.cell.Content
				}
			}
			cont = append(cont, cutCell{col: pc.col, cell: rest})
			cuts[[2]int{r, i}] = true
			pc.rowSpan = k - r
		}
	}
	return cuts, cont
}

func sumFloat(v []float64, from, n int) float64 {
	s := 0.0
	for i := from; i < from+n && i < len(v); i++ {
		s += v[i]
	}
	return s
}

// flattened returns a copy of the table in which the rowspans of group g are
// removed (spanned slots become blank cells) so its rows can be split.
func (t *Table) flattened(g rowGroup, grid [][]placedCell, occ [][]bool) *Table {
	nt := *t
	nt.Rows = append([]TableRow(nil), t.Rows...)
	for r := g.start; r < g.end; r++ {
		byCol := map[int]placedCell{}
		for _, pc := range grid[r] {
			byCol[pc.col] = pc
		}
		var row TableRow
		for c := 0; c < t.Columns; {
			if pc, ok := byCol[c]; ok {
				cell := pc.cell
				cell.RowSpan = 1
				cell.ColSpan = pc.colSpan
				row.Cells = append(row.Cells, cell)
				c += pc.colSpan
				continue
			}
			if occ[r][c] {
				row.Cells = append(row.Cells, TableCell{ColSpan: 1, RowSpan: 1})
			}
			c++
		}
		nt.Rows[r] = row
	}
	return &nt
}

// continuation builds the table holding the rows that did not fit: the first
// hdr rows are repeated as header, then any partial rows, then t.Rows[next:].
func (t *Table) continuation(hdr int, first []TableRow, next int) *Table {
	nt := &Table{
		Columns:     t.Columns,
		ColWidths:   t.ColWidths,
		HeaderRows:  hdr,
		Box:         t.Box,
		CellPadding: t.CellPadding,
		BorderWidth: t.BorderWidth,
		BorderColor: t.BorderColor,
		HeaderBg:    t.HeaderBg,
		StripedBg:   t.StripedBg,
	}
	nt.Rows = append(nt.Rows, t.Rows[:hdr]...)
	nt.Rows = append(nt.Rows, first...)
	if next < len(t.Rows) {
		nt.Rows = append(nt.Rows, t.Rows[next:]...)
	}
	return nt
}

// planForced plans cell content that must make progress in the given area:
// splittable content splits, anything else is sliced across pages.
func planForced(el Element, area LayoutArea) LayoutPlan { return PlanForced(el, area) }

// splitTallRow places as much of a row as fits in the remaining height and
// returns the rest of the row as the first row of the continuation table.
// Each cell's content is split independently, so a row taller than a page
// flows across pages while its row height keeps tracking the tallest cell.
func (t *Table) splitTallRow(ri, hdr int, pcs []placedCell, colWidths []float64, blocks []PlacedBlock, curY, remaining float64) LayoutPlan {
	tail := t.Box.PaddingBottom + t.Box.BorderBottomWidth + t.Box.MarginBottom
	pad := t.CellPadding
	contentH := remaining - pad*2

	cont := TableRow{}
	progress, pending := false, false
	for _, pc := range pcs {
		rest := pc.cell
		rest.Content = nil
		if pc.cell.Content != nil {
			cw := sumWidths(colWidths, pc.col, pc.colSpan) - pad*2
			if cw < 0 {
				cw = 0
			}
			plan := LayoutPlan{Status: LayoutNothing}
			if contentH > 0 {
				plan = planForced(pc.cell.Content, LayoutArea{Width: cw, Height: contentH})
			}
			switch plan.Status {
			case LayoutFull:
				progress = true
			case LayoutPartial:
				progress = true
				if plan.Overflow != nil {
					rest.Content = plan.Overflow
					pending = true
				}
			default:
				rest.Content = pc.cell.Content
				pending = true
			}
		}
		cont.Cells = append(cont.Cells, rest)
	}
	if !progress {
		// Not even a forced, sliced layout placed anything (zero-height area).
		pending = false
	}

	for _, pc := range pcs {
		blocks = append(blocks, t.placeCell(pc, ri, colWidths, remaining, curY, true))
	}
	consumed := curY + remaining + tail

	if !pending {
		if ri+1 >= len(t.Rows) {
			return LayoutPlan{Status: LayoutFull, Consumed: consumed, Blocks: blocks}
		}
		return LayoutPlan{Status: LayoutPartial, Consumed: consumed, Blocks: blocks, Overflow: t.continuation(hdr, nil, ri+1)}
	}
	if ri < hdr {
		hdr = 0 // the split row was itself a header row
	}
	return LayoutPlan{
		Status:   LayoutPartial,
		Consumed: consumed,
		Blocks:   blocks,
		Overflow: t.continuation(hdr, []TableRow{cont}, ri+1),
	}
}

// placeCell builds the block for one cell occupying cellH points starting at y.
func (t *Table) placeCell(pc placedCell, rowIdx int, colWidths []float64, cellH, y float64, force bool) PlacedBlock {
	cell := pc.cell
	cellX := t.Box.ContentLeft() + sumWidths(colWidths, 0, pc.col)
	cellW := sumWidths(colWidths, pc.col, pc.colSpan)

	var bg *[3]float64
	if cell.Bg != nil {
		bg = cell.Bg
	} else if rowIdx < t.HeaderRows && t.HeaderBg != nil {
		bg = t.HeaderBg
	} else if t.StripedBg != nil && (rowIdx-t.HeaderRows)%2 == 1 {
		bg = t.StripedBg
	}

	borderW := t.BorderWidth
	borderC := t.BorderColor
	pad := t.CellPadding

	cellBlock := PlacedBlock{
		X: cellX, Y: y,
		Width:      cellW,
		Height:     cellH,
		Tag:        "TD",
		StructOnly: true,
		Draw: func(ctx *DrawContext, x, pdfY float64) {
			if bg != nil {
				ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg\n", bg[0], bg[1], bg[2]))
				ctx.WriteString(fmt.Sprintf("%.2f %.2f %.2f %.2f re f\n", x, pdfY-cellH, cellW, cellH))
			}
			if borderW > 0 {
				ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f RG\n%.2f w\n", borderC[0], borderC[1], borderC[2], borderW))
				ctx.WriteString(fmt.Sprintf("%.2f %.2f %.2f %.2f re S\n", x, pdfY-cellH, cellW, cellH))
			}
		},
	}

	if cell.Content != nil {
		contentW := cellW - pad*2
		if contentW < 0 {
			contentW = 0
		}
		area := LayoutArea{Width: contentW, Height: cellH - pad*2}
		var plan LayoutPlan
		if force {
			plan = planForced(cell.Content, area)
		} else {
			plan = cell.Content.PlanLayout(area)
		}
		dy := 0.0
		if !force {
			switch cell.VAlign {
			case VAlignMiddle:
				dy = (area.Height - plan.Consumed) / 2
			case VAlignBottom:
				dy = area.Height - plan.Consumed
			}
			if dy < 0 {
				dy = 0
			}
		}
		for _, b := range plan.Blocks {
			// Children are positioned relative to the cell block, which is
			// already placed at (cellX, y).
			b.X += pad
			b.Y += pad + dy
			cellBlock.Children = append(cellBlock.Children, b)
		}
	}
	return cellBlock
}
