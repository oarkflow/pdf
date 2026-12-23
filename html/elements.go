package html

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	pdffont "github.com/oarkflow/pdf/font"
	pdfimage "github.com/oarkflow/pdf/image"
	"github.com/oarkflow/pdf/layout"
	"github.com/oarkflow/pdf/svg"
)

// ParagraphElement renders styled text as a paragraph.
type ParagraphElement struct {
	Runs     []layout.TextRun
	Style    *ComputedStyle
	BoxModel layout.BoxModel
	PreWrap  bool

	// cont holds pre-wrapped remaining lines when this element is the
	// continuation of a paragraph split across pages.
	cont      []wrappedLine
	contWidth float64
}

func (e *ParagraphElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	if len(e.Runs) == 0 {
		return layout.LayoutPlan{Status: layout.LayoutFull}
	}

	fontSize := 12.0
	lineHeightMul := 1.4
	if e.Style != nil {
		fontSize = e.Style.FontSize
		if e.Style.LineHeight > 0 {
			lineHeightMul = e.Style.LineHeight
		}
	}
	lineHeight := fontSize * lineHeightMul
	bm := e.BoxModel

	contentWidth := area.Width - bm.TotalHorizontal()
	if contentWidth <= 0 {
		contentWidth = area.Width
	}
	var lines []wrappedLine
	if e.cont != nil {
		lines = e.cont
		if math.Abs(e.contWidth-contentWidth) >= 0.01 {
			// Column width changed on the new page: re-wrap the remaining text.
			var runs []layout.TextRun
			for i, ln := range e.cont {
				if i > 0 && len(runs) > 0 {
					sp := runs[len(runs)-1]
					sp.Text = " "
					runs = append(runs, sp)
				}
				runs = append(runs, ln.runs...)
			}
			lines = wrapRuns(runs, contentWidth, fontSize)
		}
	} else {
		lines = wrapRuns(e.Runs, contentWidth, fontSize)
	}
	if len(lines) == 0 {
		return layout.LayoutPlan{Status: layout.LayoutFull}
	}

	totalHeight := float64(len(lines))*lineHeight + bm.TotalVertical()
	if totalHeight <= area.Height+0.01 || area.Height <= 0 {
		block := makeParagraphBlock(lines, totalHeight, area.Width, lineHeight, fontSize, bm, e.Style)
		return layout.LayoutPlan{
			Status:   layout.LayoutFull,
			Consumed: totalHeight,
			Blocks:   []layout.PlacedBlock{block},
		}
	}

	// Does not fit: split between lines.
	fit := int((area.Height - bm.ContentTop()) / lineHeight)
	if fit >= len(lines) {
		// Lines fit but the bottom box edge does not: keep the last line for
		// the continuation so bottom padding/border stay attached.
		fit = len(lines) - 1
	}
	if fit <= 0 {
		return layout.LayoutPlan{Status: layout.LayoutNothing}
	}
	// Avoid leaving a single widow line on the next page.
	if len(lines)-fit == 1 && fit > 1 {
		fit--
	}

	headBm := bm
	headBm.MarginBottom, headBm.PaddingBottom, headBm.BorderBottomWidth = 0, 0, 0
	headHeight := float64(fit)*lineHeight + headBm.TotalVertical()
	block := makeParagraphBlock(lines[:fit], headHeight, area.Width, lineHeight, fontSize, headBm, e.Style)

	tailBm := bm
	tailBm.MarginTop, tailBm.PaddingTop, tailBm.BorderTopWidth = 0, 0, 0
	rest := &ParagraphElement{
		Runs:      e.Runs,
		Style:     e.Style,
		BoxModel:  tailBm,
		PreWrap:   e.PreWrap,
		cont:      lines[fit:],
		contWidth: contentWidth,
	}
	return layout.LayoutPlan{
		Status:   layout.LayoutPartial,
		Consumed: headHeight,
		Blocks:   []layout.PlacedBlock{block},
		Overflow: rest,
	}
}

// HeadingElement renders a heading.
type HeadingElement struct {
	Level    int
	ID       string
	Runs     []layout.TextRun
	Style    *ComputedStyle
	BoxModel layout.BoxModel
}

func (e *HeadingElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	fontSize := 24.0
	switch e.Level {
	case 2:
		fontSize = 20
	case 3:
		fontSize = 16
	case 4:
		fontSize = 14
	case 5:
		fontSize = 12
	case 6:
		fontSize = 10
	}
	if e.Style != nil && e.Style.FontSize > 0 {
		fontSize = e.Style.FontSize
	}
	runs := make([]layout.TextRun, len(e.Runs))
	copy(runs, e.Runs)
	for i := range runs {
		runs[i].Bold = true
		runs[i].FontSize = fontSize
	}
	pe := &ParagraphElement{Runs: runs, Style: e.Style, BoxModel: e.BoxModel}
	plan := pe.PlanLayout(area)
	tag := fmt.Sprintf("H%d", e.Level)
	for i := range plan.Blocks {
		plan.Blocks[i].Tag = tag
	}
	if len(plan.Blocks) > 0 {
		plan.Blocks[0].Destination = e.ID
	}
	return plan
}

// DivElement is a generic block container.
type DivElement struct {
	Children []layout.Element
	Style    *ComputedStyle
	BoxModel layout.BoxModel
}

// InlineBoxElement renders an inline-block-like box with styled text content.
type InlineBoxElement struct {
	Runs       []layout.TextRun
	Style      *ComputedStyle
	BoxModel   layout.BoxModel
	OuterAlign string
	InnerAlign string
}

func (e *DivElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	bm := e.BoxModel
	innerWidth := area.Width - bm.TotalHorizontal()
	if innerWidth <= 0 {
		innerWidth = area.Width
	}
	contentHeight := area.Height - bm.TotalVertical()
	if contentHeight < 0 {
		return layout.LayoutPlan{Status: layout.LayoutNothing}
	}
	targetContentHeight := e.resolveContentHeight(innerWidth, contentHeight)
	childHeight := contentHeight
	if targetContentHeight > 0 && (childHeight == 0 || targetContentHeight < childHeight) {
		childHeight = targetContentHeight
	}

	var childBlocks []layout.PlacedBlock
	childY := 0.0
	remaining := childHeight
	var overflowChildren []layout.Element
	avoidBreak := e.Style != nil && e.Style.PageBreakInside == "avoid"

	for i, child := range e.Children {
		childArea := layout.LayoutArea{Width: innerWidth, Height: remaining, Force: area.Force && childY == 0}
		var childPlan layout.LayoutPlan
		if childArea.Force {
			childPlan = layout.PlanForced(child, childArea)
		} else {
			childPlan = child.PlanLayout(childArea)
		}
		switch childPlan.Status {
		case layout.LayoutFull:
			if childPlan.Consumed > remaining && !(area.Force && childY == 0) {
				if childY == 0 || avoidBreak {
					return layout.LayoutPlan{Status: layout.LayoutNothing}
				}
				overflowChildren = e.Children[i:]
				goto buildResult
			}
			for _, b := range childPlan.Blocks {
				b.X += bm.ContentLeft()
				b.Y += bm.ContentTop() + childY
				childBlocks = append(childBlocks, b)
			}
			childY += childPlan.Consumed
			remaining -= childPlan.Consumed
		case layout.LayoutPartial:
			if avoidBreak && !area.Force {
				return layout.LayoutPlan{Status: layout.LayoutNothing}
			}
			for _, b := range childPlan.Blocks {
				b.X += bm.ContentLeft()
				b.Y += bm.ContentTop() + childY
				childBlocks = append(childBlocks, b)
			}
			childY += childPlan.Consumed
			overflowChildren = append([]layout.Element{childPlan.Overflow}, e.Children[i+1:]...)
			goto buildResult
		case layout.LayoutNothing:
			if area.Force && childY == 0 {
				// Cannot be placed even on an empty page: skip it rather than
				// losing the whole container.
				continue
			}
			if childY == 0 || avoidBreak {
				return layout.LayoutPlan{Status: layout.LayoutNothing}
			}
			overflowChildren = e.Children[i:]
			goto buildResult
		}
	}

buildResult:
	if targetContentHeight > childY {
		childY = targetContentHeight
	}
	totalHeight := childY + bm.TotalVertical()
	w := area.Width

	var allBlocks []layout.PlacedBlock
	if bm.Background != nil || bm.BorderTopWidth > 0 || bm.BorderBottomWidth > 0 || bm.BorderLeftWidth > 0 || bm.BorderRightWidth > 0 {
		capturedBm := bm
		capturedW := w
		capturedH := totalHeight
		bgBlock := layout.PlacedBlock{
			X: 0, Y: 0, Width: w, Height: totalHeight,
			Draw: func(ctx *layout.DrawContext, x, topY float64) {
				drawBoxModel(ctx, x, topY, capturedW, capturedH, capturedBm)
			},
		}
		allBlocks = append(allBlocks, bgBlock)
	}
	if shouldClipBoxChildren(e.Style, bm) {
		capturedBm := bm
		capturedW := w
		capturedH := totalHeight
		clipStart := layout.PlacedBlock{
			X: 0, Y: 0, Width: w, Height: totalHeight,
			Draw: func(ctx *layout.DrawContext, x, topY float64) {
				beginBoxClip(ctx, x, topY, capturedW, capturedH, capturedBm)
			},
		}
		clipEnd := layout.PlacedBlock{
			X: 0, Y: 0, Width: w, Height: totalHeight,
			Draw: func(ctx *layout.DrawContext, x, topY float64) {
				ctx.WriteString("Q\n")
			},
		}
		allBlocks = append(allBlocks, clipStart)
		allBlocks = append(allBlocks, childBlocks...)
		allBlocks = append(allBlocks, clipEnd)
	} else {
		allBlocks = append(allBlocks, childBlocks...)
	}
	allBlocks = wrapBlocksWithTransform(e.Style, allBlocks, w, totalHeight)

	if len(overflowChildren) > 0 {
		overflowDiv := &DivElement{
			Children: overflowChildren,
			Style:    e.Style,
			BoxModel: bm,
		}
		overflowDiv.BoxModel.MarginTop = 0
		overflowDiv.BoxModel.BorderTopWidth = 0

		return layout.LayoutPlan{
			Status:   layout.LayoutPartial,
			Consumed: totalHeight,
			Blocks:   allBlocks,
			Overflow: overflowDiv,
		}
	}

	return layout.LayoutPlan{
		Status:   layout.LayoutFull,
		Consumed: totalHeight,
		Blocks:   allBlocks,
	}
}

func (e *DivElement) resolveContentHeight(innerWidth, availableHeight float64) float64 {
	if e.Style == nil {
		return 0
	}
	contentHeight := 0.0
	if !e.Style.Height.IsAuto() && e.Style.Height.Value > 0 {
		contentHeight = e.Style.Height.ToPoints(availableHeight, e.Style.FontSize)
	} else if e.Style.AspectRatio > 0 && innerWidth > 0 {
		contentHeight = innerWidth / e.Style.AspectRatio
	}
	if contentHeight <= 0 {
		return 0
	}
	if !e.Style.MinHeight.IsAuto() && e.Style.MinHeight.Value > 0 {
		minH := e.Style.MinHeight.ToPoints(availableHeight, e.Style.FontSize)
		if contentHeight < minH {
			contentHeight = minH
		}
	}
	if !e.Style.MaxHeight.IsAuto() && e.Style.MaxHeight.Value > 0 {
		maxH := e.Style.MaxHeight.ToPoints(availableHeight, e.Style.FontSize)
		if maxH > 0 && contentHeight > maxH {
			contentHeight = maxH
		}
	}
	return contentHeight
}

func (e *InlineBoxElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	if len(e.Runs) == 0 {
		return layout.LayoutPlan{Status: layout.LayoutFull}
	}

	fontSize := 12.0
	lineHeightMul := 1.4
	if e.Style != nil {
		if e.Style.FontSize > 0 {
			fontSize = e.Style.FontSize
		}
		if e.Style.LineHeight > 0 {
			lineHeightMul = e.Style.LineHeight
		}
	}
	lineHeight := fontSize * lineHeightMul
	bm := e.BoxModel

	maxContentWidth := area.Width - bm.TotalHorizontal()
	if maxContentWidth <= 0 {
		return layout.LayoutPlan{Status: layout.LayoutNothing}
	}

	contentWidth := measureRunsForIntrinsicWidth(e.Runs, e.Style)
	if e.Style != nil && !e.Style.Width.IsAuto() && e.Style.Width.Value > 0 {
		contentWidth = e.Style.Width.ToPoints(area.Width, fontSize) - bm.TotalHorizontal()
	}
	if contentWidth <= 0 {
		contentWidth = maxContentWidth
	}
	if contentWidth > maxContentWidth {
		contentWidth = maxContentWidth
	}

	lines := wrapRuns(e.Runs, contentWidth, fontSize)
	if len(lines) == 0 {
		return layout.LayoutPlan{Status: layout.LayoutFull}
	}

	usedContentWidth := 0.0
	for _, line := range lines {
		if line.width > usedContentWidth {
			usedContentWidth = line.width
		}
	}
	if e.Style == nil || e.Style.Width.IsAuto() || e.Style.Width.Value == 0 {
		contentWidth = usedContentWidth
	}
	if contentWidth <= 0 {
		contentWidth = maxContentWidth
	}

	totalWidth := contentWidth + bm.TotalHorizontal()
	totalHeight := float64(len(lines))*lineHeight + bm.TotalVertical()

	return layout.LayoutPlan{
		Status:   layout.LayoutFull,
		Consumed: totalHeight,
		Blocks: []layout.PlacedBlock{{
			X: 0, Y: 0, Width: totalWidth, Height: totalHeight, Tag: "Span",
			Draw: func(ctx *layout.DrawContext, x, topY float64) {
				drawX := x
				switch e.OuterAlign {
				case "center":
					drawX += (area.Width - totalWidth) / 2
				case "right", "end":
					drawX += area.Width - totalWidth
				}
				if drawX < x {
					drawX = x
				}

				drawBoxModel(ctx, drawX, topY, totalWidth, totalHeight, bm)

				textX := drawX + bm.ContentLeft()
				textY := topY - bm.ContentTop() - fontSize
				defaultColor := [3]float64{0.2, 0.2, 0.2}
				if e.Style != nil {
					defaultColor = e.Style.Color
				}

				for _, line := range lines {
					lineX := textX
					switch e.InnerAlign {
					case "center":
						lineX += (contentWidth - line.width) / 2
					case "right", "end":
						lineX += contentWidth - line.width
					}
					if lineX < textX {
						lineX = textX
					}
					for _, run := range line.runs {
						fs := run.FontSize
						if fs <= 0 {
							fs = fontSize
						}
						lineX += drawStyledRun(ctx, run, defaultColor, lineX, textY, textY+fs)
					}
					textY -= lineHeight
				}
			},
		}},
	}
}

// ListItem represents a single list item.
type ListItem struct {
	Marker   string
	Runs     []layout.TextRun
	Children []layout.Element
}

// ListElement renders an ordered or unordered list.
type ListElement struct {
	Items    []ListItem
	Ordered  bool
	Style    *ComputedStyle
	BoxModel layout.BoxModel
}

func (e *ListElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	fontSize := 12.0
	lineHeight := 16.8
	if e.Style != nil && e.Style.FontSize > 0 {
		fontSize = e.Style.FontSize
	}
	if e.Style != nil && e.Style.FontSize > 0 && e.Style.LineHeight > 0 {
		lineHeight = e.Style.FontSize * e.Style.LineHeight
	}
	bm := e.BoxModel
	indent := 20.0
	showMarker := true
	if e.Style != nil && strings.TrimSpace(strings.ToLower(e.Style.ListStyleType)) == "none" {
		showMarker = false
		indent = 0
	}
	consumed := bm.ContentTop()
	var blocks []layout.PlacedBlock

	for _, item := range e.Items {
		y := consumed
		cY := y
		cRuns := item.Runs
		cMarker := item.Marker
		cFS := fontSize
		cLH := lineHeight
		cBm := bm
		cColor := [3]float64{0.2, 0.2, 0.2}
		if e.Style != nil {
			cColor = e.Style.Color
		}

		itemHeight := cLH
		if len(item.Children) > 0 {
			itemHeight = 0
			childY := 0.0
			childWidth := area.Width - cBm.TotalHorizontal() - indent
			if childWidth < 0 {
				childWidth = 0
			}
			for _, child := range item.Children {
				plan := child.PlanLayout(layout.LayoutArea{Width: childWidth, Height: area.Height - consumed - childY})
				for _, b := range plan.Blocks {
					b.X += cBm.ContentLeft() + indent
					b.Y += cY + childY
					blocks = append(blocks, b)
				}
				childY += plan.Consumed
			}
			if childY > itemHeight {
				itemHeight = childY
			}
		}
		if len(cRuns) > 0 {
			block := layout.PlacedBlock{
				X: 0, Y: cY, Width: area.Width, Height: itemHeight, Tag: "LI",
				Draw: func(ctx *layout.DrawContext, x, topY float64) {
					if showMarker && cMarker != "" {
						fn := resolveFontName(cFS, false, false)
						fontKey, operand := layout.PrepareTextOperand(ctx, fn, false, false, nil, cMarker)
						ctx.WriteString(fmt.Sprintf("BT\n/%s %.1f Tf\n%.3f %.3f %.3f rg\n%.2f %.2f Td\n%s Tj\nET\n",
							fontKey, cFS, cColor[0], cColor[1], cColor[2],
							x+cBm.ContentLeft(), topY-cFS, operand))
					}
					drawTextRuns(ctx, cRuns, x+cBm.ContentLeft()+indent, topY, cFS, cLH)
				},
			}
			blocks = append(blocks, block)
		} else if showMarker && cMarker != "" {
			block := layout.PlacedBlock{
				X: 0, Y: cY, Width: area.Width, Height: itemHeight, Tag: "LI",
				Draw: func(ctx *layout.DrawContext, x, topY float64) {
					fn := resolveFontName(cFS, false, false)
					fontKey, operand := layout.PrepareTextOperand(ctx, fn, false, false, nil, cMarker)
					ctx.WriteString(fmt.Sprintf("BT\n/%s %.1f Tf\n%.3f %.3f %.3f rg\n%.2f %.2f Td\n%s Tj\nET\n",
						fontKey, cFS, cColor[0], cColor[1], cColor[2],
						x+cBm.ContentLeft(), topY-cFS, operand))
				},
			}
			blocks = append(blocks, block)
		}
		if itemHeight <= 0 {
			itemHeight = lineHeight
		}
		consumed += itemHeight
	}
	consumed += bm.PaddingBottom + bm.BorderBottomWidth + bm.MarginBottom

	return layout.LayoutPlan{
		Status:   layout.LayoutFull,
		Consumed: consumed,
		Blocks:   blocks,
	}
}

// TableCell represents a table cell.
type TableCell struct {
	Runs     []layout.TextRun
	IsHeader bool
	Style    *ComputedStyle
	Colspan  int
	Rowspan  int
}

// TableRow represents a table row.
type TableRow struct {
	Cells []TableCell
	Style *ComputedStyle
}

// TableElement renders an HTML table.
type TableElement struct {
	Rows     []TableRow
	Style    *ComputedStyle
	BoxModel layout.BoxModel

	// colWidths/colTableW carry the resolved column widths to the continuation
	// of a table split across pages, so columns stay aligned from page to page.
	colWidths []float64
	colTableW float64
}

// tcell is a table cell resolved to grid coordinates.
type tcell struct {
	cell    TableCell
	col     int
	colspan int
	rowspan int
}

// placeTableCells assigns every cell its starting column, skipping slots taken
// by rowspans from earlier rows, and returns the number of columns.
func placeTableCells(rows []TableRow) (grid [][]tcell, numCols int) {
	grid = make([][]tcell, len(rows))
	occ := map[[2]int]bool{}
	for r, row := range rows {
		col := 0
		for _, cell := range row.Cells {
			for occ[[2]int{r, col}] {
				col++
			}
			cs := maxInt(1, cell.Colspan)
			rs := maxInt(1, cell.Rowspan)
			if r+rs > len(rows) {
				rs = len(rows) - r
			}
			for rr := r; rr < r+rs; rr++ {
				for cc := col; cc < col+cs; cc++ {
					occ[[2]int{rr, cc}] = true
				}
			}
			grid[r] = append(grid[r], tcell{cell: cell, col: col, colspan: cs, rowspan: rs})
			col += cs
			if col > numCols {
				numCols = col
			}
		}
	}
	return grid, numCols
}

type tableCellLayout struct {
	lines []wrappedLine
	fs    float64
	lh    float64
}

func (e *TableElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	if len(e.Rows) == 0 {
		return layout.LayoutPlan{Status: layout.LayoutFull}
	}

	bm := e.BoxModel
	tableWidth := area.Width - bm.TotalHorizontal()
	cellPad := 6.0
	defaultFontSize := 10.0

	grid, numCols := placeTableCells(e.Rows)
	if numCols == 0 {
		return layout.LayoutPlan{Status: layout.LayoutFull}
	}
	colWidths := e.colWidths
	if len(colWidths) != numCols || math.Abs(e.colTableW-tableWidth) > 0.01 {
		colWidths = resolveTableColumnWidths(tableWidth, e.Rows, cellPad, defaultFontSize)
	}

	// Wrap every cell and derive row heights: a row is as tall as its tallest
	// single-row cell, and a cell spanning rows grows the last row it covers if
	// the rows together are too short for it.
	layouts := make([][]tableCellLayout, len(e.Rows))
	heights := make([]float64, len(e.Rows))
	cellNeed := func(r, i int) float64 {
		l := layouts[r][i]
		return float64(len(l.lines))*l.lh + cellPad*2
	}
	for r := range grid {
		layouts[r] = make([]tableCellLayout, len(grid[r]))
		for i, pc := range grid[r] {
			cell := pc.cell
			fs := defaultFontSize
			if cell.Style != nil && cell.Style.FontSize > 0 {
				fs = cell.Style.FontSize
			}
			lhMul := 1.4
			if cell.Style != nil && cell.Style.LineHeight > 0 {
				lhMul = cell.Style.LineHeight
			}
			contentW := sumColumnWidths(colWidths, pc.col, pc.colspan) - cellPad*2
			if contentW < 0 {
				contentW = 0
			}
			lines := wrapRuns(cell.Runs, contentW, fs)
			if len(lines) == 0 {
				lines = []wrappedLine{{}}
			}
			layouts[r][i] = tableCellLayout{lines: lines, fs: fs, lh: fs * lhMul}
			if pc.rowspan == 1 {
				if h := cellNeed(r, i); h > heights[r] {
					heights[r] = h
				}
			}
		}
		if heights[r] == 0 {
			heights[r] = defaultFontSize*1.4 + cellPad*2
		}
	}
	type spanRef struct{ r, i int }
	var spans []spanRef
	for r := range grid {
		for i, pc := range grid[r] {
			if pc.rowspan > 1 {
				spans = append(spans, spanRef{r, i})
			}
		}
	}
	sort.SliceStable(spans, func(a, b int) bool {
		pa, pb := grid[spans[a].r][spans[a].i], grid[spans[b].r][spans[b].i]
		return spans[a].r+pa.rowspan < spans[b].r+pb.rowspan
	})
	for _, sp := range spans {
		pc := grid[sp.r][sp.i]
		have := 0.0
		for r := sp.r; r < sp.r+pc.rowspan; r++ {
			have += heights[r]
		}
		if need := cellNeed(sp.r, sp.i); need > have {
			// Share the shortfall between all spanned rows so the group can be
			// cut between any two of them.
			extra := (need - have) / float64(pc.rowspan)
			for r := sp.r; r < sp.r+pc.rowspan; r++ {
				heights[r] += extra
			}
		}
	}

	// Rows tied together by rowspans form groups that are not broken across
	// pages (unless a group is taller than a page).
	type group = struct{ start, end int }
	var groups []group
	for start := 0; start < len(grid); {
		end := start + 1
		for r := start; r < end; r++ {
			for _, pc := range grid[r] {
				if x := r + pc.rowspan; x > end {
					end = x
				}
			}
		}
		groups = append(groups, group{start, end})
		start = end
	}

	consumed := bm.ContentTop()
	var blocks []layout.PlacedBlock
	availableHeight := area.Height - bm.TotalVertical()
	tail := bm.PaddingBottom + bm.BorderBottomWidth + bm.MarginBottom

	// Determine header row count (rows with IsHeader cells)
	headerRowCount := 0
	for _, row := range e.Rows {
		if len(row.Cells) > 0 && row.Cells[0].IsHeader {
			headerRowCount++
		} else {
			break
		}
	}

	colX := func(col int) float64 { return sumColumnWidths(colWidths, 0, col) }

	// drawCellBox paints a cell's own background and text.
	drawCell := func(ctx *layout.DrawContext, cell TableCell, cl tableCellLayout, cellX, topY, cellW, cellH float64) {
		if cell.Style != nil && cell.Style.BackgroundColor != nil {
			bg := *cell.Style.BackgroundColor
			ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
				bg[0], bg[1], bg[2], cellX, topY-cellH, cellW, cellH))
		}
		contentW := cellW - cellPad*2
		fn := resolveFontName(cl.fs, cell.IsHeader, false)
		ensureFont(ctx, fn)

		tc := [3]float64{0.235, 0.263, 0.341}
		if cell.IsHeader {
			tc = [3]float64{1, 1, 1}
		}
		if cell.Style != nil && (cell.Style.Color != [3]float64{}) {
			tc = cell.Style.Color
		}
		ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg\n", tc[0], tc[1], tc[2]))

		align := "left"
		if cell.Style != nil && cell.Style.TextAlign != "" {
			align = cell.Style.TextAlign
		}
		textY := topY - cellPad - cl.fs
		for _, line := range cl.lines {
			if len(line.runs) == 0 {
				textY -= cl.lh
				continue
			}
			lineX := cellX + cellPad
			switch align {
			case "right":
				lineX = cellX + cellW - cellPad - line.width
			case "center":
				lineX = cellX + cellPad + (contentW-line.width)/2
			}
			if lineX < cellX+cellPad {
				lineX = cellX + cellPad
			}
			for _, run := range line.runs {
				runFS := run.FontSize
				if runFS <= 0 {
					runFS = cl.fs
				}
				run.Bold = run.Bold || cell.IsHeader
				lineX += drawStyledRun(ctx, run, tc, lineX, textY, textY+runFS)
			}
			textY -= cl.lh
		}
	}

	var splitRest *TableRow // remainder of a row split across pages
	splitting := false
	splitRow := -1
	groupSplitAt := -1 // row at which a rowspan group was cut across pages
	type contCell struct {
		col  int
		cell TableCell
	}
	var contCells []contCell

	// cutGroup ends group g at row k: spanning cells crossing k keep the lines
	// that fit in the rows above and hand the rest to the next page.
	cutGroup := func(g *struct{ start, end int }, k int) {
		for r := g.start; r < k; r++ {
			for i := range grid[r] {
				pc := &grid[r][i]
				if r+pc.rowspan <= k {
					continue
				}
				h1 := 0.0
				for rr := r; rr < k; rr++ {
					h1 += heights[rr]
				}
				cl := layouts[r][i]
				n := int((h1 - cellPad*2) / cl.lh)
				if n < 0 {
					n = 0
				}
				if n > len(cl.lines) {
					n = len(cl.lines)
				}
				rest := pc.cell
				rest.Runs = nil
				rest.Rowspan = r + pc.rowspan - k
				if n < len(cl.lines) {
					var runs []layout.TextRun
					for li, ln := range cl.lines[n:] {
						if li > 0 && len(runs) > 0 {
							sep := runs[len(runs)-1]
							sep.Text = " "
							if cl.lines[n+li-1].brk {
								sep.Text = "\n"
							}
							runs = append(runs, sep)
						}
						runs = append(runs, ln.runs...)
					}
					rest.Runs = runs
				}
				contCells = append(contCells, contCell{col: pc.col, cell: rest})
				cl.lines = cl.lines[:n]
				layouts[r][i] = cl
				pc.rowspan = k - r
			}
		}
		g.end = k
		groupSplitAt = k
	}

	for _, g := range groups {
		gh := 0.0
		for r := g.start; r < g.end; r++ {
			gh += heights[r]
		}
		if consumed+gh > availableHeight && g.start >= headerRowCount {
			if g.start == headerRowCount {
				// First body row(s) of this page do not fit. On a page that
				// already has other content, a fresh page is enough; on an
				// empty page (Force) the content is taller than a page.
				if !area.Force {
					return layout.LayoutPlan{Status: layout.LayoutNothing}
				}
				if g.end-g.start > 1 {
					// A rowspan group taller than a page: cut it between rows
					// and continue the spanning cells on the next page.
					k, acc := g.start, 0.0
					for k < g.end && consumed+acc+heights[k] <= availableHeight {
						acc += heights[k]
						k++
					}
					if k > g.start && k < g.end {
						cutGroup(&g, k)
						gh = acc
						goto emit
					}
					// Not even its first row fits: drop the spans (blank
					// cells fill the freed slots) and split rows individually.
					return e.flattenedGroup(g.start, g.end, grid, numCols).PlanLayout(area)
				}
				// Split the single row between wrapped lines.
				r := g.start
				pieceH := availableHeight - consumed
				cont := TableRow{Style: e.Rows[r].Style}
				pending := false
				for i, pc := range grid[r] {
					cl := layouts[r][i]
					k := int((pieceH - cellPad*2) / cl.lh)
					if k < 1 {
						k = 1 // always make progress
					}
					rest := pc.cell
					rest.Runs = nil
					if k < len(cl.lines) {
						var runs []layout.TextRun
						for li, ln := range cl.lines[k:] {
							if li > 0 && len(runs) > 0 {
								sep := runs[len(runs)-1]
								sep.Text = " "
								if cl.lines[k+li-1].brk {
									sep.Text = "\n"
								}
								runs = append(runs, sep)
							}
							runs = append(runs, ln.runs...)
						}
						rest.Runs = runs
						pending = true
						cl.lines = cl.lines[:k]
						layouts[r][i] = cl
					}
					cont.Cells = append(cont.Cells, rest)
				}
				heights[r] = pieceH
				gh = pieceH
				if pending {
					splitRest = &cont
				}
				splitting = true
				splitRow = r
			} else if k, acc := e.fitRows(g.start, g.end, consumed, availableHeight, heights); g.end-g.start > 1 && k > g.start && k < g.end {
				// A rowspan group straddles the page end: cut it between rows
				// instead of leaving the rest of the page blank.
				cutGroup(&g, k)
				gh = acc
			} else {
				// Overflow table with the remaining rows; header rows repeat.
				overflowRows := make([]TableRow, 0, len(e.Rows)-g.start)
				for i := 0; i < headerRowCount; i++ {
					overflowRows = append(overflowRows, e.Rows[i])
				}
				overflowRows = append(overflowRows, e.Rows[g.start:]...)
				return layout.LayoutPlan{
					Status:   layout.LayoutPartial,
					Consumed: consumed + tail,
					Blocks:   blocks,
					Overflow: &TableElement{Rows: overflowRows, Style: e.Style, BoxModel: bm, colWidths: colWidths, colTableW: tableWidth},
				}
			}
		}

	emit:
		// Row blocks (background, single-row cells) for the group.
		y := consumed
		groupTop := consumed
		hasSpan := false
		for r := g.start; r < g.end; r++ {
			cRowIdx, cRow, cRowY, cRowHeight := r, e.Rows[r], y, heights[r]
			var single []int
			for i, pc := range grid[r] {
				if pc.rowspan == 1 {
					single = append(single, i)
				} else {
					hasSpan = true
				}
			}
			cGridRow := grid[r]
			cLayouts := layouts[r]
			cTableWidth := tableWidth
			blocks = append(blocks, layout.PlacedBlock{
				X: 0, Y: cRowY, Width: area.Width, Height: cRowHeight, Tag: "TR",
				Draw: func(ctx *layout.DrawContext, x, topY float64) {
					xOff := x + bm.ContentLeft()

					// Row background
					if len(cRow.Cells) > 0 && cRow.Cells[0].IsHeader {
						bg := [3]float64{0.243, 0.243, 0.322}
						if cRow.Style != nil && cRow.Style.BackgroundColor != nil {
							bg = *cRow.Style.BackgroundColor
						} else if cRow.Cells[0].Style != nil && cRow.Cells[0].Style.BackgroundColor != nil {
							bg = *cRow.Cells[0].Style.BackgroundColor
						}
						ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
							bg[0], bg[1], bg[2], xOff, topY-cRowHeight, cTableWidth, cRowHeight))
					} else if cRow.Style != nil && cRow.Style.BackgroundColor != nil {
						bg := *cRow.Style.BackgroundColor
						ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
							bg[0], bg[1], bg[2], xOff, topY-cRowHeight, cTableWidth, cRowHeight))
					} else if cRowIdx%2 == 0 {
						bg := [3]float64{0.973, 0.976, 0.984}
						ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
							bg[0], bg[1], bg[2], xOff, topY-cRowHeight, cTableWidth, cRowHeight))
					}

					for _, i := range single {
						pc := cGridRow[i]
						cw := sumColumnWidths(colWidths, pc.col, pc.colspan)
						drawCell(ctx, pc.cell, cLayouts[i], xOff+colX(pc.col), topY, cw, cRowHeight)
					}

					// Row bottom border
					borderY := topY - cRowHeight
					ctx.WriteString(fmt.Sprintf("0.918 0.929 0.945 RG 0.5 w %.2f %.2f m %.2f %.2f l S\n",
						xOff, borderY, xOff+cTableWidth, borderY))
				},
			})
			y += heights[r]
		}
		if hasSpan {
			// Spanning cells are painted after every row of the group so row
			// backgrounds below their first row don't cover them.
			type spanDraw struct {
				pc    tcell
				cl    tableCellLayout
				row   int
				cellH float64
			}
			var draws []spanDraw
			offs := map[int]float64{}
			acc := 0.0
			for r := g.start; r < g.end; r++ {
				offs[r] = acc
				acc += heights[r]
			}
			for r := g.start; r < g.end; r++ {
				for i, pc := range grid[r] {
					if pc.rowspan > 1 {
						ch := 0.0
						for rr := r; rr < r+pc.rowspan; rr++ {
							ch += heights[rr]
						}
						draws = append(draws, spanDraw{pc: pc, cl: layouts[r][i], row: r, cellH: ch})
					}
				}
			}
			cGh := gh
			blocks = append(blocks, layout.PlacedBlock{
				X: 0, Y: groupTop, Width: area.Width, Height: cGh,
				Draw: func(ctx *layout.DrawContext, x, topY float64) {
					xOff := x + bm.ContentLeft()
					for _, d := range draws {
						cw := sumColumnWidths(colWidths, d.pc.col, d.pc.colspan)
						cx := xOff + colX(d.pc.col)
						cy := topY - offs[d.row]
						// Opaque base so the rows underneath don't show through.
						bg := [3]float64{1, 1, 1}
						if d.pc.cell.Style != nil && d.pc.cell.Style.BackgroundColor != nil {
							bg = *d.pc.cell.Style.BackgroundColor
						}
						ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
							bg[0], bg[1], bg[2], cx, cy-d.cellH, cw, d.cellH))
						drawCell(ctx, d.pc.cell, d.cl, cx, cy, cw, d.cellH)
						ctx.WriteString(fmt.Sprintf("0.918 0.929 0.945 RG 0.5 w %.2f %.2f m %.2f %.2f l S\n",
							cx, cy-d.cellH, cx+cw, cy-d.cellH))
					}
				},
			})
		}
		consumed += gh

		if groupSplitAt >= 0 {
			consumed += tail
			k := groupSplitAt
			rows := append([]TableRow(nil), e.Rows[:headerRowCount]...)
			// Row k gets the continuation of the spanning cells, in column order.
			type entry struct {
				col  int
				cell TableCell
			}
			var ents []entry
			for _, pc := range grid[k] {
				ents = append(ents, entry{pc.col, pc.cell})
			}
			for _, c := range contCells {
				ents = append(ents, entry{c.col, c.cell})
			}
			sort.SliceStable(ents, func(a, b int) bool { return ents[a].col < ents[b].col })
			nr := TableRow{Style: e.Rows[k].Style}
			for _, en := range ents {
				nr.Cells = append(nr.Cells, en.cell)
			}
			rows = append(rows, nr)
			rows = append(rows, e.Rows[k+1:]...)
			return layout.LayoutPlan{
				Status:   layout.LayoutPartial,
				Consumed: consumed,
				Blocks:   blocks,
				Overflow: &TableElement{Rows: rows, Style: e.Style, BoxModel: bm, colWidths: colWidths, colTableW: tableWidth},
			}
		}

		if splitting {
			consumed += tail
			var rows []TableRow
			rows = append(rows, e.Rows[:headerRowCount]...)
			if splitRest != nil {
				rows = append(rows, *splitRest)
			}
			rows = append(rows, e.Rows[splitRow+1:]...)
			if len(rows) == headerRowCount {
				return layout.LayoutPlan{Status: layout.LayoutFull, Consumed: consumed, Blocks: blocks}
			}
			return layout.LayoutPlan{
				Status:   layout.LayoutPartial,
				Consumed: consumed,
				Blocks:   blocks,
				Overflow: &TableElement{Rows: rows, Style: e.Style, BoxModel: bm, colWidths: colWidths, colTableW: tableWidth},
			}
		}
	}
	consumed += tail

	return layout.LayoutPlan{
		Status:   layout.LayoutFull,
		Consumed: consumed,
		Blocks:   blocks,
	}
}

// fitRows returns how many rows from start (exclusive end index k) fit in the
// space left, and their combined height.
func (e *TableElement) fitRows(start, end int, consumed, avail float64, heights []float64) (int, float64) {
	k, acc := start, 0.0
	for k < end && consumed+acc+heights[k] <= avail {
		acc += heights[k]
		k++
	}
	return k, acc
}

// flattenedGroup returns a copy of the table in which the rowspans of rows
// [start,end) are removed; the slots they covered become blank cells.
func (e *TableElement) flattenedGroup(start, end int, grid [][]tcell, numCols int) *TableElement {
	nt := *e
	nt.Rows = append([]TableRow(nil), e.Rows...)
	covered := map[[2]int]bool{}
	for r := start; r < end; r++ {
		for _, pc := range grid[r] {
			for rr := r; rr < r+pc.rowspan; rr++ {
				for cc := pc.col; cc < pc.col+pc.colspan; cc++ {
					covered[[2]int{rr, cc}] = true
				}
			}
		}
	}
	for r := start; r < end; r++ {
		byCol := map[int]tcell{}
		for _, pc := range grid[r] {
			byCol[pc.col] = pc
		}
		row := TableRow{Style: e.Rows[r].Style}
		for c := 0; c < numCols; {
			if pc, ok := byCol[c]; ok {
				cell := pc.cell
				cell.Rowspan = 1
				row.Cells = append(row.Cells, cell)
				c += pc.colspan
				continue
			}
			if covered[[2]int{r, c}] {
				row.Cells = append(row.Cells, TableCell{Colspan: 1, Rowspan: 1})
			}
			c++
		}
		nt.Rows[r] = row
	}
	return &nt
}

// ImageElement renders an image.
type ImageElement struct {
	Src      string
	Alt      string
	Style    *ComputedStyle
	BoxModel layout.BoxModel
	Fetcher  *Fetcher
}

func (e *ImageElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	bm := e.BoxModel
	contentWidth := area.Width - bm.TotalHorizontal()
	contentHeight := area.Height - bm.TotalVertical()
	if contentWidth <= 0 {
		contentWidth = area.Width
	}
	if contentHeight <= 0 {
		contentHeight = area.Height
	}

	makePlaceholder := func() layout.LayoutPlan {
		alt := e.Alt
		w, h := e.computeImageDisplaySize(100, 50, contentWidth, contentHeight)
		return layout.LayoutPlan{
			Status:   layout.LayoutFull,
			Consumed: h + bm.TotalVertical(),
			Blocks: []layout.PlacedBlock{{
				X: bm.ContentLeft(), Y: bm.ContentTop(),
				Width:  w,
				Height: h,
				Draw: func(ctx *layout.DrawContext, x, pdfY float64) {
					// Gray background
					ctx.WriteString(fmt.Sprintf("0.94 0.94 0.94 rg %.2f %.2f %.2f %.2f re f\n", x, pdfY-h, w, h))
					// Border
					ctx.WriteString(fmt.Sprintf("0.8 0.8 0.8 RG 0.5 w %.2f %.2f %.2f %.2f re S\n", x, pdfY-h, w, h))
					// Alt text
					if alt != "" {
						fn := "Helvetica"
						ensureFont(ctx, fn)
						ctx.WriteString(fmt.Sprintf("0.5 0.5 0.5 rg BT /%s 8 Tf %.2f %.2f Td (%s) Tj ET\n", fn, x+4, pdfY-h/2-4, escPDF(alt)))
					}
				},
			}},
		}
	}

	if e.Fetcher == nil || e.Src == "" {
		return makePlaceholder()
	}

	data, err := e.Fetcher.Fetch(e.Src)
	if err != nil {
		return makePlaceholder()
	}

	// Detect SVG content and render as vector graphics.
	if isSVGData(data) {
		return e.planSVGLayout(data, contentWidth, contentHeight, bm)
	}

	decoded, err := pdfimage.Load(data)
	if err != nil {
		return makePlaceholder()
	}

	imgW, imgH := e.computeImageDisplaySize(
		float64(decoded.Width), float64(decoded.Height),
		contentWidth, contentHeight,
	)

	// Map object-fit to layout fit mode.
	fit := layout.FitContain
	if e.Style != nil {
		switch e.Style.ObjectFit {
		case "cover":
			fit = layout.FitCover
		case "fill":
			fit = layout.FitFill
		case "none":
			fit = layout.FitNone
		}
	}

	img := &layout.ImageElement{
		Source: data,
		Image: layout.ImageEntry{
			Image: decoded,
		},
		OrigW:  decoded.Width,
		OrigH:  decoded.Height,
		Alt:    e.Alt,
		Width:  imgW,
		Height: imgH,
		Fit:    fit,
	}

	plan := img.PlanLayout(layout.LayoutArea{Width: contentWidth, Height: contentHeight})
	for i := range plan.Blocks {
		plan.Blocks[i].X += bm.ContentLeft()
		plan.Blocks[i].Y += bm.ContentTop()
	}
	plan.Consumed += bm.TotalVertical()
	return plan
}

// computeImageDisplaySize resolves CSS width/height/max-width/max-height for an
// image with the given native dimensions (in points), constrained to the
// available content area.
func (e *ImageElement) computeImageDisplaySize(nativeW, nativeH, contentWidth, contentHeight float64) (float64, float64) {
	if nativeW <= 0 || nativeH <= 0 {
		nativeW, nativeH = 100, 100
	}
	aspect := nativeW / nativeH

	hasW := e.Style != nil && !e.Style.Width.IsAuto() && e.Style.Width.Value > 0
	hasH := e.Style != nil && !e.Style.Height.IsAuto() && e.Style.Height.Value > 0

	w, h := nativeW, nativeH
	if hasW {
		w = e.Style.Width.ToPoints(contentWidth, 12)
	}
	if hasH {
		h = e.Style.Height.ToPoints(contentHeight, 12)
	}

	// Maintain aspect ratio when only one dimension is specified.
	if hasW && !hasH {
		h = w / aspect
	} else if hasH && !hasW {
		w = h * aspect
	}

	// Apply max-width constraint.
	maxW := contentWidth
	if e.Style != nil && !e.Style.MaxWidth.IsAuto() && e.Style.MaxWidth.Value > 0 {
		mw := e.Style.MaxWidth.ToPoints(contentWidth, 12)
		if mw < maxW {
			maxW = mw
		}
	}
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}

	// Apply max-height constraint.
	if e.Style != nil && !e.Style.MaxHeight.IsAuto() && e.Style.MaxHeight.Value > 0 {
		maxH := e.Style.MaxHeight.ToPoints(contentHeight, 12)
		if h > maxH {
			w = w * maxH / h
			h = maxH
		}
	}

	return w, h
}

// isSVGData checks if the data looks like SVG content.
func isSVGData(data []byte) bool {
	header := data
	if len(header) > 512 {
		header = header[:512]
	}
	trimmed := bytes.TrimSpace(header)
	return bytes.HasPrefix(trimmed, []byte("<?xml")) ||
		bytes.HasPrefix(trimmed, []byte("<svg")) ||
		bytes.Contains(header, []byte("<svg"))
}

// planSVGLayout parses and renders SVG data as inline vector PDF content.
func (e *ImageElement) planSVGLayout(data []byte, contentWidth, contentHeight float64, bm layout.BoxModel) layout.LayoutPlan {
	root, err := svg.Parse(data)
	if err != nil {
		return layout.LayoutPlan{Status: layout.LayoutFull}
	}

	// Extract native SVG dimensions.
	svgW, svgH := parseSVGDimensions(root)
	if svgW <= 0 || svgH <= 0 {
		svgW, svgH = 300, 150 // default fallback
	}

	// Use shared sizing logic (respects width/height/max-width/max-height/aspect-ratio).
	displayW, displayH := e.computeImageDisplaySize(svgW, svgH, contentWidth, contentHeight)

	// Render SVG to PDF content stream.
	renderer := svg.NewRenderer(svgW, svgH)
	svgContent := renderer.Render(root)

	scaleX := displayW / svgW
	scaleY := displayH / svgH

	// Handle object-fit for SVG: adjust scale to maintain aspect ratio.
	objectFit := ""
	if e.Style != nil {
		objectFit = e.Style.ObjectFit
	}
	// Center offset for cover/contain positioning.
	offsetX, offsetY := 0.0, 0.0
	switch objectFit {
	case "cover":
		// Scale uniformly using the larger factor; clip the overflow.
		s := math.Max(scaleX, scaleY)
		offsetX = (displayW - svgW*s) / 2
		offsetY = (displayH - svgH*s) / 2
		scaleX, scaleY = s, s
	case "contain", "scale-down":
		// Scale uniformly using the smaller factor; center in the box.
		s := math.Min(scaleX, scaleY)
		offsetX = (displayW - svgW*s) / 2
		offsetY = (displayH - svgH*s) / 2
		scaleX, scaleY = s, s
	case "", "fill":
		// Default: stretch to fill (scaleX/scaleY differ). No offset.
		// But if only one CSS dimension was set, aspect ratio is already
		// preserved by computeImageDisplaySize, so this is fine.
	}
	block := layout.PlacedBlock{
		X:      bm.ContentLeft(),
		Y:      bm.ContentTop(),
		Width:  displayW,
		Height: displayH,
		Draw: func(ctx *layout.DrawContext, x, pdfY float64) {
			// Save state, set clipping rect to prevent overflow.
			ctx.WriteString(fmt.Sprintf("q %.2f %.2f %.2f %.2f re W n\n",
				x, pdfY-displayH, displayW, displayH))
			// Place the SVG in one matrix so scaling, Y-flip, and object-fit
			// offsets are applied consistently.
			ctx.WriteString(fmt.Sprintf("%.4f 0 0 %.4f %.4f %.4f cm\n",
				scaleX, -scaleY, x+offsetX, pdfY-offsetY))
			ctx.WriteString(string(svgContent))
			ctx.WriteString("Q\n")
		},
	}

	return layout.LayoutPlan{
		Status:   layout.LayoutFull,
		Consumed: displayH + bm.TotalVertical(),
		Blocks:   []layout.PlacedBlock{block},
	}
}

// parseSVGDimensions extracts width and height from an SVG root node in points.
func parseSVGDimensions(root *svg.SVGNode) (float64, float64) {
	const pxToPt = 0.75

	w := parseSVGLength(root.Attrs["width"], pxToPt)
	h := parseSVGLength(root.Attrs["height"], pxToPt)
	if w > 0 && h > 0 {
		return w, h
	}

	// Fall back to viewBox.
	if vb, ok := root.Attrs["viewBox"]; ok {
		if _, _, vw, vh, ok := parseSVGViewBox(vb); ok && vw > 0 && vh > 0 {
			return vw * pxToPt, vh * pxToPt
		}
	}
	return w, h
}

func parseSVGViewBox(vb string) (minX, minY, width, height float64, ok bool) {
	parts := strings.Fields(strings.ReplaceAll(vb, ",", " "))
	if len(parts) != 4 {
		return 0, 0, 0, 0, false
	}
	values := [4]float64{}
	for i, part := range parts {
		v, err := strconv.ParseFloat(part, 64)
		if err != nil {
			return 0, 0, 0, 0, false
		}
		values[i] = v
	}
	return values[0], values[1], values[2], values[3], true
}

// parseSVGLength parses a length value like "200", "200px", "10cm", etc. to points.
func parseSVGLength(s string, pxToPt float64) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	// Strip known unit suffixes.
	units := map[string]float64{
		"px": pxToPt,
		"pt": 1,
		"in": 72,
		"cm": 28.3465,
		"mm": 2.83465,
		"em": 12,
	}
	for suffix, factor := range units {
		if strings.HasSuffix(s, suffix) {
			s = strings.TrimSuffix(s, suffix)
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil {
				return 0
			}
			return v * factor
		}
	}
	// No unit: treat as px.
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v * pxToPt
}

// HRElement renders a horizontal rule.
type HRElement struct{ Style *ComputedStyle }

func (e *HRElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	height := 13.0
	block := layout.PlacedBlock{
		X: 0, Y: 0, Width: area.Width, Height: height,
		Draw: func(ctx *layout.DrawContext, x, topY float64) {
			y := topY - 6
			ctx.WriteString(fmt.Sprintf("0.8 0.8 0.8 RG 0.5 w %.2f %.2f m %.2f %.2f l S\n", x, y, x+area.Width, y))
		},
	}
	return layout.LayoutPlan{Status: layout.LayoutFull, Consumed: height, Blocks: []layout.PlacedBlock{block}}
}

type FlexChildElement struct {
	Element layout.Element
	Style   *ComputedStyle
}

// FlexContainerElement renders a flex container.
type FlexContainerElement struct {
	Children []FlexChildElement
	Style    *ComputedStyle
	BoxModel layout.BoxModel
}

func orderedFlexChildren(children []FlexChildElement) []FlexChildElement {
	ordered := append([]FlexChildElement(nil), children...)
	sort.SliceStable(ordered, func(i, j int) bool {
		left := 0
		if ordered[i].Style != nil {
			left = ordered[i].Style.Order
		}
		right := 0
		if ordered[j].Style != nil {
			right = ordered[j].Style.Order
		}
		return left < right
	})
	return ordered
}

func (e *FlexContainerElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	bm := e.BoxModel
	innerWidth := area.Width - bm.TotalHorizontal()
	innerHeight := area.Height - bm.TotalVertical()
	if innerHeight < 0 {
		return layout.LayoutPlan{Status: layout.LayoutNothing}
	}
	consumed := bm.ContentTop()
	var blocks []layout.PlacedBlock

	isRow := e.Style == nil || e.Style.FlexDirection == "" || e.Style.FlexDirection == "row" || e.Style.FlexDirection == "row-reverse"
	children := orderedFlexChildren(e.Children)

	justify := ""
	if e.Style != nil {
		justify = e.Style.JustifyContent
	}

	if isRow {
		gap := 0.0
		if e.Style != nil && e.Style.Gap > 0 {
			gap = e.Style.Gap
		}
		n := len(children)
		totalGap := gap * math.Max(0, float64(n-1))
		availableWidth := innerWidth - totalGap
		if availableWidth < 0 {
			availableWidth = 0
		}

		widths := make([]float64, n)
		basisTotal := 0.0
		totalGrow := 0.0
		for i, child := range children {
			grow := 0.0
			if child.Style != nil && child.Style.FlexGrow > 0 {
				grow = child.Style.FlexGrow
			}
			basis := 0.0
			if child.Style != nil && !child.Style.FlexBasis.IsAuto() && child.Style.FlexBasis.Value > 0 {
				basis = child.Style.FlexBasis.ToPoints(availableWidth, 12)
			} else if child.Style != nil && !child.Style.Width.IsAuto() && child.Style.Width.Value > 0 {
				// Use explicit width (e.g. w-1/3) as basis
				basis = child.Style.Width.ToPoints(innerWidth, 12)
			} else if grow == 0 {
				basis = estimateIntrinsicWidth(child.Element)
			}
			widths[i] = basis
			basisTotal += basis
			totalGrow += grow
		}
		if basisTotal > availableWidth && basisTotal > 0 {
			scale := availableWidth / basisTotal
			for i := range widths {
				widths[i] *= scale
			}
			basisTotal = availableWidth
		}
		remainingWidth := availableWidth - basisTotal
		if remainingWidth < 0 {
			remainingWidth = 0
		}
		if totalGrow > 0 {
			for i, child := range children {
				grow := 0.0
				if child.Style != nil && child.Style.FlexGrow > 0 {
					grow = child.Style.FlexGrow
				}
				if grow > 0 {
					widths[i] += remainingWidth * (grow / totalGrow)
				}
			}
		}
		// Don't distribute extra space equally when no grow — leave it for justify-content

		// Layout each child and record its consumed height
		type childLayout struct {
			blocks   []layout.PlacedBlock
			width    float64
			consumed float64
			overflow layout.Element
			status   layout.LayoutStatus
			style    *ComputedStyle
		}
		layouts := make([]childLayout, n)
		maxH := 0.0
		usedWidth := 0.0
		for i, child := range children {
			plan := child.Element.PlanLayout(layout.LayoutArea{Width: widths[i], Height: innerHeight})
			layouts[i] = childLayout{
				blocks:   plan.Blocks,
				width:    widths[i],
				consumed: plan.Consumed,
				overflow: plan.Overflow,
				status:   plan.Status,
				style:    child.Style,
			}
			usedWidth += widths[i]
			if plan.Consumed > maxH {
				maxH = plan.Consumed
			}
		}

		// Calculate starting X and per-item gap based on justify-content
		freeSpace := innerWidth - usedWidth - totalGap
		if freeSpace < 0 {
			freeSpace = 0
		}
		startX := bm.ContentLeft()
		extraGap := 0.0
		switch justify {
		case "flex-end", "end":
			startX += freeSpace
		case "center":
			startX += freeSpace / 2
		case "space-between":
			if n > 1 {
				extraGap = freeSpace / float64(n-1)
			}
		case "space-around":
			if n > 0 {
				itemGap := freeSpace / float64(n)
				startX += itemGap / 2
				extraGap = itemGap
			}
		case "space-evenly":
			if n > 0 {
				itemGap := freeSpace / float64(n+1)
				startX += itemGap
				extraGap = itemGap
			}
		default: // flex-start or empty
		}

		xOffset := startX
		for i := range layouts {
			cl := &layouts[i]
			for _, b := range cl.blocks {
				b.X += xOffset
				b.Y += consumed
				blocks = append(blocks, b)
			}
			xOffset += cl.width
			if i < n-1 {
				xOffset += gap + extraGap
			}
		}
		consumed += maxH

		var overflowChildren []FlexChildElement
		for i, cl := range layouts {
			switch cl.status {
			case layout.LayoutPartial:
				if cl.overflow != nil {
					overflowChildren = append(overflowChildren, FlexChildElement{
						Element: cl.overflow,
						Style:   cl.style,
					})
				}
			case layout.LayoutNothing:
				overflowChildren = append(overflowChildren, children[i])
			}
		}
		if len(overflowChildren) > 0 {
			if consumed > area.Height {
				consumed = area.Height
			}
			if consumed < 0 {
				consumed = 0
			}
			if bm.Background != nil || bm.BorderTopWidth > 0 || bm.BorderBottomWidth > 0 || bm.BorderLeftWidth > 0 || bm.BorderRightWidth > 0 {
				capturedBm := bm
				capturedW := area.Width
				capturedH := consumed
				bgBlock := layout.PlacedBlock{
					X: 0, Y: 0, Width: capturedW, Height: capturedH,
					Draw: func(ctx *layout.DrawContext, x, topY float64) {
						drawBoxModel(ctx, x, topY, capturedW, capturedH, capturedBm)
					},
				}
				blocks = append([]layout.PlacedBlock{bgBlock}, blocks...)
			}
			return layout.LayoutPlan{
				Status:   layout.LayoutPartial,
				Consumed: consumed,
				Blocks:   blocks,
				Overflow: &FlexContainerElement{
					Children: overflowChildren,
					Style:    e.Style,
					BoxModel: bm,
				},
			}
		}
	} else {
		// Column layout
		avoidBreak := e.Style != nil && e.Style.PageBreakInside == "avoid"
		gap := 0.0
		if e.Style != nil && e.Style.Gap > 0 {
			gap = e.Style.Gap
		}
		remainingHeight := innerHeight
		for i, child := range children {
			if i > 0 && gap > 0 {
				if remainingHeight <= gap {
					if avoidBreak {
						return layout.LayoutPlan{Status: layout.LayoutNothing}
					}
					overflowChildren := append([]FlexChildElement(nil), children[i:]...)
					if consumed > area.Height {
						consumed = area.Height
					}
					return e.buildFlexResult(area.Width, consumed, blocks, overflowChildren)
				}
				consumed += gap
				remainingHeight -= gap
			}
			plan := child.Element.PlanLayout(layout.LayoutArea{Width: innerWidth, Height: remainingHeight})
			if plan.Status == layout.LayoutFull && plan.Consumed > remainingHeight {
				if consumed == bm.ContentTop() || avoidBreak {
					return layout.LayoutPlan{Status: layout.LayoutNothing}
				}
				overflowChildren := append([]FlexChildElement(nil), children[i:]...)
				if consumed > area.Height {
					consumed = area.Height
				}
				return e.buildFlexResult(area.Width, consumed, blocks, overflowChildren)
			}
			switch plan.Status {
			case layout.LayoutFull:
				for _, b := range plan.Blocks {
					b.X += bm.ContentLeft()
					b.Y += consumed
					blocks = append(blocks, b)
				}
				consumed += plan.Consumed
				remainingHeight -= plan.Consumed
			case layout.LayoutPartial:
				if avoidBreak {
					return layout.LayoutPlan{Status: layout.LayoutNothing}
				}
				for _, b := range plan.Blocks {
					b.X += bm.ContentLeft()
					b.Y += consumed
					blocks = append(blocks, b)
				}
				consumed += plan.Consumed
				overflowChildren := []FlexChildElement{{Element: plan.Overflow, Style: child.Style}}
				overflowChildren = append(overflowChildren, children[i+1:]...)
				if consumed > area.Height {
					consumed = area.Height
				}
				return e.buildFlexResult(area.Width, consumed, blocks, overflowChildren)
			case layout.LayoutNothing:
				if consumed == bm.ContentTop() || avoidBreak {
					return layout.LayoutPlan{Status: layout.LayoutNothing}
				}
				overflowChildren := append([]FlexChildElement(nil), children[i:]...)
				if consumed > area.Height {
					consumed = area.Height
				}
				return e.buildFlexResult(area.Width, consumed, blocks, overflowChildren)
			}
		}
	}
	consumed += bm.PaddingBottom + bm.BorderBottomWidth + bm.MarginBottom

	return e.buildFlexResult(area.Width, consumed, blocks, nil)
}

func (e *FlexContainerElement) buildFlexResult(width, consumed float64, blocks []layout.PlacedBlock, overflowChildren []FlexChildElement) layout.LayoutPlan {
	bm := e.BoxModel
	if bm.Background != nil || bm.BorderTopWidth > 0 || bm.BorderBottomWidth > 0 || bm.BorderLeftWidth > 0 || bm.BorderRightWidth > 0 {
		capturedBm := bm
		capturedW := width
		capturedH := consumed
		bgBlock := layout.PlacedBlock{
			X: 0, Y: 0, Width: capturedW, Height: capturedH,
			Draw: func(ctx *layout.DrawContext, x, topY float64) {
				drawBoxModel(ctx, x, topY, capturedW, capturedH, capturedBm)
			},
		}
		blocks = append([]layout.PlacedBlock{bgBlock}, blocks...)
	}
	blocks = wrapBlocksWithTransform(e.Style, blocks, width, consumed)

	if len(overflowChildren) > 0 {
		overflowFlex := &FlexContainerElement{
			Children: overflowChildren,
			Style:    e.Style,
			BoxModel: bm,
		}
		overflowFlex.BoxModel.MarginTop = 0
		overflowFlex.BoxModel.BorderTopWidth = 0
		overflowFlex.BoxModel.PaddingTop = 0

		return layout.LayoutPlan{
			Status:   layout.LayoutPartial,
			Consumed: consumed,
			Blocks:   blocks,
			Overflow: overflowFlex,
		}
	}

	return layout.LayoutPlan{Status: layout.LayoutFull, Consumed: consumed, Blocks: blocks}
}

// GridContainerElement renders a grid container.
type GridContainerElement struct {
	Children []layout.Element
	Style    *ComputedStyle
	BoxModel layout.BoxModel
	Columns  []GridTrack
	Rows     []GridTrack
}

type GridTrack struct {
	Size CSSLength
	Fr   float64
	Auto bool
}

func (e *GridContainerElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	bm := e.BoxModel
	innerWidth := area.Width - bm.TotalHorizontal()
	if innerWidth < 0 {
		return layout.LayoutPlan{Status: layout.LayoutNothing}
	}
	innerHeight := area.Height - bm.TotalVertical()
	if innerHeight < 0 {
		return layout.LayoutPlan{Status: layout.LayoutNothing}
	}
	cols := len(e.Columns)
	if cols == 0 {
		cols = 1
	}
	gap := 0.0
	if e.Style != nil && e.Style.Gap > 0 {
		gap = e.Style.Gap
	}
	totalGap := gap * math.Max(0, float64(cols-1))
	trackWidths := resolveGridTrackWidths(e.Columns, innerWidth-totalGap)
	consumed := bm.ContentTop()
	remainingHeight := innerHeight
	var blocks []layout.PlacedBlock
	col := 0
	rowH := 0.0
	xOffset := 0.0

	for i, child := range e.Children {
		colWidth := trackWidths[col]
		plan := child.PlanLayout(layout.LayoutArea{Width: colWidth, Height: remainingHeight})
		if plan.Status == layout.LayoutFull && plan.Consumed > remainingHeight {
			overflowChildren := append([]layout.Element(nil), e.Children[i:]...)
			if consumed == bm.ContentTop() && len(blocks) == 0 {
				return layout.LayoutPlan{Status: layout.LayoutNothing}
			}
			if consumed > area.Height {
				consumed = area.Height
			}
			return layout.LayoutPlan{
				Status:   layout.LayoutPartial,
				Consumed: consumed + bm.PaddingBottom + bm.BorderBottomWidth + bm.MarginBottom,
				Blocks:   blocks,
				Overflow: &GridContainerElement{
					Children: overflowChildren,
					Style:    e.Style,
					BoxModel: bm,
					Columns:  e.Columns,
					Rows:     e.Rows,
				},
			}
		}
		for _, b := range plan.Blocks {
			b.X += bm.ContentLeft() + xOffset
			b.Y += consumed
			blocks = append(blocks, b)
		}
		if plan.Consumed > rowH {
			rowH = plan.Consumed
		}
		if plan.Status == layout.LayoutPartial || plan.Status == layout.LayoutNothing {
			var overflowChildren []layout.Element
			if plan.Status == layout.LayoutPartial && plan.Overflow != nil {
				overflowChildren = append(overflowChildren, plan.Overflow)
			} else {
				overflowChildren = append(overflowChildren, child)
			}
			overflowChildren = append(overflowChildren, e.Children[i+1:]...)
			if consumed == bm.ContentTop() && len(blocks) == 0 {
				return layout.LayoutPlan{Status: layout.LayoutNothing}
			}
			consumed += rowH
			if consumed > area.Height {
				consumed = area.Height
			}
			return layout.LayoutPlan{
				Status:   layout.LayoutPartial,
				Consumed: consumed + bm.PaddingBottom + bm.BorderBottomWidth + bm.MarginBottom,
				Blocks:   blocks,
				Overflow: &GridContainerElement{
					Children: overflowChildren,
					Style:    e.Style,
					BoxModel: bm,
					Columns:  e.Columns,
					Rows:     e.Rows,
				},
			}
		}
		col++
		if col < cols {
			xOffset += colWidth + gap
		}
		if col >= cols {
			col = 0
			xOffset = 0
			consumed += rowH
			remainingHeight -= rowH
			if len(e.Rows) == 0 {
				if i < len(e.Children)-1 {
					if remainingHeight <= gap {
						overflowChildren := append([]layout.Element(nil), e.Children[i+1:]...)
						if consumed > area.Height {
							consumed = area.Height
						}
						return layout.LayoutPlan{
							Status:   layout.LayoutPartial,
							Consumed: consumed + bm.PaddingBottom + bm.BorderBottomWidth + bm.MarginBottom,
							Blocks:   blocks,
							Overflow: &GridContainerElement{
								Children: overflowChildren,
								Style:    e.Style,
								BoxModel: bm,
								Columns:  e.Columns,
								Rows:     e.Rows,
							},
						}
					}
				}
				consumed += gap
				remainingHeight -= gap
			}
			rowH = 0
		}
	}
	if col > 0 {
		consumed += rowH
	}
	consumed += bm.PaddingBottom + bm.BorderBottomWidth + bm.MarginBottom
	return layout.LayoutPlan{Status: layout.LayoutFull, Consumed: consumed, Blocks: blocks}
}

func resolveGridTrackWidths(columns []GridTrack, availableWidth float64) []float64 {
	if len(columns) == 0 {
		return []float64{availableWidth}
	}
	if availableWidth < 0 {
		availableWidth = 0
	}
	widths := make([]float64, len(columns))
	fixed := 0.0
	totalFr := 0.0
	autoCount := 0
	for i, col := range columns {
		switch {
		case col.Fr > 0:
			totalFr += col.Fr
		case col.Auto:
			autoCount++
		default:
			w := col.Size.ToPoints(availableWidth, 12)
			widths[i] = w
			fixed += w
		}
	}
	remaining := availableWidth - fixed
	if remaining < 0 {
		remaining = 0
	}
	if totalFr > 0 {
		for i, col := range columns {
			if col.Fr > 0 {
				widths[i] = remaining * (col.Fr / totalFr)
			}
		}
		return widths
	}
	if autoCount > 0 {
		autoWidth := remaining / float64(autoCount)
		for i, col := range columns {
			if col.Auto {
				widths[i] = autoWidth
			}
		}
		return widths
	}
	each := availableWidth / float64(len(columns))
	for i := range widths {
		widths[i] = each
	}
	return widths
}

// ---------------------------------------------------------------------------
// Text wrapping
// ---------------------------------------------------------------------------

type wrappedLine struct {
	runs  []layout.TextRun
	width float64
	brk   bool // line ended with an explicit line break
}

type cr struct {
	ch  rune
	run layout.TextRun
}

func wrapRuns(runs []layout.TextRun, maxWidth, defaultFontSize float64) []wrappedLine {
	if maxWidth <= 0 {
		maxWidth = defaultFontSize
	}

	// Flatten all runs into chars with style info
	var chars []cr
	for _, r := range runs {
		for _, ch := range r.Text {
			chars = append(chars, cr{ch, r})
		}
	}
	if len(chars) == 0 {
		return nil
	}

	// Split into words and explicit whitespace runs so we preserve
	// intentional multi-space gaps from utilities like Tailwind's space-x-*.
	type segment struct {
		chars     []cr
		width     float64
		space     bool
		breakLine bool
	}
	var segments []segment
	var cur []cr
	spaceRun := false
	flush := func() {
		if len(cur) == 0 {
			return
		}
		segments = append(segments, segment{
			chars: append([]cr(nil), cur...),
			width: measureCR(cur),
			space: spaceRun,
		})
		cur = nil
	}
	for _, c := range chars {
		switch c.ch {
		case '\n':
			flush()
			segments = append(segments, segment{breakLine: true})
			spaceRun = false
			continue
		case ' ', '\t':
			if !spaceRun {
				flush()
				spaceRun = true
			}
			if c.ch == '\t' {
				for i := 0; i < 4; i++ {
					cur = append(cur, cr{' ', c.run})
				}
			} else {
				cur = append(cur, c)
			}
			continue
		}
		if spaceRun {
			flush()
			spaceRun = false
		}
		cur = append(cur, c)
	}
	flush()
	if len(segments) == 0 {
		return nil
	}

	var lines []wrappedLine
	var lineChars []cr
	lineW := 0.0

	trimTrailingWhitespace := func() {
		for len(lineChars) > 0 {
			last := lineChars[len(lineChars)-1]
			if last.ch != ' ' && last.ch != '\t' {
				break
			}
			if last.run.FontFace != nil {
				lineW -= charWidthWithFace(last.ch, last.run.FontSize, last.run.FontFace)
			} else {
				lineW -= charWidth(last.ch, last.run.FontSize, last.run.Bold, last.run.FontName)
			}
			lineChars = lineChars[:len(lineChars)-1]
		}
		if lineW < 0 {
			lineW = 0
		}
	}
	flushLine := func(forceBlank bool) {
		trimTrailingWhitespace()
		if len(lineChars) > 0 {
			lines = append(lines, buildLine(lineChars, lineW))
		} else if forceBlank {
			lines = append(lines, wrappedLine{})
		}
		lineChars = nil
		lineW = 0
	}

	for _, seg := range segments {
		if seg.breakLine {
			flushLine(true)
			if len(lines) > 0 {
				lines[len(lines)-1].brk = true
			}
			continue
		}
		if seg.space {
			if len(lineChars) == 0 {
				continue
			}
			if lineW+seg.width > maxWidth {
				flushLine(false)
				continue
			}
			lineChars = append(lineChars, seg.chars...)
			lineW += seg.width
			continue
		}
		if len(lineChars) > 0 && lineW+seg.width > maxWidth {
			flushLine(false)
		}
		if seg.width > maxWidth {
			wordChars := seg.chars
			for len(wordChars) > 0 {
				chunk, chunkW, rest := takeCharsFitting(wordChars, maxWidth-lineW)
				if len(chunk) == 0 {
					chunk, chunkW, rest = takeCharsFitting(wordChars, maxWidth)
				}
				lineChars = append(lineChars, chunk...)
				lineW += chunkW
				wordChars = rest
				if len(wordChars) > 0 {
					flushLine(false)
				}
			}
			continue
		}
		lineChars = append(lineChars, seg.chars...)
		lineW += seg.width
	}
	if len(lineChars) > 0 {
		flushLine(false)
	}
	return lines
}

// unused type kept for compatibility
type charRun = cr

func measureCR(chars []cr) float64 {
	w := 0.0
	for i := 0; i < len(chars); i++ {
		c := chars[i]
		// Non-ASCII text in an embedded face is measured as a shaped cluster
		// run so the width matches what is actually drawn (GSUB/GPOS
		// substitutions and mark positioning change advances).
		if c.run.FontFace != nil && c.ch > 127 {
			j := i
			var sb strings.Builder
			for j < len(chars) && chars[j].run.FontFace == c.run.FontFace && chars[j].run.FontSize == c.run.FontSize {
				sb.WriteRune(chars[j].ch)
				j++
			}
			w += measureStrWithFace(sb.String(), c.run.FontSize, c.run.FontFace)
			i = j - 1
			continue
		}
		if c.run.FontFace != nil {
			w += charWidthWithFace(c.ch, c.run.FontSize, c.run.FontFace)
		} else {
			w += charWidth(c.ch, c.run.FontSize, c.run.Bold, c.run.FontName)
		}
	}
	return w
}

func takeCharsFitting(chars []cr, maxWidth float64) ([]cr, float64, []cr) {
	if len(chars) == 0 {
		return nil, 0, nil
	}

	charW := func(c cr) float64 {
		if c.run.FontFace != nil {
			return charWidthWithFace(c.ch, c.run.FontSize, c.run.FontFace)
		}
		return charWidth(c.ch, c.run.FontSize, c.run.Bold, c.run.FontName)
	}

	width := 0.0
	idx := 0
	for idx < len(chars) {
		chW := charW(chars[idx])
		if idx > 0 && width+chW > maxWidth {
			break
		}
		width += chW
		idx++
	}
	if idx == 0 {
		idx = 1
		width = charW(chars[0])
	}

	return chars[:idx], width, chars[idx:]
}

func tableColumnCount(rows []TableRow) int {
	_, n := placeTableCells(rows)
	return n
}

func resolveTableColumnWidths(tableWidth float64, rows []TableRow, cellPad, defaultFontSize float64) []float64 {
	numCols := tableColumnCount(rows)
	if numCols == 0 {
		return nil
	}

	minWidths := make([]float64, numCols)
	prefWidths := make([]float64, numCols)
	stretchWeights := tableColumnStretchWeights(rows, numCols)

	grid, _ := placeTableCells(rows)
	for _, cells := range grid {
		for _, pc := range cells {
			cell, colIdx, span := pc.cell, pc.col, pc.colspan
			minW, prefW := measureRunsForColumnSizing(cell.Runs, defaultFontSize)
			minW += cellPad * 2
			prefW += cellPad * 2

			if span == 1 {
				if minW > minWidths[colIdx] {
					minWidths[colIdx] = minW
				}
				if prefW > prefWidths[colIdx] {
					prefWidths[colIdx] = prefW
				}
			} else {
				perMin := minW / float64(span)
				perPref := prefW / float64(span)
				for i := 0; i < span && colIdx+i < numCols; i++ {
					if perMin > minWidths[colIdx+i] {
						minWidths[colIdx+i] = perMin
					}
					if perPref > prefWidths[colIdx+i] {
						prefWidths[colIdx+i] = perPref
					}
				}
			}
		}
	}

	for i := range minWidths {
		if prefWidths[i] < minWidths[i] {
			prefWidths[i] = minWidths[i]
		}
	}

	sumMin := sumFloat64s(minWidths)
	sumPref := sumFloat64s(prefWidths)
	if tableWidth <= 0 {
		return make([]float64, numCols)
	}

	widths := make([]float64, numCols)
	switch {
	case sumPref <= tableWidth:
		copy(widths, prefWidths)
		extra := tableWidth - sumPref
		if extra > 0 {
			totalWeight := sumFloat64s(stretchWeights)
			if totalWeight == 0 {
				totalWeight = float64(numCols)
			}
			for i := range widths {
				weight := stretchWeights[i]
				if weight == 0 {
					if sumFloat64s(stretchWeights) == 0 {
						weight = 1
					} else {
						continue
					}
				}
				widths[i] += extra * (weight / totalWeight)
			}
		}
	case sumMin >= tableWidth:
		scale := tableWidth / sumMin
		for i := range widths {
			widths[i] = minWidths[i] * scale
		}
	default:
		copy(widths, minWidths)
		extra := tableWidth - sumMin
		flexTotal := 0.0
		for i := range widths {
			flexTotal += (prefWidths[i] - minWidths[i]) * maxFloat64(stretchWeights[i], 0)
		}
		if flexTotal == 0 {
			flexTotal = float64(numCols)
		}
		for i := range widths {
			flex := (prefWidths[i] - minWidths[i]) * maxFloat64(stretchWeights[i], 0)
			if flex == 0 {
				if flexTotal == float64(numCols) {
					flex = 1
				} else {
					continue
				}
			}
			widths[i] += extra * (flex / flexTotal)
		}
	}

	return widths
}

func tableColumnStretchWeights(rows []TableRow, numCols int) []float64 {
	weights := make([]float64, numCols)
	for i := range weights {
		weights[i] = 1
	}

	colIdxs := make([]int, numCols)
	grid, _ := placeTableCells(rows)
	for _, cells := range grid {
		for _, pc := range cells {
			cell, colIdx, span := pc.cell, pc.col, pc.colspan
			weight := tableCellStretchWeight(cell)
			for i := 0; i < span && colIdx+i < numCols; i++ {
				if colIdxs[colIdx+i] == 0 || weight > weights[colIdx+i] {
					weights[colIdx+i] = weight
				}
				colIdxs[colIdx+i]++
			}
		}
	}
	return weights
}

func tableCellStretchWeight(cell TableCell) float64 {
	align := "left"
	if cell.Style != nil && cell.Style.TextAlign != "" {
		align = cell.Style.TextAlign
	}

	switch align {
	case "left", "justify", "start", "":
		return 1
	case "center":
		return 0.15
	case "right", "end":
		return 0.05
	default:
		return 1
	}
}

func measureRunsForColumnSizing(runs []layout.TextRun, defaultFontSize float64) (minWidth, prefWidth float64) {
	lineWidth := 0.0
	tokenWidth := 0.0

	flushToken := func() {
		if tokenWidth > minWidth {
			minWidth = tokenWidth
		}
		tokenWidth = 0
	}
	flushLine := func() {
		if lineWidth > prefWidth {
			prefWidth = lineWidth
		}
		lineWidth = 0
	}

	for _, run := range runs {
		fontSize := run.FontSize
		if fontSize <= 0 {
			fontSize = defaultFontSize
		}
		for _, ch := range run.Text {
			switch ch {
			case '\n':
				flushToken()
				flushLine()
			case ' ', '\t':
				flushToken()
				lineWidth += fontSize * 0.25
			default:
				var chWidth float64
				if run.FontFace != nil {
					chWidth = charWidthWithFace(ch, fontSize, run.FontFace)
				} else {
					chWidth = charWidth(ch, fontSize, run.Bold, run.FontName)
				}
				tokenWidth += chWidth
				lineWidth += chWidth
			}
		}
	}

	flushToken()
	flushLine()
	return minWidth, prefWidth
}

func sumColumnWidths(widths []float64, start, span int) float64 {
	total := 0.0
	for i := 0; i < span && start+i < len(widths); i++ {
		total += widths[start+i]
	}
	return total
}

func sumFloat64s(values []float64) float64 {
	total := 0.0
	for _, v := range values {
		total += v
	}
	return total
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxFloat64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func estimateIntrinsicWidth(el layout.Element) float64 {
	switch v := el.(type) {
	case *ParagraphElement:
		return measureRunsForIntrinsicWidth(v.Runs, v.Style)
	case *HeadingElement:
		return measureRunsForIntrinsicWidth(v.Runs, v.Style)
	case *DivElement:
		maxW := 0.0
		for _, child := range v.Children {
			if w := estimateIntrinsicWidth(child); w > maxW {
				maxW = w
			}
		}
		return maxW + v.BoxModel.TotalHorizontal()
	case *FlexContainerElement:
		totalW := v.BoxModel.TotalHorizontal()
		gap := 0.0
		if v.Style != nil && v.Style.Gap > 0 {
			gap = v.Style.Gap
		}
		isRow := v.Style == nil || v.Style.FlexDirection == "" || v.Style.FlexDirection == "row" || v.Style.FlexDirection == "row-reverse"
		if isRow {
			for i, child := range v.Children {
				totalW += estimateIntrinsicWidth(child.Element)
				if i > 0 {
					totalW += gap
				}
			}
			return totalW
		}
		maxW := 0.0
		for _, child := range v.Children {
			if w := estimateIntrinsicWidth(child.Element); w > maxW {
				maxW = w
			}
		}
		return maxW + totalW
	case *GridContainerElement:
		maxW := 0.0
		for _, child := range v.Children {
			if w := estimateIntrinsicWidth(child); w > maxW {
				maxW = w
			}
		}
		return maxW + v.BoxModel.TotalHorizontal()
	case *ImageElement:
		if v.Style != nil && !v.Style.Width.IsAuto() && v.Style.Width.Value > 0 {
			return v.Style.Width.ToPoints(0, 12) + v.BoxModel.TotalHorizontal()
		}
		return 100 + v.BoxModel.TotalHorizontal()
	case *InlineBoxElement:
		return measureRunsForIntrinsicWidth(v.Runs, v.Style) + v.BoxModel.TotalHorizontal()
	default:
		return 0
	}
}

func measureRunsForIntrinsicWidth(runs []layout.TextRun, style *ComputedStyle) float64 {
	maxLine := 0.0
	lineWidth := 0.0
	defaultFontSize := 12.0
	if style != nil && style.FontSize > 0 {
		defaultFontSize = style.FontSize
	}

	for _, run := range runs {
		fs := run.FontSize
		if fs <= 0 {
			fs = defaultFontSize
		}
		for _, ch := range run.Text {
			if ch == '\n' {
				if lineWidth > maxLine {
					maxLine = lineWidth
				}
				lineWidth = 0
				continue
			}
			if run.FontFace != nil {
				lineWidth += charWidthWithFace(ch, fs, run.FontFace)
			} else {
				lineWidth += charWidth(ch, fs, run.Bold, run.FontName)
			}
		}
	}
	if lineWidth > maxLine {
		maxLine = lineWidth
	}
	if maxLine == 0 {
		return 0
	}
	return maxLine*1.25 + 10
}

func buildLine(chars []cr, width float64) wrappedLine {
	var runs []layout.TextRun
	var cur strings.Builder
	var curRun layout.TextRun
	first := true

	flush := func() {
		if cur.Len() > 0 {
			r := curRun
			r.Text = cur.String()
			runs = append(runs, r)
			cur.Reset()
		}
	}

	for _, c := range chars {
		r := c.run
		r.Text = ""
		if first {
			curRun = r
			first = false
		} else if r.FontName != curRun.FontName || r.FontSize != curRun.FontSize ||
			r.Bold != curRun.Bold || r.Italic != curRun.Italic ||
			r.Color != curRun.Color || r.Underline != curRun.Underline ||
			r.Strike != curRun.Strike || r.Link != curRun.Link {
			flush()
			curRun = r
		}
		cur.WriteRune(c.ch)
	}
	flush()
	return wrappedLine{runs: runs, width: width}
}

// ---------------------------------------------------------------------------
// Character width using Helvetica metrics
// ---------------------------------------------------------------------------

// charWidthWithFace returns the width of a single character in points using
// actual font metrics when a FontFace is available.
func charWidthWithFace(ch rune, fontSize float64, face pdffont.Face) float64 {
	if face == nil {
		return charWidth(ch, fontSize, false, "")
	}
	upem := face.UnitsPerEm()
	if upem <= 0 {
		return charWidth(ch, fontSize, false, "")
	}
	gid := face.GlyphIndex(ch)
	adv := face.GlyphAdvance(gid)
	if adv == 0 {
		return charWidth(ch, fontSize, false, "")
	}
	return fontSize * float64(adv) / float64(upem)
}

// charWidth returns the width of a single character in points.
func charWidth(ch rune, fontSize float64, bold bool, fontName string) float64 {
	if fontSize <= 0 {
		fontSize = 12
	}
	if fontName == "Courier" || strings.HasPrefix(fontName, "Courier") {
		return fontSize * 0.6
	}
	// Use Helvetica widths (in 1000 units/em)
	var w int
	if bold {
		w = helveticaBoldWidth(ch)
	} else {
		w = helveticaWidth(ch)
	}
	if w == 0 {
		w = 500 // fallback
	}
	return fontSize * float64(w) / 1000.0
}

// helveticaWidth returns the width of a rune in Helvetica (1000 units/em).
func helveticaWidth(r rune) int {
	if r < 256 {
		return helveticaWidths[r]
	}
	// Common Unicode → approximate width
	switch r {
	case 0x2022: // bullet •
		return 350
	case 0x2013: // en dash –
		return 556
	case 0x2014: // em dash —
		return 1000
	case 0x2018, 0x2019: // ' '
		return 222
	case 0x201C, 0x201D: // " "
		return 333
	case 0x2026: // …
		return 1000
	case 0x20AC: // €
		return 556
	}
	return 500
}

func helveticaBoldWidth(r rune) int {
	if r < 256 {
		return helveticaBoldWidths[r]
	}
	w := helveticaWidth(r)
	return w * 107 / 100
}

// Helvetica width table (WinAnsiEncoding, 1000 units/em)
var helveticaWidths = [256]int{
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	278, 278, 355, 556, 556, 889, 667, 191,
	333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556,
	278, 278, 584, 584, 584, 556,
	1015,
	667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611,
	278, 278, 278, 469, 556, 333,
	556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500,
	334, 260, 334, 584, 0,
	556, 0, 222, 556, 333, 1000, 556, 556, 333, 1000, 667, 333, 1000, 0, 611, 0,
	0, 333, 333, 500, 500, 350, 556, 1000, 333, 1000, 500, 333, 944, 0, 500, 667,
	278, 333, 556, 556, 556, 556, 260, 556, 333, 737, 370, 556, 584, 333, 737, 333,
	400, 584, 333, 333, 333, 556, 537, 278, 333, 333, 365, 556, 834, 834, 834, 611,
	667, 667, 667, 667, 667, 667, 1000, 722, 667, 667, 667, 667, 278, 278, 278, 278,
	722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611,
	556, 556, 556, 556, 556, 556, 889, 500, 556, 556, 556, 556, 278, 278, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 584, 611, 556, 556, 556, 556, 500, 556, 500,
}

var helveticaBoldWidths = [256]int{
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	278, 333, 474, 556, 556, 889, 722, 238,
	333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556,
	333, 333, 584, 584, 584, 611,
	975,
	722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611,
	333, 278, 333, 584, 556, 333,
	556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611,
	611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500,
	389, 280, 389, 584, 0,
	556, 0, 278, 556, 500, 1000, 556, 556, 333, 1000, 667, 333, 1000, 0, 611, 0,
	0, 333, 333, 556, 556, 350, 556, 1000, 333, 1000, 556, 333, 944, 0, 500, 667,
	278, 333, 556, 556, 556, 556, 280, 556, 333, 737, 370, 556, 584, 333, 737, 333,
	400, 584, 333, 333, 333, 611, 556, 278, 333, 333, 365, 556, 834, 834, 834, 611,
	722, 722, 722, 722, 722, 722, 1000, 722, 667, 667, 667, 667, 278, 278, 278, 278,
	722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611,
	556, 556, 556, 556, 556, 556, 889, 556, 556, 556, 556, 556, 278, 278, 278, 278,
	611, 611, 611, 611, 611, 611, 611, 584, 611, 611, 611, 611, 611, 556, 611, 556,
}

// ---------------------------------------------------------------------------
// Rendering helpers
// ---------------------------------------------------------------------------

func makeParagraphBlock(lines []wrappedLine, totalHeight, blockWidth, lineHeight, fontSize float64, bm layout.BoxModel, style *ComputedStyle) layout.PlacedBlock {
	cLines := lines
	cBm := bm
	cLH := lineHeight
	cFS := fontSize
	cStyle := style
	cW := blockWidth
	contentWidth := blockWidth - bm.TotalHorizontal()
	if contentWidth <= 0 {
		contentWidth = blockWidth
	}

	return layout.PlacedBlock{
		X: 0, Y: 0, Width: blockWidth, Height: totalHeight, Tag: "P",
		Draw: func(ctx *layout.DrawContext, x, topY float64) {
			drawBoxModel(ctx, x, topY, cW, totalHeight, cBm)

			textX := x + cBm.ContentLeft()
			textY := topY - cBm.ContentTop() - cFS

			color := [3]float64{0.2, 0.2, 0.2}
			if cStyle != nil {
				color = cStyle.Color
			}

			for _, line := range cLines {
				lineX := textX
				if cStyle != nil {
					switch cStyle.TextAlign {
					case "center":
						lineX = textX + (contentWidth-line.width)/2
					case "right":
						lineX = textX + contentWidth - line.width
					}
					if lineX < textX {
						lineX = textX
					}
				}
				for _, run := range line.runs {
					fs := run.FontSize
					if fs <= 0 {
						fs = cFS
					}
					lineX += drawStyledRun(ctx, run, color, lineX, textY, textY+fs)
				}
				textY -= cLH
			}
		},
	}
}

func drawStyledRun(ctx *layout.DrawContext, run layout.TextRun, defaultColor [3]float64, x, baselineY, lineTopY float64) float64 {
	fs := run.FontSize
	if fs <= 0 {
		fs = 12
	}
	fontName := resolveFontName(fs, run.Bold, run.Italic)
	text := run.Text
	if run.FontFace != nil {
		fontName = run.FontName
		if strings.TrimSpace(fontName) == "" {
			fontName = run.FontFace.PostScriptName()
		}
	}
	color := defaultColor
	if run.Color != ([3]float64{}) {
		color = run.Color
	}

	if run.FontFace != nil {
		if shapedFont, glyphs, ok := layout.PrepareShapedText(ctx, fontName, run.Bold, run.Italic, run.FontFace, text, fs); ok {
			ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg\n", color[0], color[1], color[2]))
			layout.WriteShapedGlyphs(ctx, shapedFont, fs, glyphs, x, baselineY)
			width := shapedGlyphsWidth(glyphs)
			if run.Link != "" && width > 0 {
				ctx.AddLink(x, lineTopY-fs, x+width, lineTopY, run.Link)
			}
			return width
		}
	}

	fn, operand := layout.PrepareTextOperand(ctx, fontName, run.Bold, run.Italic, run.FontFace, text)
	ctx.WriteString(fmt.Sprintf("BT\n/%s %.1f Tf\n%.3f %.3f %.3f rg\n%.2f %.2f Td\n%s Tj\nET\n",
		fn, fs, color[0], color[1], color[2], x, baselineY, operand))

	width := measureStr(run.Text, fs, run.Bold, run.FontName)
	if run.FontFace != nil {
		width = measureStrWithFace(run.Text, fs, run.FontFace)
	}
	if run.Link != "" && width > 0 {
		ctx.AddLink(x, lineTopY-fs, x+width, lineTopY, run.Link)
	}
	return width
}

func shapedGlyphsWidth(glyphs []layout.PositionedGlyph) float64 {
	width := 0.0
	for _, glyph := range glyphs {
		width += glyph.XAdvance
	}
	return width
}

func wrapBlocksWithTransform(style *ComputedStyle, blocks []layout.PlacedBlock, width, height float64) []layout.PlacedBlock {
	if style == nil || strings.TrimSpace(style.Transform) == "" || len(blocks) == 0 {
		return blocks
	}
	a, b, c, d, ok := parseTransformMatrix(style.Transform)
	if !ok {
		return blocks
	}
	start := layout.PlacedBlock{
		X: 0, Y: 0, Width: width, Height: height,
		Draw: func(ctx *layout.DrawContext, x, topY float64) {
			cx, cy := resolveTransformOrigin(style.TransformOrigin, x, topY, width, height)
			ctx.WriteString(fmt.Sprintf("q 1 0 0 1 %.2f %.2f cm %.6f %.6f %.6f %.6f 0 0 cm 1 0 0 1 %.2f %.2f cm\n",
				cx, cy, a, b, c, d, -cx, -cy))
		},
	}
	end := layout.PlacedBlock{
		X: 0, Y: 0, Width: width, Height: height,
		Draw: func(ctx *layout.DrawContext, x, topY float64) {
			ctx.WriteString("Q\n")
		},
	}
	out := make([]layout.PlacedBlock, 0, len(blocks)+2)
	out = append(out, start)
	out = append(out, blocks...)
	out = append(out, end)
	return out
}

func parseTransformMatrix(value string) (float64, float64, float64, float64, bool) {
	value = strings.TrimSpace(value)
	if value == "" || value == "none" {
		return 0, 0, 0, 0, false
	}
	a, b, c, d := 1.0, 0.0, 0.0, 1.0
	for _, fn := range splitCSSValues(value) {
		name, args, ok := splitCSSFunction(fn)
		if !ok {
			continue
		}
		switch name {
		case "rotate":
			deg, ok := parseAngleDegrees(args)
			if !ok {
				continue
			}
			rad := deg * math.Pi / 180
			ra, rb, rc, rd := math.Cos(rad), math.Sin(rad), -math.Sin(rad), math.Cos(rad)
			a, b, c, d = multiply2DMatrix(a, b, c, d, ra, rb, rc, rd)
		case "scalex":
			sx, ok := parseFloatToken(args)
			if !ok {
				continue
			}
			a, b, c, d = multiply2DMatrix(a, b, c, d, sx, 0, 0, 1)
		case "scaley":
			sy, ok := parseFloatToken(args)
			if !ok {
				continue
			}
			a, b, c, d = multiply2DMatrix(a, b, c, d, 1, 0, 0, sy)
		case "scale":
			parts := splitCSSValues(args)
			if len(parts) == 0 {
				continue
			}
			sx, ok := parseFloatToken(parts[0])
			if !ok {
				continue
			}
			sy := sx
			if len(parts) > 1 {
				if v, ok := parseFloatToken(parts[1]); ok {
					sy = v
				}
			}
			a, b, c, d = multiply2DMatrix(a, b, c, d, sx, 0, 0, sy)
		}
	}
	return a, b, c, d, true
}

func splitCSSFunction(value string) (string, string, bool) {
	value = strings.TrimSpace(value)
	open := strings.IndexByte(value, '(')
	close := strings.LastIndexByte(value, ')')
	if open <= 0 || close <= open {
		return "", "", false
	}
	return strings.ToLower(strings.TrimSpace(value[:open])), strings.TrimSpace(value[open+1 : close]), true
}

func parseAngleDegrees(value string) (float64, bool) {
	value = strings.TrimSpace(strings.ToLower(value))
	switch {
	case strings.HasSuffix(value, "deg"):
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(value, "deg")), 64)
		return v, err == nil
	case strings.HasSuffix(value, "rad"):
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(value, "rad")), 64)
		if err != nil {
			return 0, false
		}
		return v * 180 / math.Pi, true
	default:
		v, err := strconv.ParseFloat(value, 64)
		return v, err == nil
	}
}

func parseFloatToken(value string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return v, err == nil
}

func multiply2DMatrix(a1, b1, c1, d1, a2, b2, c2, d2 float64) (float64, float64, float64, float64) {
	return a1*a2 + c1*b2, b1*a2 + d1*b2, a1*c2 + c1*d2, b1*c2 + d1*d2
}

func resolveTransformOrigin(origin string, x, topY, width, height float64) (float64, float64) {
	if strings.TrimSpace(origin) == "" {
		origin = "center"
	}
	cx := x + width/2
	cy := topY - height/2
	parts := splitCSSValues(strings.ToLower(strings.TrimSpace(origin)))
	if len(parts) == 0 {
		return cx, cy
	}
	resolveAxis := func(token string, start, size float64, vertical bool) float64 {
		switch token {
		case "left", "top":
			return start
		case "right":
			return start + size
		case "bottom":
			return start - size
		case "center":
			if vertical {
				return start - size/2
			}
			return start + size/2
		default:
			l := parseLength(token)
			if l.Unit != "" || l.Value != 0 {
				offset := l.ToPoints(size, 12)
				if vertical {
					return start - offset
				}
				return start + offset
			}
			if vertical {
				return start - size/2
			}
			return start + size/2
		}
	}
	cx = resolveAxis(parts[0], x, width, false)
	if len(parts) > 1 {
		cy = resolveAxis(parts[1], topY, height, true)
	}
	return cx, cy
}

func drawTextRuns(ctx *layout.DrawContext, runs []layout.TextRun, x, topY, fontSize, lineHeight float64) {
	color := [3]float64{0.2, 0.2, 0.2}
	curX := x
	for _, run := range runs {
		if run.Text == "" {
			continue
		}
		runFS := run.FontSize
		if runFS <= 0 {
			runFS = fontSize
		}
		curX += drawStyledRun(ctx, run, color, curX, topY-runFS, topY)
	}
	_ = lineHeight
}

func resolveFontName(_ float64, bold, italic bool) string {
	switch {
	case bold && italic:
		return "Helvetica-BoldOblique"
	case bold:
		return "Helvetica-Bold"
	case italic:
		return "Helvetica-Oblique"
	default:
		return "Helvetica"
	}
}

func ensureFont(ctx *layout.DrawContext, fontName string) {
	if _, ok := ctx.Fonts[fontName]; !ok {
		ctx.Fonts[fontName] = layout.FontEntry{PDFName: fontName, Name: fontName}
	}
}

func measureStr(s string, fontSize float64, bold bool, fontName string) float64 {
	w := 0.0
	for _, ch := range s {
		w += charWidth(ch, fontSize, bold, fontName)
	}
	return w
}

// measureStrWithFace measures string width using real font metrics.
func measureStrWithFace(s string, fontSize float64, face pdffont.Face) float64 {
	if face == nil {
		return measureStr(s, fontSize, false, "")
	}
	upem := face.UnitsPerEm()
	if upem <= 0 {
		return measureStr(s, fontSize, false, "")
	}
	if shaper, ok := face.(pdffont.Shaper); ok && strings.IndexFunc(s, func(r rune) bool { return r > 127 }) >= 0 {
		if glyphs, shaped := shaper.ShapeText(s); shaped {
			total := 0
			for _, glyph := range glyphs {
				total += glyph.XAdvance
			}
			return float64(total) * fontSize / float64(upem)
		}
	}
	var totalAdv int
	for _, r := range s {
		gid := face.GlyphIndex(r)
		adv := face.GlyphAdvance(gid)
		if adv == 0 {
			adv = upem / 2
		}
		totalAdv += adv
	}
	return float64(totalAdv) * fontSize / float64(upem)
}

func escPDF(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `(`, `\(`)
	s = strings.ReplaceAll(s, `)`, `\)`)
	return s
}

// roundedRect returns PDF path operators for a rounded rectangle.
// (x, y) is the bottom-left corner; w and h are width and height; r is the corner radius.
func roundedRect(x, y, w, h, r float64) string {
	return roundedRectCorners(x, y, w, h, r, r, r, r)
}

// roundedRectCorners returns PDF path operators for a rounded rectangle with
// per-corner radii in top-left, top-right, bottom-right, bottom-left order.
func roundedRectCorners(x, y, w, h, tl, tr, br, bl float64) string {
	const kappa = 0.5523
	tl = clampCornerRadius(tl, w, h)
	tr = clampCornerRadius(tr, w, h)
	br = clampCornerRadius(br, w, h)
	bl = clampCornerRadius(bl, w, h)
	tlk := tl * kappa
	trk := tr * kappa
	brk := br * kappa
	blk := bl * kappa
	return fmt.Sprintf(
		"%.2f %.2f m "+
			"%.2f %.2f l "+
			"%.2f %.2f %.2f %.2f %.2f %.2f c "+
			"%.2f %.2f l "+
			"%.2f %.2f %.2f %.2f %.2f %.2f c "+
			"%.2f %.2f l "+
			"%.2f %.2f %.2f %.2f %.2f %.2f c "+
			"%.2f %.2f l "+
			"%.2f %.2f %.2f %.2f %.2f %.2f c "+
			"h ",
		x+bl, y,
		x+w-br, y,
		x+w-br+brk, y, x+w, y+br-brk, x+w, y+br,
		x+w, y+h-tr,
		x+w, y+h-tr+trk, x+w-tr+trk, y+h, x+w-tr, y+h,
		x+tl, y+h,
		x+tl-tlk, y+h, x, y+h-tl+tlk, x, y+h-tl,
		x, y+bl,
		x, y+bl-blk, x+bl-blk, y, x+bl, y,
	)
}

func clampCornerRadius(r, w, h float64) float64 {
	if r < 0 {
		return 0
	}
	if r > w/2 {
		r = w / 2
	}
	if r > h/2 {
		r = h / 2
	}
	return r
}

// drawBoxModel draws background and borders.
func drawBoxModel(ctx *layout.DrawContext, x, topY, width, height float64, bm layout.BoxModel) {
	bx := x + bm.MarginLeft
	by := topY - height + bm.MarginBottom
	bw := width - bm.MarginLeft - bm.MarginRight
	bh := height - bm.MarginTop - bm.MarginBottom
	if bw <= 0 || bh <= 0 {
		return
	}

	if bm.BoxShadow != "" {
		drawBoxShadow(ctx, bx, by, bw, bh, bm)
	}

	if bm.Background != nil {
		bg := bm.Background
		if hasAnyBoxRadius(bm) {
			ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %sf\n",
				bg[0], bg[1], bg[2], roundedRectCorners(
					bx, by, bw, bh,
					bm.BorderTopLeftRadius,
					bm.BorderTopRightRadius,
					bm.BorderBottomRightRadius,
					bm.BorderBottomLeftRadius,
				)))
		} else {
			ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
				bg[0], bg[1], bg[2], bx, by, bw, bh))
		}
	}
	if bm.BackgroundImage != "" {
		drawBackgroundImage(ctx, bx, by, bw, bh, bm)
	}
	if hasAnyBoxRadius(bm) && hasUniformVisibleBorder(bm) {
		bw := bm.BorderTopWidth
		if bm.BorderBottomWidth > bw {
			bw = bm.BorderBottomWidth
		}
		if bm.BorderLeftWidth > bw {
			bw = bm.BorderLeftWidth
		}
		if bm.BorderRightWidth > bw {
			bw = bm.BorderRightWidth
		}
		if bw > 0 {
			bx := x + bm.MarginLeft
			by := topY - height + bm.MarginBottom
			bWidth := width - bm.MarginLeft - bm.MarginRight
			bHeight := height - bm.MarginTop - bm.MarginBottom
			borderColor := resolvedBorderColor(bm.BorderTopColor, bm.BorderColor)
			ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f RG %.2f w %sS\n",
				borderColor[0], borderColor[1], borderColor[2],
				bw, roundedRectCorners(
					bx, by, bWidth, bHeight,
					bm.BorderTopLeftRadius,
					bm.BorderTopRightRadius,
					bm.BorderBottomRightRadius,
					bm.BorderBottomLeftRadius,
				)))
		}
		return
	}
	drawBoxSides(ctx, x, topY, width, height, bm)
}

func drawBackgroundImage(ctx *layout.DrawContext, x, y, width, height float64, bm layout.BoxModel) {
	image := strings.TrimSpace(bm.BackgroundImage)
	if image == "" {
		return
	}
	if drawLinearGradientBackground(ctx, x, y, width, height, bm, image) {
		return
	}
}

func drawLinearGradientBackground(ctx *layout.DrawContext, x, y, width, height float64, bm layout.BoxModel, image string) bool {
	layer := strings.TrimSpace(firstTopLevelCSSLayer(image))
	lower := strings.ToLower(layer)
	if !strings.HasPrefix(lower, "linear-gradient(") {
		return false
	}
	inner := strings.TrimSpace(layer[len("linear-gradient("):])
	if strings.HasSuffix(inner, ")") {
		inner = inner[:len(inner)-1]
	}
	args := splitTopLevelCSV(inner)
	if len(args) < 2 {
		return false
	}

	startIdx := 0
	direction := "vertical"
	if looksLikeGradientDirection(args[0]) {
		direction = parseGradientDirection(args[0])
		startIdx = 1
	}
	if len(args[startIdx:]) < 2 {
		return false
	}

	startColor, ok := extractGradientColor(args[startIdx])
	if !ok {
		return false
	}
	endColor, ok := extractGradientColor(args[len(args)-1])
	if !ok {
		return false
	}

	if hasAnyBoxRadius(bm) {
		ctx.WriteString("q\n")
		ctx.WriteString(fmt.Sprintf("%sW n\n", roundedRectCorners(
			x, y, width, height,
			bm.BorderTopLeftRadius,
			bm.BorderTopRightRadius,
			bm.BorderBottomRightRadius,
			bm.BorderBottomLeftRadius,
		)))
		defer ctx.WriteString("Q\n")
	}

	tileWidth, tileHeight := resolveBackgroundSize(width, height, bm.BackgroundSize)
	if tileWidth <= 0 {
		tileWidth = width
	}
	if tileHeight <= 0 {
		tileHeight = height
	}
	baseX, baseY := resolveBackgroundPosition(x, y, width, height, tileWidth, tileHeight, bm.BackgroundPosition)
	for _, tile := range resolveBackgroundTiles(x, y, width, height, tileWidth, tileHeight, baseX, baseY, bm.BackgroundRepeat) {
		drawLinearGradientTile(ctx, tile.x, tile.y, tile.width, tile.height, direction, startColor, endColor)
	}

	return true
}

func drawBoxShadow(ctx *layout.DrawContext, x, y, width, height float64, bm layout.BoxModel) {
	offsetX, offsetY, blur, spread, color, alpha, ok := parseBoxShadow(bm.BoxShadow)
	if !ok {
		return
	}
	if !shouldRenderVectorBoxShadow(bm.BoxShadow, blur, spread, alpha) {
		drawRasterBoxShadow(ctx, x, y, width, height, offsetX, offsetY, blur, spread, color, alpha)
		return
	}
	expand := spread + blur*0.5
	shadowX := x + offsetX - expand
	shadowY := y - offsetY - expand
	shadowW := width + expand*2
	shadowH := height + expand*2
	if shadowW <= 0 || shadowH <= 0 {
		return
	}
	if hasAnyBoxRadius(bm) {
		ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %sf\n",
			color[0], color[1], color[2], roundedRectCorners(
				shadowX, shadowY, shadowW, shadowH,
				bm.BorderTopLeftRadius+expand,
				bm.BorderTopRightRadius+expand,
				bm.BorderBottomRightRadius+expand,
				bm.BorderBottomLeftRadius+expand,
			)))
		return
	}
	ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
		color[0], color[1], color[2], shadowX, shadowY, shadowW, shadowH))
}

func drawRasterBoxShadow(ctx *layout.DrawContext, x, y, width, height, offsetX, offsetY, blur, spread float64, color [3]float64, alpha float64) {
	if alpha <= 0 {
		return
	}
	if blur < 0 {
		blur = 0
	}
	blurPad := math.Max(blur*1.5, 1)
	shadowX := x + offsetX - spread - blurPad
	shadowY := y - offsetY - spread - blurPad
	shadowW := width + 2*(spread+blurPad)
	shadowH := height + 2*(spread+blurPad)
	if shadowW <= 0 || shadowH <= 0 {
		return
	}

	pixelW := int(math.Ceil(math.Min(shadowW, 512)))
	pixelH := int(math.Ceil(math.Min(shadowH, 512)))
	if pixelW < 1 || pixelH < 1 {
		return
	}
	scaleX := shadowW / float64(pixelW)
	scaleY := shadowH / float64(pixelH)

	r := byte(math.Round(clamp01(color[0]) * 255))
	g := byte(math.Round(clamp01(color[1]) * 255))
	b := byte(math.Round(clamp01(color[2]) * 255))
	rgb := make([]byte, pixelW*pixelH*3)
	mask := make([]byte, pixelW*pixelH)
	for i := 0; i < pixelW*pixelH; i++ {
		rgb[i*3] = r
		rgb[i*3+1] = g
		rgb[i*3+2] = b
	}

	rectLeft := (spread + blurPad) / scaleX
	rectTop := (spread + blurPad) / scaleY
	rectRight := float64(pixelW) - rectLeft
	rectBottom := float64(pixelH) - rectTop
	blurPx := math.Max(blur/math.Max(scaleX, scaleY), 1)
	for py := 0; py < pixelH; py++ {
		for px := 0; px < pixelW; px++ {
			fx := float64(px) + 0.5
			fy := float64(py) + 0.5
			dx := math.Max(math.Max(rectLeft-fx, 0), fx-rectRight)
			dy := math.Max(math.Max(rectTop-fy, 0), fy-rectBottom)
			if dx == 0 && dy == 0 {
				continue
			}
			dist := math.Hypot(dx, dy)
			coverage := math.Exp(-(dist * dist) / (2 * blurPx * blurPx))
			mask[py*pixelW+px] = byte(math.Round(clamp01(alpha*coverage) * 255))
		}
	}

	imgName := fmt.Sprintf("Im%d", len(ctx.Images)+1)
	ctx.Images[imgName] = layout.ImageEntry{
		PDFName: imgName,
		Width:   pixelW,
		Height:  pixelH,
		Image: &pdfimage.Image{
			Width:       pixelW,
			Height:      pixelH,
			ColorSpace:  "DeviceRGB",
			BitsPerComp: 8,
			Data:        rgb,
			AlphaData:   mask,
			Filter:      "FlateDecode",
		},
	}
	ctx.WriteString(fmt.Sprintf("q %.2f 0 0 %.2f %.2f %.2f cm /%s Do Q\n",
		shadowW, shadowH, shadowX, shadowY, imgName))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func drawBoxSides(ctx *layout.DrawContext, x, topY, width, height float64, bm layout.BoxModel) {
	if bm.BorderTopWidth > 0 {
		borderColor := resolvedBorderColor(bm.BorderTopColor, bm.BorderColor)
		y := topY - bm.MarginTop
		ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l S\n",
			borderColor[0], borderColor[1], borderColor[2],
			bm.BorderTopWidth, x+bm.MarginLeft, y, x+width-bm.MarginRight, y))
	}
	if bm.BorderBottomWidth > 0 {
		borderColor := resolvedBorderColor(bm.BorderBottomColor, bm.BorderColor)
		y := topY - height + bm.MarginBottom
		ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l S\n",
			borderColor[0], borderColor[1], borderColor[2],
			bm.BorderBottomWidth, x+bm.MarginLeft, y, x+width-bm.MarginRight, y))
	}
	if bm.BorderLeftWidth > 0 {
		borderColor := resolvedBorderColor(bm.BorderLeftColor, bm.BorderColor)
		ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l S\n",
			borderColor[0], borderColor[1], borderColor[2],
			bm.BorderLeftWidth, x+bm.MarginLeft, topY-bm.MarginTop, x+bm.MarginLeft, topY-height+bm.MarginBottom))
	}
	if bm.BorderRightWidth > 0 {
		borderColor := resolvedBorderColor(bm.BorderRightColor, bm.BorderColor)
		ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l S\n",
			borderColor[0], borderColor[1], borderColor[2],
			bm.BorderRightWidth, x+width-bm.MarginRight, topY-bm.MarginTop, x+width-bm.MarginRight, topY-height+bm.MarginBottom))
	}
}

func shouldClipBoxChildren(style *ComputedStyle, bm layout.BoxModel) bool {
	if style == nil || style.Overflow != "hidden" {
		return false
	}
	return hasAnyBoxRadius(bm) || bm.PaddingTop > 0 || bm.PaddingRight > 0 || bm.PaddingBottom > 0 || bm.PaddingLeft > 0
}

func beginBoxClip(ctx *layout.DrawContext, x, topY, width, height float64, bm layout.BoxModel) {
	ctx.WriteString("q\n")
	bx := x + bm.MarginLeft
	by := topY - height + bm.MarginBottom
	bw := width - bm.MarginLeft - bm.MarginRight
	bh := height - bm.MarginTop - bm.MarginBottom
	if bw <= 0 || bh <= 0 {
		return
	}
	if hasAnyBoxRadius(bm) {
		ctx.WriteString(fmt.Sprintf("%sW n\n", roundedRectCorners(
			bx, by, bw, bh,
			bm.BorderTopLeftRadius,
			bm.BorderTopRightRadius,
			bm.BorderBottomRightRadius,
			bm.BorderBottomLeftRadius,
		)))
		return
	}
	ctx.WriteString(fmt.Sprintf("%.2f %.2f %.2f %.2f re W n\n", bx, by, bw, bh))
}

func hasUniformVisibleBorder(bm layout.BoxModel) bool {
	if bm.BorderTopWidth <= 0 {
		return false
	}
	return bm.BorderTopWidth == bm.BorderRightWidth &&
		bm.BorderTopWidth == bm.BorderBottomWidth &&
		bm.BorderTopWidth == bm.BorderLeftWidth &&
		resolvedBorderColor(bm.BorderTopColor, bm.BorderColor) == resolvedBorderColor(bm.BorderRightColor, bm.BorderColor) &&
		resolvedBorderColor(bm.BorderTopColor, bm.BorderColor) == resolvedBorderColor(bm.BorderBottomColor, bm.BorderColor) &&
		resolvedBorderColor(bm.BorderTopColor, bm.BorderColor) == resolvedBorderColor(bm.BorderLeftColor, bm.BorderColor)
}

func resolvedBorderColor(sideColor, fallback [3]float64) [3]float64 {
	if sideColor != ([3]float64{}) {
		return sideColor
	}
	return fallback
}

func hasAnyBoxRadius(bm layout.BoxModel) bool {
	return bm.BorderRadius > 0 ||
		bm.BorderTopLeftRadius > 0 ||
		bm.BorderTopRightRadius > 0 ||
		bm.BorderBottomRightRadius > 0 ||
		bm.BorderBottomLeftRadius > 0
}

func firstTopLevelCSSLayer(value string) string {
	layers := splitTopLevelCSV(value)
	if len(layers) == 0 {
		return value
	}
	return layers[0]
}

func splitTopLevelCSV(value string) []string {
	var parts []string
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(value); i++ {
		if quote != 0 {
			if value[i] == '\\' && i+1 < len(value) {
				i++
				continue
			}
			if value[i] == quote {
				quote = 0
			}
			continue
		}
		switch value[i] {
		case '"', '\'':
			quote = value[i]
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				part := strings.TrimSpace(value[start:i])
				if part != "" {
					parts = append(parts, part)
				}
				start = i + 1
			}
		}
	}
	if start < len(value) {
		part := strings.TrimSpace(value[start:])
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func looksLikeGradientDirection(token string) bool {
	token = strings.TrimSpace(strings.ToLower(token))
	return strings.HasPrefix(token, "to ") ||
		strings.HasSuffix(token, "deg") ||
		strings.HasSuffix(token, "turn") ||
		strings.HasSuffix(token, "rad")
}

func parseGradientDirection(token string) string {
	token = strings.TrimSpace(strings.ToLower(token))
	if strings.Contains(token, "right") || strings.Contains(token, "left") {
		return "horizontal"
	}
	if strings.HasSuffix(token, "deg") {
		if degrees, err := strconv.ParseFloat(strings.TrimSuffix(token, "deg"), 64); err == nil {
			degrees = math.Mod(degrees, 360)
			if degrees < 0 {
				degrees += 360
			}
			if (degrees >= 45 && degrees <= 135) || (degrees >= 225 && degrees <= 315) {
				return "horizontal"
			}
		}
	}
	return "vertical"
}

func extractGradientColor(stop string) ([3]float64, bool) {
	parts := splitCSSValues(stop)
	for _, part := range parts {
		if c, ok := parseColor(part); ok {
			return c, true
		}
	}
	return [3]float64{}, false
}

func interpolateColor(start, end [3]float64, t float64) [3]float64 {
	return [3]float64{
		start[0] + (end[0]-start[0])*t,
		start[1] + (end[1]-start[1])*t,
		start[2] + (end[2]-start[2])*t,
	}
}

func parseBoxShadow(value string) (float64, float64, float64, float64, [3]float64, float64, bool) {
	layer := strings.TrimSpace(firstTopLevelCSSLayer(value))
	if layer == "" || strings.EqualFold(layer, "none") {
		return 0, 0, 0, 0, [3]float64{}, 0, false
	}
	parts := splitCSSValues(layer)
	if len(parts) < 2 {
		return 0, 0, 0, 0, [3]float64{}, 0, false
	}
	color := [3]float64{0.75, 0.75, 0.75}
	alpha := 1.0
	var lengths []float64
	for _, part := range parts {
		lower := strings.ToLower(part)
		if lower == "inset" {
			return 0, 0, 0, 0, [3]float64{}, 0, false
		}
		if c, a, ok := parseColorWithAlpha(part); ok {
			color = c
			alpha = a
			continue
		}
		length := parseLength(part)
		if length.Unit != "" || length.Value != 0 || part == "0" || strings.HasPrefix(part, ".") || strings.HasPrefix(part, "-") {
			lengths = append(lengths, length.ToPoints(12, 12))
		}
	}
	if len(lengths) < 2 {
		return 0, 0, 0, 0, [3]float64{}, 0, false
	}
	blur := 0.0
	spread := 0.0
	if len(lengths) > 2 {
		blur = lengths[2]
	}
	if len(lengths) > 3 {
		spread = lengths[3]
	}
	return lengths[0], lengths[1], blur, spread, color, alpha, true
}

func shouldRenderVectorBoxShadow(value string, blur, spread, alpha float64) bool {
	if len(splitTopLevelCSV(value)) > 1 {
		return false
	}
	if blur != 0 || spread != 0 {
		return false
	}
	if alpha != 1 {
		return false
	}
	return true
}

type backgroundTile struct {
	x, y, width, height float64
}

func drawLinearGradientTile(ctx *layout.DrawContext, x, y, width, height float64, direction string, startColor, endColor [3]float64) {
	steps := 24
	switch direction {
	case "horizontal":
		stepWidth := width / float64(steps)
		for i := 0; i < steps; i++ {
			t := float64(i) / float64(steps-1)
			c := interpolateColor(startColor, endColor, t)
			segX := x + stepWidth*float64(i)
			segW := stepWidth
			if i == steps-1 {
				segW = x + width - segX
			}
			ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
				c[0], c[1], c[2], segX, y, segW, height))
		}
	default:
		stepHeight := height / float64(steps)
		for i := 0; i < steps; i++ {
			t := float64(i) / float64(steps-1)
			c := interpolateColor(startColor, endColor, t)
			segY := y + stepHeight*float64(i)
			segH := stepHeight
			if i == steps-1 {
				segH = y + height - segY
			}
			ctx.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n",
				c[0], c[1], c[2], x, segY, width, segH))
		}
	}
}

func resolveBackgroundSize(containerWidth, containerHeight float64, value string) (float64, float64) {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" || value == "auto" || value == "cover" || value == "contain" {
		return containerWidth, containerHeight
	}
	parts := splitCSSValues(value)
	if len(parts) == 0 {
		return containerWidth, containerHeight
	}
	width := resolveBackgroundSizeValue(parts[0], containerWidth, containerWidth)
	height := containerHeight
	if len(parts) > 1 {
		height = resolveBackgroundSizeValue(parts[1], containerHeight, containerHeight)
	}
	if width <= 0 {
		width = containerWidth
	}
	if height <= 0 {
		height = containerHeight
	}
	return width, height
}

func resolveBackgroundSizeValue(token string, containerSize, fallback float64) float64 {
	token = strings.TrimSpace(strings.ToLower(token))
	switch token {
	case "", "auto", "cover", "contain":
		return fallback
	default:
		length := parseLength(token)
		if length.Unit == "%" {
			return length.Value / 100 * containerSize
		}
		val := length.ToPoints(containerSize, containerSize)
		if val > 0 || token == "0" {
			return val
		}
		return fallback
	}
}

func resolveBackgroundPosition(x, y, containerWidth, containerHeight, tileWidth, tileHeight float64, value string) (float64, float64) {
	offsetX, offsetY := resolveBackgroundOffsets(containerWidth, containerHeight, tileWidth, tileHeight, value)
	return x + offsetX, y + offsetY
}

func resolveBackgroundOffsets(containerWidth, containerHeight, tileWidth, tileHeight float64, value string) (float64, float64) {
	parts := splitCSSValues(strings.TrimSpace(strings.ToLower(value)))
	if len(parts) == 0 {
		return 0, containerHeight - tileHeight
	}
	if len(parts) == 1 {
		if isVerticalPositionKeyword(parts[0]) {
			return computeBackgroundPositionValue("center", containerWidth, tileWidth, false), computeBackgroundPositionValue(parts[0], containerHeight, tileHeight, true)
		}
		return computeBackgroundPositionValue(parts[0], containerWidth, tileWidth, false), computeBackgroundPositionValue("center", containerHeight, tileHeight, true)
	}
	first, second := parts[0], parts[1]
	if isVerticalPositionKeyword(first) && !isVerticalPositionKeyword(second) {
		first, second = second, first
	}
	return computeBackgroundPositionValue(first, containerWidth, tileWidth, false), computeBackgroundPositionValue(second, containerHeight, tileHeight, true)
}

func computeBackgroundPositionValue(token string, containerSize, tileSize float64, vertical bool) float64 {
	token = strings.TrimSpace(strings.ToLower(token))
	available := containerSize - tileSize
	switch token {
	case "left":
		return 0
	case "center":
		return available / 2
	case "right":
		return available
	case "top":
		if vertical {
			return available
		}
		return 0
	case "bottom":
		if vertical {
			return 0
		}
		return available
	}
	length := parseLength(token)
	if length.Unit == "%" {
		return available * (length.Value / 100)
	}
	return length.ToPoints(containerSize, containerSize)
}

func resolveBackgroundTiles(x, y, width, height, tileWidth, tileHeight, baseX, baseY float64, repeat string) []backgroundTile {
	repeat = strings.TrimSpace(strings.ToLower(repeat))
	if repeat == "" {
		repeat = "repeat"
	}
	repeatX := repeat == "repeat" || repeat == "repeat-x" || repeat == "round" || repeat == "space"
	repeatY := repeat == "repeat" || repeat == "repeat-y" || repeat == "round" || repeat == "space"
	if repeat == "no-repeat" {
		repeatX = false
		repeatY = false
	}

	startX := baseX
	endX := baseX
	startY := baseY
	endY := baseY
	if repeatX && tileWidth > 0 {
		for startX > x {
			startX -= tileWidth
		}
		for endX+tileWidth < x+width {
			endX += tileWidth
		}
	}
	if repeatY && tileHeight > 0 {
		for startY > y {
			startY -= tileHeight
		}
		for endY+tileHeight < y+height {
			endY += tileHeight
		}
	}

	var tiles []backgroundTile
	for tx := startX; tx <= endX+0.01; tx += tileWidth {
		if !repeatX && tx > startX {
			break
		}
		for ty := startY; ty <= endY+0.01; ty += tileHeight {
			if !repeatY && ty > startY {
				break
			}
			clipX1 := math.Max(tx, x)
			clipY1 := math.Max(ty, y)
			clipX2 := math.Min(tx+tileWidth, x+width)
			clipY2 := math.Min(ty+tileHeight, y+height)
			if clipX2 <= clipX1 || clipY2 <= clipY1 {
				continue
			}
			tiles = append(tiles, backgroundTile{x: clipX1, y: clipY1, width: clipX2 - clipX1, height: clipY2 - clipY1})
		}
	}
	return tiles
}

func isVerticalPositionKeyword(token string) bool {
	switch strings.TrimSpace(strings.ToLower(token)) {
	case "top", "bottom":
		return true
	default:
		return false
	}
}

// keepWithNextElement keeps a heading on the same page as the start of the
// element that follows it. If the heading would be stranded at the bottom of a
// page, both move to the next page.
type keepWithNextElement struct {
	Head layout.Element
	Next layout.Element
}

// groupHeadings wraps every heading together with the element after it.
func groupHeadings(els []layout.Element) []layout.Element {
	if len(els) < 2 {
		return els
	}
	out := make([]layout.Element, len(els))
	copy(out, els)
	for i := len(out) - 2; i >= 0; i-- {
		if _, ok := out[i].(*HeadingElement); !ok {
			continue
		}
		// Stacked headings stay separate elements; only the last heading of a
		// run is tied to the content after it.
		if _, nextIsHeading := out[i+1].(*HeadingElement); !nextIsHeading {
			out[i] = &keepWithNextElement{Head: out[i], Next: out[i+1]}
			out = append(out[:i+1], out[i+2:]...)
		}
	}
	return out
}

func (k *keepWithNextElement) PlanLayout(area layout.LayoutArea) layout.LayoutPlan {
	hp := k.Head.PlanLayout(area)
	switch hp.Status {
	case layout.LayoutNothing:
		return hp
	case layout.LayoutPartial:
		if hp.Overflow != nil {
			hp.Overflow = &keepWithNextElement{Head: hp.Overflow, Next: k.Next}
		} else {
			hp.Overflow = k.Next
		}
		return hp
	}
	rem := area.Height - hp.Consumed
	np := k.Next.PlanLayout(layout.LayoutArea{Width: area.Width, Height: rem})
	if np.Status == layout.LayoutNothing || (np.Status == layout.LayoutFull && np.Consumed > rem+0.5) {
		if !area.Force {
			return layout.LayoutPlan{Status: layout.LayoutNothing}
		}
		// Already on an empty page: the following content is taller than the
		// page, so force it to start right under the heading and flow on.
		if rem < 24 {
			return layout.LayoutPlan{Status: layout.LayoutPartial, Consumed: hp.Consumed, Blocks: hp.Blocks, Overflow: k.Next}
		}
		np = layout.PlanForced(k.Next, layout.LayoutArea{Width: area.Width, Height: rem})
	}
	blocks := append([]layout.PlacedBlock(nil), hp.Blocks...)
	for _, b := range np.Blocks {
		b.Y += hp.Consumed
		blocks = append(blocks, b)
	}
	return layout.LayoutPlan{
		Status:   np.Status,
		Consumed: hp.Consumed + np.Consumed,
		Blocks:   blocks,
		Overflow: np.Overflow,
	}
}
