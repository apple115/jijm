package app

import "github.com/egoist/mygo/ui"

func icon(svg string) *ui.SVG { return ui.MustParseSVG([]byte(svg)) }
