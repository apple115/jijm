package app

const (
	// The workbench's own band is one continuous 38 DIP strip above the rail
	// and the page. Tabs are 26 DIP, centered, so an active tab's bottom sits
	// 6 DIP above the page surface.
	workbenchBandHeight float32 = 38
	workbenchTabWidth   float32 = 170
	workbenchTabHeight  float32 = 26
	workbenchTabGap     float32 = 2
	workbenchTabStart   float32 = 228
	// workbenchPageInset is the air between the page surface and the
	// window's right and bottom edges; the left edge is flush with the rail
	// and the top edge is the band.
	workbenchPageInset float32 = 8
)
