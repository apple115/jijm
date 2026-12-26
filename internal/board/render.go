package board

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

var (
	colorPaper     = color.RGBA{0xFC, 0xFB, 0xF8, 0xFF}
	colorCard      = color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
	colorDot       = color.RGBA{0xE4, 0xE0, 0xD8, 0xFF}
	colorBorder    = color.RGBA{0xE6, 0xE3, 0xDB, 0xFF}
	colorInkText   = color.RGBA{0x1B, 0x1B, 0x18, 0xFF}
	colorMutedText = color.RGBA{0x67, 0x66, 0x5F, 0xFF}
	colorRed       = color.RGBA{0xC4, 0x34, 0x2F, 0xFF}
	colorBlue      = color.RGBA{0x2D, 0x5B, 0x8E, 0xFF}
	colorGreen     = color.RGBA{0x21, 0x7A, 0x50, 0xFF}
	colorAmber     = color.RGBA{0x96, 0x60, 0x0B, 0xFF}
	colorPlum      = color.RGBA{0x7A, 0x3E, 0x7C, 0xFF}
	colorCodeBG    = color.RGBA{0xF4, 0xF2, 0xEC, 0xFF}
)

var (
	systemFontOnce sync.Once
	systemFontData *sfnt.Font
)

func loadSystemFont() *sfnt.Font {
	systemFontOnce.Do(func() {
		candidates := []string{
			"/System/Library/Fonts/Supplemental/Arial Unicode.ttf",
			"/System/Library/Fonts/Hiragino Sans GB.ttc",
			"/System/Library/Fonts/STHeiti Medium.ttc",
			"/System/Library/Fonts/PingFang.ttc",
			"/System/Library/Fonts/SFNS.ttf",
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		}
		for _, path := range candidates {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if strings.HasSuffix(strings.ToLower(path), ".ttc") {
				col, err := opentype.ParseCollection(raw)
				if err != nil || col.NumFonts() == 0 {
					continue
				}
				if f, err := col.Font(0); err == nil {
					systemFontData = f
					return
				}
				continue
			}
			if f, err := opentype.Parse(raw); err == nil {
				systemFontData = f
				return
			}
		}
	})
	return systemFontData
}

func makeFace(size float64) (font.Face, func()) {
	f := loadSystemFont()
	if f == nil {
		return basicfont.Face7x13, func() {}
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return basicfont.Face7x13, func() {}
	}
	return face, func() { _ = face.Close() }
}

func tonePalette(t Tone) (bg, border, accent color.RGBA) {
	switch t {
	case ToneBlue:
		return color.RGBA{0xF2, 0xF6, 0xFB, 0xFF}, colorBlue, colorBlue
	case ToneGreen:
		return color.RGBA{0xF1, 0xF8, 0xF4, 0xFF}, colorGreen, colorGreen
	case TonePlum:
		return color.RGBA{0xF7, 0xF2, 0xF8, 0xFF}, colorPlum, colorPlum
	case ToneAmber:
		return color.RGBA{0xFC, 0xF6, 0xEB, 0xFF}, colorAmber, colorAmber
	case ToneRed:
		return color.RGBA{0xFB, 0xF2, 0xF1, 0xFF}, colorRed, colorRed
	default:
		return colorCard, colorBorder, colorInkText
	}
}

func parseHexColor(s string, fallback color.RGBA) color.RGBA {
	if !ValidHexColor(s) {
		return fallback
	}
	b, err := hex.DecodeString(s[1:])
	if err != nil || len(b) != 3 {
		return fallback
	}
	return color.RGBA{b[0], b[1], b[2], 0xFF}
}

func pageCanvasSize(page *Page) (float64, float64) {
	if page.Kind == PageDoc {
		w := float64(defaultDocBlockW + 96)
		h := 240.0
		if page.Doc != nil {
			layouts := EstimateDocBlockBounds(page.Doc)
			for _, r := range layouts {
				if r.X+r.W+48 > w {
					w = r.X + r.W + 48
				}
				if r.Y+r.H+64 > h {
					h = r.Y + r.H + 64
				}
			}
		}
		for _, st := range page.Strokes {
			b := st.Bounds
			if st.Anchor != nil && page.Doc != nil {
				if r, ok := EstimateDocBlockBounds(page.Doc)[st.Anchor.BlockID]; ok {
					b.X += r.X
					b.Y += r.Y
				}
			}
			if b.X+b.W+48 > w {
				w = b.X + b.W + 48
			}
			if b.Y+b.H+48 > h {
				h = b.Y + b.H + 48
			}
		}
		return w, h
	}

	w, h := float64(DefaultBoardWidth), float64(DefaultBoardHeight)
	if page.Board != nil {
		for _, n := range page.Board.Nodes {
			if n.X+n.W+64 > w {
				w = n.X + n.W + 64
			}
			if n.Y+n.H+64 > h {
				h = n.Y + n.H + 64
			}
		}
	}
	for _, st := range page.Strokes {
		if st.Bounds.X+st.Bounds.W+64 > w {
			w = st.Bounds.X + st.Bounds.W + 64
		}
		if st.Bounds.Y+st.Bounds.H+64 > h {
			h = st.Bounds.Y + st.Bounds.H + 64
		}
	}
	return w, h
}

func RenderPagePNG(page *Page) ([]byte, int, int, error) {
	if page == nil {
		return nil, 0, 0, fmt.Errorf("%w: nil page", ErrInvalid)
	}
	logicalW, logicalH := pageCanvasSize(page)
	scale := 1.0
	if logicalW > MaxRenderWidth {
		scale = float64(MaxRenderWidth) / logicalW
	}
	imgW := int(math.Ceil(logicalW * scale))
	imgH := int(math.Ceil(logicalH * scale))
	if imgW < 1 {
		imgW = 1
	}
	if imgH < 1 {
		imgH = 1
	}

	img := image.NewRGBA(image.Rect(0, 0, imgW, imgH))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: colorPaper}, image.Point{}, draw.Src)

	// Dot grid background matching warm-paper drafting table aesthetic.
	step := 24.0 * scale
	if step >= 8 {
		for y := step; y < float64(imgH); y += step {
			for x := step; x < float64(imgW); x += step {
				ix, iy := int(x), int(y)
				img.SetRGBA(ix, iy, colorDot)
				if ix+1 < imgW {
					img.SetRGBA(ix+1, iy, colorDot)
				}
			}
		}
	}

	titleFace, closeTitle := makeFace(16 * scale)
	defer closeTitle()
	bodyFace, closeBody := makeFace(13 * scale)
	defer closeBody()
	smallFace, closeSmall := makeFace(11 * scale)
	defer closeSmall()

	drawText(img, titleFace, int(24*scale), int(28*scale), page.Title, colorInkText)

	if page.Kind == PageBoard && page.Board != nil {
		nodeByID := make(map[string]BoardNode, len(page.Board.Nodes))
		for _, n := range page.Board.Nodes {
			nodeByID[n.ID] = n
		}
		for _, e := range page.Board.Edges {
			from, ok1 := nodeByID[e.FromNodeID]
			to, ok2 := nodeByID[e.ToNodeID]
			if !ok1 || !ok2 {
				continue
			}
			_, _, col := tonePalette(e.Tone)
			x1 := (from.X + from.W/2) * scale
			y1 := (from.Y + from.H/2) * scale
			x2 := (to.X + to.W/2) * scale
			y2 := (to.Y + to.H/2) * scale
			drawLine(img, x1, y1, x2, y2, 1.8*scale, col, e.Style == EdgeDashed)
			drawArrowhead(img, x1, y1, x2, y2, 8*scale, col)
			if e.Label != "" {
				drawText(img, smallFace, int((x1+x2)/2)+4, int((y1+y2)/2)-4, e.Label, colorMutedText)
			}
		}
		for _, n := range page.Board.Nodes {
			bg, border, accent := tonePalette(n.Tone)
			rx, ry := n.X*scale, n.Y*scale
			rw, rh := n.W*scale, n.H*scale
			if n.Kind == NodeText {
				drawWrappedText(img, bodyFace, int(rx+4), int(ry+16*scale), int(rw-8), n.Title, accent, int(18*scale))
				continue
			}
			fillRect(img, rx, ry, rw, rh, bg)
			strokeRect(img, rx, ry, rw, rh, 1.5*scale, border, n.Kind == NodeCallout)
			textY := int(ry + 22*scale)
			if n.Kicker != "" {
				drawText(img, smallFace, int(rx+12*scale), textY-4, n.Kicker, accent)
				textY += int(16 * scale)
			}
			if n.Author == ActorAgent && n.Kind == NodeCallout {
				drawText(img, smallFace, int(rx+12*scale), textY-4, "Agent 标注", colorRed)
				textY += int(16 * scale)
			}
			drawWrappedText(img, bodyFace, int(rx+12*scale), textY, int(rw-24*scale), n.Title, colorInkText, int(18*scale))
			if n.Body != "" {
				drawWrappedText(img, smallFace, int(rx+12*scale), textY+int(20*scale), int(rw-24*scale), n.Body, colorMutedText, int(15*scale))
			}
		}
	}

	if page.Kind == PageDoc && page.Doc != nil {
		layouts := EstimateDocBlockBounds(page.Doc)
		for _, b := range page.Doc.Blocks {
			r, ok := layouts[b.ID]
			if !ok {
				continue
			}
			rx, ry, rw, rh := r.X*scale, r.Y*scale, r.W*scale, r.H*scale
			switch b.Kind {
			case BlockHeading:
				drawText(img, titleFace, int(rx), int(ry+24*scale), b.Text, colorInkText)
			case BlockParagraph:
				drawWrappedText(img, bodyFace, int(rx), int(ry+18*scale), int(rw), b.Text, colorInkText, int(19*scale))
			case BlockAlert:
				fillRect(img, rx, ry, rw, rh, color.RGBA{0xFC, 0xF6, 0xEB, 0xFF})
				strokeRect(img, rx, ry, rw, rh, 1.2*scale, colorAmber, false)
				drawWrappedText(img, bodyFace, int(rx+14*scale), int(ry+24*scale), int(rw-28*scale), b.Text, colorInkText, int(18*scale))
			case BlockCode, BlockMermaid:
				fillRect(img, rx, ry, rw, rh, colorCodeBG)
				strokeRect(img, rx, ry, rw, rh, 1.0*scale, colorBorder, false)
				label := b.Lang
				if b.Kind == BlockMermaid {
					label = "mermaid"
				}
				if label != "" {
					drawText(img, smallFace, int(rx+10*scale), int(ry+16*scale), label, colorMutedText)
				}
				src := b.Code
				if src == "" {
					src = b.Source
				}
				drawWrappedText(img, smallFace, int(rx+10*scale), int(ry+34*scale), int(rw-20*scale), src, colorInkText, int(15*scale))
			case BlockAsk:
				fillRect(img, rx, ry, rw, rh, colorCard)
				strokeRect(img, rx, ry, rw, rh, 1.5*scale, colorBlue, false)
				badge := string(b.State)
				if badge == "" {
					badge = string(AskOpen)
				}
				drawText(img, smallFace, int(rx+14*scale), int(ry+18*scale), "DECISION · "+strings.ToUpper(badge), colorBlue)
				drawWrappedText(img, bodyFace, int(rx+14*scale), int(ry+38*scale), int(rw-28*scale), b.Prompt, colorInkText, int(18*scale))
				oy := int(ry + 62*scale)
				for _, opt := range b.Options {
					prefix := "○ "
					col := colorMutedText
					if b.Answer != nil && b.Answer.Choice == opt.Value {
						prefix = "● "
						col = colorGreen
					}
					drawText(img, smallFace, int(rx+18*scale), oy, prefix+opt.Label, col)
					oy += int(28 * scale)
				}
				if b.Note != "" {
					drawText(img, smallFace, int(rx+14*scale), oy, "Note: "+b.Note, colorMutedText)
				}
			case BlockList:
				ly := int(ry + 18*scale)
				for i, it := range b.Items {
					prefix := "• "
					if b.Ordered {
						prefix = fmt.Sprintf("%d. ", i+1)
					}
					drawText(img, bodyFace, int(rx+8*scale), ly, prefix+it, colorInkText)
					ly += int(22 * scale)
				}
			case BlockTable:
				fillRect(img, rx, ry, rw, rh, colorCard)
				strokeRect(img, rx, ry, rw, rh, 1.0*scale, colorBorder, false)
				drawText(img, smallFace, int(rx+10*scale), int(ry+20*scale), strings.Join(b.Headers, " | "), colorInkText)
				ty := int(ry + 44*scale)
				for _, row := range b.Rows {
					drawText(img, smallFace, int(rx+10*scale), ty, strings.Join(row, " | "), colorMutedText)
					ty += int(24 * scale)
				}
			default:
				fillRect(img, rx, ry, rw, rh, colorCard)
				strokeRect(img, rx, ry, rw, rh, 1.0*scale, colorBorder, true)
				drawText(img, smallFace, int(rx+12*scale), int(ry+24*scale), string(b.Kind), colorMutedText)
			}
		}
	}

	// Render strokes on top so ink is always visible above structure.
	var docLayouts map[string]Rect
	if page.Kind == PageDoc && page.Doc != nil {
		docLayouts = EstimateDocBlockBounds(page.Doc)
	}
	for _, st := range page.Strokes {
		col := parseHexColor(st.Color, colorRed)
		if st.Tool == ToolHighlighter {
			col.A = 0x5A
		}
		ox, oy := 0.0, 0.0
		if st.Anchor != nil && docLayouts != nil && !st.Orphaned {
			if r, ok := docLayouts[st.Anchor.BlockID]; ok {
				ox = r.X
				oy = r.Y
			}
		}
		drawStroke(img, st, ox, oy, scale, col)
	}

	// Comment counter badge in top-right corner when open comments exist.
	openComments := 0
	for _, c := range page.Comments {
		if c.Status == "" || c.Status == CommentOpen {
			openComments++
		}
	}
	if openComments > 0 {
		label := fmt.Sprintf("%d comments", openComments)
		bx := float64(imgW) - 110*scale
		by := 10 * scale
		fillRect(img, bx, by, 96*scale, 22*scale, colorAmber)
		drawText(img, smallFace, int(bx+8*scale), int(by+15*scale), label, colorCard)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), imgW, imgH, nil
}

func drawStroke(img *image.RGBA, st InkStroke, ox, oy, scale float64, col color.RGBA) {
	if len(st.Points) == 0 {
		return
	}
	if len(st.Points) == 1 {
		p := st.Points[0]
		drawDot(img, (float64(p[0])+ox)*scale, (float64(p[1])+oy)*scale, st.Width*scale*0.6, col)
		return
	}
	baseW := st.Width
	if st.Tool == ToolHighlighter {
		baseW *= 2.4
	}
	for i := 1; i < len(st.Points); i++ {
		p0, p1 := st.Points[i-1], st.Points[i]
		pressure := float64(p0[2]+p1[2]) / 2
		if pressure <= 0.05 {
			pressure = 1
		}
		if pressure > 1.5 {
			pressure = 1.5
		}
		w := baseW * (0.65 + 0.5*pressure) * scale
		drawLine(img, (float64(p0[0])+ox)*scale, (float64(p0[1])+oy)*scale, (float64(p1[0])+ox)*scale, (float64(p1[1])+oy)*scale, w, col, false)
	}
}

func fillRect(img *image.RGBA, x, y, w, h float64, col color.RGBA) {
	b := img.Bounds()
	var z vector.Rasterizer
	z.Reset(b.Dx(), b.Dy())
	z.MoveTo(float32(x), float32(y))
	z.LineTo(float32(x+w), float32(y))
	z.LineTo(float32(x+w), float32(y+h))
	z.LineTo(float32(x), float32(y+h))
	z.ClosePath()
	z.Draw(img, b, image.NewUniform(col), image.Point{})
}

func strokeRect(img *image.RGBA, x, y, w, h, strokeW float64, col color.RGBA, dashed bool) {
	drawLine(img, x, y, x+w, y, strokeW, col, dashed)
	drawLine(img, x+w, y, x+w, y+h, strokeW, col, dashed)
	drawLine(img, x+w, y+h, x, y+h, strokeW, col, dashed)
	drawLine(img, x, y+h, x, y, strokeW, col, dashed)
}

func drawDot(img *image.RGBA, cx, cy, r float64, col color.RGBA) {
	drawLine(img, cx-r*0.2, cy, cx+r*0.2, cy, r*2, col, false)
}

func drawLine(img *image.RGBA, x1, y1, x2, y2, width float64, col color.RGBA, dashed bool) {
	dx, dy := x2-x1, y2-y1
	length := math.Hypot(dx, dy)
	if length < 0.01 {
		return
	}
	if dashed {
		dashLen, gapLen := 8.0, 5.0
		ux, uy := dx/length, dy/length
		for pos := 0.0; pos < length; pos += dashLen + gapLen {
			end := math.Min(pos+dashLen, length)
			drawSolidSegment(img, x1+ux*pos, y1+uy*pos, x1+ux*end, y1+uy*end, width, col)
		}
		return
	}
	drawSolidSegment(img, x1, y1, x2, y2, width, col)
}

func drawSolidSegment(img *image.RGBA, x1, y1, x2, y2, width float64, col color.RGBA) {
	dx, dy := x2-x1, y2-y1
	length := math.Hypot(dx, dy)
	if length < 0.01 {
		return
	}
	if width < 0.8 {
		width = 0.8
	}
	nx, ny := -dy/length*(width/2), dx/length*(width/2)
	b := img.Bounds()
	var z vector.Rasterizer
	z.Reset(b.Dx(), b.Dy())
	z.MoveTo(float32(x1+nx), float32(y1+ny))
	z.LineTo(float32(x2+nx), float32(y2+ny))
	z.LineTo(float32(x2-nx), float32(y2-ny))
	z.LineTo(float32(x1-nx), float32(y1-ny))
	z.ClosePath()
	z.Draw(img, b, image.NewUniform(col), image.Point{})
}

func drawArrowhead(img *image.RGBA, x1, y1, x2, y2, size float64, col color.RGBA) {
	angle := math.Atan2(y2-y1, x2-x1)
	ax1 := x2 - size*math.Cos(angle-0.45)
	ay1 := y2 - size*math.Sin(angle-0.45)
	ax2 := x2 - size*math.Cos(angle+0.45)
	ay2 := y2 - size*math.Sin(angle+0.45)
	drawSolidSegment(img, x2, y2, ax1, ay1, 1.6, col)
	drawSolidSegment(img, x2, y2, ax2, ay2, 1.6, col)
}

func drawText(img *image.RGBA, face font.Face, x, y int, text string, col color.RGBA) {
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(text)
}

func drawWrappedText(img *image.RGBA, face font.Face, x, y, maxW int, text string, col color.RGBA, lineH int) {
	if maxW <= 0 || text == "" {
		return
	}
	lines := strings.Split(text, "\n")
	curY := y
	for _, rawLine := range lines {
		var line strings.Builder
		for _, r := range rawLine {
			cand := line.String() + string(r)
			adv := font.MeasureString(face, cand).Ceil()
			if adv > maxW && line.Len() > 0 {
				drawText(img, face, x, curY, line.String(), col)
				curY += lineH
				line.Reset()
			}
			line.WriteRune(r)
		}
		if line.Len() > 0 {
			drawText(img, face, x, curY, line.String(), col)
			curY += lineH
		}
	}
}
