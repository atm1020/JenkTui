package build

import "github.com/atm1020/jenktui/src/ui/block"

// panelFrameOpts aliases the shared framed-panel options from ui/block.
type panelFrameOpts = block.FrameOpts

func renderPanelFrame(opts panelFrameOpts, body string) string {
	return block.RenderFrame(opts, body)
}

func renderFrameTopBorder(
	innerW int,
	title, note, right string,
	borderStyle, titleStyle, noteStyle interface{ Render(...string) string },
) string {
	return block.RenderFrameTopBorder(innerW, title, note, right, borderStyle, titleStyle, noteStyle)
}
