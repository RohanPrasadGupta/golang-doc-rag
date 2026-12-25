package imageproc

import (
	"image"
	"image/color"

	xdraw "golang.org/x/image/draw"
)

func render(src *image.NRGBA, destW, destH int, fit, align string, fill color.NRGBA, format string, transparent bool) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, destW, destH))
	keepAlpha := transparent && format != "image/jpeg"
	if !keepAlpha {
		fillNRGBA(dst, fill)
	}

	draw := computeDrawRects(src.Bounds(), destW, destH, fit, align)
	xdraw.CatmullRom.Scale(
		dst,
		image.Rect(draw.dx, draw.dy, draw.dx+draw.dw, draw.dy+draw.dh),
		src,
		image.Rect(draw.sx, draw.sy, draw.sx+draw.sw, draw.sy+draw.sh),
		xdraw.Over,
		nil,
	)
	return dst
}

func fillNRGBA(img *image.NRGBA, fill color.NRGBA) {
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
}

type drawRects struct {
	sx, sy, sw, sh int
	dx, dy, dw, dh int
}

func computeDrawRects(source image.Rectangle, destW, destH int, fit, align string) drawRects {
	srcW, srcH := source.Dx(), source.Dy()
	if fit == "stretch" {
		return drawRects{sx: 0, sy: 0, sw: srcW, sh: srcH, dx: 0, dy: 0, dw: destW, dh: destH}
	}

	ax, ay := alignFactors(align)
	sourceRatio := float64(srcW) / float64(srcH)
	destRatio := float64(destW) / float64(destH)

	if fit == "cover" {
		sw, sh := srcW, srcH
		if sourceRatio > destRatio {
			sw = int(float64(srcH) * destRatio)
		} else {
			sh = int(float64(srcW) / destRatio)
		}
		if sw < 1 {
			sw = 1
		}
		if sh < 1 {
			sh = 1
		}
		sx := int(float64(srcW-sw) * ax)
		sy := int(float64(srcH-sh) * ay)
		return drawRects{sx: sx, sy: sy, sw: sw, sh: sh, dx: 0, dy: 0, dw: destW, dh: destH}
	}

	scale := minFloat(float64(destW)/float64(srcW), float64(destH)/float64(srcH))
	dw := int(float64(srcW) * scale)
	dh := int(float64(srcH) * scale)
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	return drawRects{
		sx: 0, sy: 0, sw: srcW, sh: srcH,
		dx: int(float64(destW-dw) * ax),
		dy: int(float64(destH-dh) * ay),
		dw: dw, dh: dh,
	}
}

func alignFactors(align string) (float64, float64) {
	x := 0.5
	if hasSuffix(align, "left") {
		x = 0
	} else if hasSuffix(align, "right") {
		x = 1
	}
	y := 0.5
	if hasPrefix(align, "top") {
		y = 0
	} else if hasPrefix(align, "bottom") {
		y = 1
	}
	return x, y
}

func hasPrefix(value, prefix string) bool {
	return len(value) >= len(prefix) && value[:len(prefix)] == prefix
}

func hasSuffix(value, suffix string) bool {
	return len(value) >= len(suffix) && value[len(value)-len(suffix):] == suffix
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
