package layout

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	pdffont "github.com/oarkflow/pdf/font"
)

func isEmbeddedFontFace(face pdffont.Face) bool {
	if face == nil {
		return false
	}
	if _, ok := face.(*pdffont.StandardFont); ok {
		return false
	}
	return !pdffont.IsStandardFont(face.PostScriptName())
}

func fontResourceID(name string, bold, italic bool, face pdffont.Face) string {
	if isEmbeddedFontFace(face) {
		if ps := strings.TrimSpace(face.PostScriptName()); ps != "" {
			return ps
		}
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			return trimmed
		}
		return fmt.Sprintf("custom-font-%p", face)
	}

	suffix := ""
	if bold {
		suffix += "-Bold"
	}
	if italic {
		suffix += "-Oblique"
	}
	return name + suffix
}

func resolveFontEntry(ctx *DrawContext, name string, bold, italic bool, face pdffont.Face) *FontEntry {
	resourceID := fontResourceID(name, bold, italic, face)
	if entry, ok := ctx.Fonts[resourceID]; ok {
		return &entry
	}

	pdfName := fmt.Sprintf("F%d", len(ctx.Fonts)+1)
	entry := FontEntry{
		PDFName: pdfName,
		Name:    name,
		Face:    face,
	}
	if isEmbeddedFontFace(face) {
		entry.Embedded = pdffont.NewEmbeddedFont(face, pdfName)
	}
	ctx.Fonts[resourceID] = entry
	return &entry
}

func storeFontEntry(ctx *DrawContext, name string, bold, italic bool, face pdffont.Face, entry *FontEntry) {
	if entry == nil {
		return
	}
	ctx.Fonts[fontResourceID(name, bold, italic, face)] = *entry
}

// EnsureFontResource registers a font resource for the page and returns the
// PDF resource name that should be used in the content stream.
func EnsureFontResource(ctx *DrawContext, name string, bold, italic bool, face pdffont.Face) string {
	return resolveFontEntry(ctx, name, bold, italic, face).PDFName
}

// PrepareTextOperand registers the font and returns the PDF font resource name
// along with a ready-to-write text operand for the Tj operator.
func PrepareTextOperand(ctx *DrawContext, name string, bold, italic bool, face pdffont.Face, text string) (string, string) {
	entry := resolveFontEntry(ctx, name, bold, italic, face)
	if entry.Embedded != nil {
		encoded := entry.Embedded.EncodedString(text)
		storeFontEntry(ctx, name, bold, italic, face, entry)
		return entry.PDFName, "<" + strings.ToUpper(hex.EncodeToString([]byte(encoded))) + ">"
	}
	text = pdffont.EncodeWinAnsi(text)
	return entry.PDFName, "(" + escapePDFText(text) + ")"
}

// PositionedGlyph is a PDF-ready shaped glyph with point-based positioning.
type PositionedGlyph struct {
	Operand  string
	XAdvance float64
	YAdvance float64
	XOffset  float64
	YOffset  float64
	// PDFAdvance is the advance the PDF viewer applies after showing the glyph
	// (the font's /W width), which TJ adjustments are measured against.
	PDFAdvance float64
}

// PrepareShapedText registers shaped glyphs for an embedded font and returns
// PDF-ready glyph operands. It returns ok=false when shaping is unavailable.
func PrepareShapedText(ctx *DrawContext, name string, bold, italic bool, face pdffont.Face, text string, fontSize float64) (pdfName string, glyphs []PositionedGlyph, ok bool) {
	shaper, canShape := face.(pdffont.Shaper)
	if !canShape || face == nil || text == "" || utf8.RuneCountInString(text) == len(text) {
		return "", nil, false
	}
	shaped, shapedOK := shaper.ShapeText(text)
	if !shapedOK || len(shaped) == 0 {
		return "", nil, false
	}
	entry := resolveFontEntry(ctx, name, bold, italic, face)
	if entry.Embedded == nil {
		return "", nil, false
	}
	upem := face.UnitsPerEm()
	if upem <= 0 {
		upem = 1000
	}
	scale := fontSize / float64(upem)
	glyphs = make([]PositionedGlyph, 0, len(shaped))
	for _, g := range shaped {
		encoded := entry.Embedded.EncodedGlyph(g.GlyphID, g.Cluster)
		pdfW := face.GlyphAdvance(g.GlyphID)
		if upem != 1000 {
			pdfW = pdfW * 1000 / upem
		}
		glyphs = append(glyphs, PositionedGlyph{
			PDFAdvance: float64(pdfW) * fontSize / 1000,
			Operand:    "<" + strings.ToUpper(hex.EncodeToString([]byte(encoded))) + ">",
			XAdvance:   float64(g.XAdvance) * scale,
			YAdvance:   float64(g.YAdvance) * scale,
			XOffset:    float64(g.XOffset) * scale,
			YOffset:    float64(g.YOffset) * scale,
		})
	}
	storeFontEntry(ctx, name, bold, italic, face, entry)
	return entry.PDFName, glyphs, true
}

func escapePDFText(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "(", "\\(")
	s = strings.ReplaceAll(s, ")", "\\)")
	return s
}

// WriteShapedGlyphs emits a shaped run as a single text object. Consecutive
// glyphs that only need horizontal placement are written as one TJ array whose
// numeric adjustments encode the shaper's advances and x-offsets, so text
// extractors see one contiguous string per cluster run instead of one
// absolutely positioned glyph at a time. Glyphs with a vertical offset (e.g.
// raised or lowered marks) are positioned individually. It returns the total
// horizontal advance.
func WriteShapedGlyphs(ctx *DrawContext, fontKey string, fontSize float64, glyphs []PositionedGlyph, x, y float64) float64 {
	if len(glyphs) == 0 || fontSize <= 0 {
		return 0
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "BT\n/%s %.1f Tf\n", fontKey, fontSize)
	unit := 1000 / fontSize // points -> thousandths of text space

	curX, curY := x, y
	i := 0
	for i < len(glyphs) {
		if glyphs[i].YOffset != 0 || glyphs[i].YAdvance != 0 {
			// Lone glyph with vertical placement.
			g := glyphs[i]
			fmt.Fprintf(&sb, "1 0 0 1 %.2f %.2f Tm\n%s Tj\n", curX+g.XOffset, curY+g.YOffset, g.Operand)
			curX += g.XAdvance
			curY += g.YAdvance
			i++
			continue
		}
		// Start a TJ segment at the current pen position.
		fmt.Fprintf(&sb, "1 0 0 1 %.2f %.2f Tm\n[", curX, curY)
		pending := 0.0
		flush := func() {
			if pending > 0.05 || pending < -0.05 {
				fmt.Fprintf(&sb, " %s ", trimFloat(pending))
			}
			pending = 0
		}
		for i < len(glyphs) && glyphs[i].YOffset == 0 && glyphs[i].YAdvance == 0 {
			g := glyphs[i]
			pending += -g.XOffset * unit
			flush()
			sb.WriteString(g.Operand)
			// After drawing, the pen sits at curX+xoff+PDFAdvance; move it to
			// curX+XAdvance.
			pending = -(g.XAdvance - g.XOffset - g.PDFAdvance) * unit
			curX += g.XAdvance
			i++
		}
		sb.WriteString("] TJ\n")
	}
	sb.WriteString("ET\n")
	ctx.WriteString(sb.String())
	return curX - x
}

func trimFloat(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}
