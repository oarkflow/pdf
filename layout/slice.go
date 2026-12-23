package layout

import "fmt"

// sliceElement shows a vertical window of an element that cannot split itself
// (an image, a fixed-height box, ...). Each page clips and shifts the element's
// natural layout so the content continues seamlessly on the next page.
type sliceElement struct {
	el     Element
	offset float64
	plan   LayoutPlan // natural, unbroken layout (shared by all slices)
}

// PlanForced plans el in an area it is required to make progress in. It is
// used when el already failed to fit an empty page: elements that can split
// do so, and anything that cannot (or reports more height than offered) is
// sliced across pages instead of being dropped or overflowing the page.
func PlanForced(el Element, area LayoutArea) LayoutPlan {
	area.Force = true
	plan := el.PlanLayout(area)
	if plan.Status == LayoutNothing || (plan.Status == LayoutFull && plan.Consumed > area.Height+0.5) {
		return sliceOf(el, area)
	}
	return plan
}

func sliceOf(el Element, area LayoutArea) LayoutPlan {
	natural := el.PlanLayout(LayoutArea{Width: area.Width, Height: 1e6, Force: true})
	s := &sliceElement{el: el, plan: natural}
	return s.PlanLayout(area)
}

// PlanLayout implements Element.
func (s *sliceElement) PlanLayout(area LayoutArea) LayoutPlan {
	total := s.plan.Consumed
	left := total - s.offset
	if left <= 0.01 {
		return LayoutPlan{Status: LayoutFull}
	}
	visible := area.Height
	if visible < 1 {
		visible = 1
	}
	if visible > left {
		visible = left
	}
	width := area.Width
	off := s.offset

	blocks := make([]PlacedBlock, 0, len(s.plan.Blocks)+2)
	blocks = append(blocks, PlacedBlock{
		X: 0, Y: 0, Width: width, Height: visible,
		Draw: func(ctx *DrawContext, x, topY float64) {
			ctx.WriteString(fmt.Sprintf("q %.2f %.2f %.2f %.2f re W n\n", x, topY-visible, width, visible))
		},
	})
	for _, b := range s.plan.Blocks {
		b.Y -= off
		blocks = append(blocks, b)
	}
	blocks = append(blocks, PlacedBlock{
		X: 0, Y: 0, Width: width, Height: visible,
		Draw: func(ctx *DrawContext, x, topY float64) { ctx.WriteString("Q\n") },
	})

	if visible >= left-0.01 {
		return LayoutPlan{Status: LayoutFull, Consumed: visible, Blocks: blocks}
	}
	return LayoutPlan{
		Status:   LayoutPartial,
		Consumed: visible,
		Blocks:   blocks,
		Overflow: &sliceElement{el: s.el, offset: off + visible, plan: s.plan},
	}
}
