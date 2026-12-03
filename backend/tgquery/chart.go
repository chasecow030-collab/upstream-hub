package tgquery

import (
	"github.com/bejix/upstream-hub/backend/mainsite"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
)

// Row numbers match the numbered groups in the accompanying caption.
var digits = []string{"010110010010111", "110001010100111", "110001010001110", "101101111001001", "111100110001110", "011100110101010", "111001010010010", "010101010101010"}

func drawChart(w io.Writer, groups []mainsite.Group) error {
	chart := image.NewRGBA(image.Rect(0, 0, 646, 24+28*len(groups)))
	fill := func(r image.Rectangle, c color.RGBA) {
		draw.Draw(chart, r, image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(chart.Bounds(), color.RGBA{248, 250, 249, 255})
	palette := map[string]color.RGBA{"健康": {35, 156, 104, 255}, "警告": {219, 160, 41, 255}, "异常": {207, 76, 62, 255}}
	for i, g := range groups {
		y := 12 + i*28
		for k, p := range digits[i] {
			if p == '1' {
				x0, y0 := 10+3*(k%3), y+1+3*(k/3)
				fill(image.Rect(x0, y0, x0+3, y0+3), color.RGBA{28, 47, 38, 255})
			}
		}
		for col := 0; col < 30; col++ {
			c := color.RGBA{207, 216, 211, 255}
			idx := col + len(g.History) - 30
			if idx >= 0 {
				if known, ok := palette[g.History[idx]]; ok {
					c = known
				}
			}
			x := 34 + 20*col
			fill(image.Rect(x, y, x+17, y+18), c)
		}
	}
	return png.Encode(w, chart)
}
