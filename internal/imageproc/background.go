package imageproc

import (
	"image"
	"math"
	"sort"
)

type rgb struct {
	r, g, b uint8
}

type rowBackdrop struct {
	left  []rgb
	right []rgb
	width int
}

func removeBackground(img *image.NRGBA, tolerance int) error {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	if width < 2 || height < 2 {
		return ErrBackground
	}

	original := cloneNRGBA(img)
	model := fitRowBackdrop(img)
	matchTol := float64(tolerance)
	growTol := matchTol + 8
	localTol := math.Max(16, matchTol*0.7)
	pixelCount := width * height
	background := make([]byte, pixelCount)
	queue := make([]int, 0, pixelCount)

	keep := func(x, y int) bool {
		return keepSubjectPixel(pixelRGB(original, x, y), model.at(x, y), matchTol)
	}

	tryEnqueue := func(index int, from *rgb) {
		if background[index] == 1 {
			return
		}
		x := index % width
		y := index / width
		if keep(x, y) {
			return
		}
		color := pixelRGB(original, x, y)
		dist := colorDistance(color, model.at(x, y))
		if dist > growTol {
			return
		}
		if from != nil && dist > matchTol && colorDistance(color, *from) > localTol {
			return
		}
		background[index] = 1
		queue = append(queue, index)
	}

	seedBorder := func(x, y int) {
		if keep(x, y) {
			return
		}
		if colorDistance(pixelRGB(original, x, y), model.at(x, y)) <= matchTol {
			tryEnqueue(y*width+x, nil)
		}
	}
	for x := 0; x < width; x++ {
		seedBorder(x, 0)
		seedBorder(x, height-1)
	}
	for y := 0; y < height; y++ {
		seedBorder(0, y)
		seedBorder(width-1, y)
	}

	for head := 0; head < len(queue); head++ {
		index := queue[head]
		x := index % width
		y := index / width
		current := pixelRGB(original, x, y)
		if x > 0 {
			tryEnqueue(index-1, &current)
		}
		if x < width-1 {
			tryEnqueue(index+1, &current)
		}
		if y > 0 {
			tryEnqueue(index-width, &current)
		}
		if y < height-1 {
			tryEnqueue(index+width, &current)
		}
	}

	growBackdrop(original, background, model, matchTol, width, height, keep)
	removeBackdropPockets(original, background, model, matchTol, width, height, keep)
	restoreSubjectHoles(original, background, model, matchTol, width, height)
	removeBackdropSpecks(original, background, model, matchTol, width, height)
	removed := applyBackdropMask(img, original, background, model, matchTol, keep)
	defringeBackdrop(img, original, model, matchTol, keep)
	restoreSubjectPixels(img, original, model, matchTol)
	clearLeftoverFringe(img, original, model, matchTol, keep)
	despillEdges(img, original, model, matchTol)
	if removed < int(float64(pixelCount)*0.08) {
		return ErrBackground
	}
	return nil
}

func fitRowBackdrop(img *image.NRGBA) rowBackdrop {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	band := maxInt(2, int(math.Round(float64(width)*0.03)))
	model := rowBackdrop{
		left:  make([]rgb, height),
		right: make([]rgb, height),
		width: width,
	}

	topLeft := medianPatch(img, 0, 0, band, maxInt(2, height/12))
	topRight := medianPatch(img, width-band, 0, width, maxInt(2, height/12))
	for y := 0; y < height; y++ {
		left := medianPatch(img, 0, y, band, y+1)
		right := medianPatch(img, width-band, y, width, y+1)
		fallbackLeft, fallbackRight := topLeft, topRight
		if y > 0 {
			fallbackLeft, fallbackRight = model.left[y-1], model.right[y-1]
		}
		model.left[y] = stableBackdropSample(left, fallbackLeft)
		model.right[y] = stableBackdropSample(right, fallbackRight)
	}

	repairEdge(model.left)
	repairEdge(model.right)
	return model
}

func stableBackdropSample(sample, fallback rgb) rgb {
	if looksLikeSkin(sample) || looksLikeShirt(sample) {
		return fallback
	}
	return sample
}

func repairEdge(edge []rgb) {
	if len(edge) == 0 {
		return
	}
	for y := 1; y < len(edge); y++ {
		if colorDistance(edge[y], edge[y-1]) > 32 {
			edge[y] = edge[y-1]
		}
	}
	for y := len(edge) - 2; y >= 0; y-- {
		if colorDistance(edge[y], edge[y+1]) > 32 {
			edge[y] = edge[y+1]
		}
	}
}

func (m rowBackdrop) at(x, y int) rgb {
	if y < 0 {
		y = 0
	}
	if y >= len(m.left) {
		y = len(m.left) - 1
	}
	t := 0.0
	if m.width > 1 {
		t = float64(x) / float64(m.width-1)
	}
	return rgb{
		r: clampByte(float64(m.left[y].r) + (float64(m.right[y].r)-float64(m.left[y].r))*t),
		g: clampByte(float64(m.left[y].g) + (float64(m.right[y].g)-float64(m.left[y].g))*t),
		b: clampByte(float64(m.left[y].b) + (float64(m.right[y].b)-float64(m.left[y].b))*t),
	}
}

func growBackdrop(img *image.NRGBA, background []byte, model rowBackdrop, matchTol float64, width, height int, keep func(int, int) bool) {
	queue := make([]int, 0, width*height)
	for i, mark := range background {
		if mark == 1 {
			queue = append(queue, i)
		}
	}
	for head := 0; head < len(queue); head++ {
		index := queue[head]
		x := index % width
		y := index / width
		current := pixelRGB(img, x, y)
		try := func(next int) {
			if background[next] == 1 {
				return
			}
			nx := next % width
			ny := next / width
			if keep(nx, ny) {
				return
			}
			color := pixelRGB(img, nx, ny)
			if colorDistance(color, current) <= matchTol && colorDistance(color, model.at(nx, ny)) <= matchTol+6 {
				background[next] = 1
				queue = append(queue, next)
			}
		}
		if x > 0 {
			try(index - 1)
		}
		if x < width-1 {
			try(index + 1)
		}
		if y > 0 {
			try(index - width)
		}
		if y < height-1 {
			try(index + width)
		}
	}
}

func removeBackdropPockets(img *image.NRGBA, background []byte, model rowBackdrop, matchTol float64, width, height int, keep func(int, int) bool) {
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			index := y*width + x
			if background[index] == 1 || keep(x, y) {
				continue
			}
			if colorDistance(pixelRGB(img, x, y), model.at(x, y)) <= matchTol {
				background[index] = 1
			}
		}
	}
}

func restoreSubjectHoles(img *image.NRGBA, background []byte, model rowBackdrop, matchTol float64, width, height int) {
	seen := make([]byte, len(background))
	for start := range background {
		if background[start] == 0 || seen[start] == 1 {
			continue
		}
		queue := []int{start}
		seen[start] = 1
		component := []int{start}
		touchesBorder := false
		subjectVotes := 0
		for head := 0; head < len(queue); head++ {
			index := queue[head]
			x := index % width
			y := index / width
			if x == 0 || y == 0 || x == width-1 || y == height-1 {
				touchesBorder = true
			}
			color := pixelRGB(img, x, y)
			if keepSubjectPixel(color, model.at(x, y), matchTol) || colorDistance(color, model.at(x, y)) > matchTol+8 {
				subjectVotes++
			}
			neighbors := [4]int{index - 1, index + 1, index - width, index + width}
			valid := [4]bool{x > 0, x < width-1, y > 0, y < height-1}
			for i, next := range neighbors {
				if !valid[i] || seen[next] == 1 || background[next] == 0 {
					continue
				}
				seen[next] = 1
				queue = append(queue, next)
				component = append(component, next)
			}
		}
		if !touchesBorder && subjectVotes*2 >= len(component) {
			for _, index := range component {
				background[index] = 0
			}
		}
	}
}

func restoreSubjectPixels(img, original *image.NRGBA, model rowBackdrop, matchTol float64) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			offset := img.PixOffset(x, y)
			if img.Pix[offset+3] > 12 {
				continue
			}
			src := original.PixOffset(x, y)
			color := rgb{r: original.Pix[src], g: original.Pix[src+1], b: original.Pix[src+2]}
			dist := colorDistance(color, model.at(x, y))
			if !keepSubjectPixel(color, model.at(x, y), matchTol) && dist <= matchTol+8 {
				continue
			}
			img.Pix[offset] = original.Pix[src]
			img.Pix[offset+1] = original.Pix[src+1]
			img.Pix[offset+2] = original.Pix[src+2]
			img.Pix[offset+3] = original.Pix[src+3]
		}
	}
}

func cloneNRGBA(src *image.NRGBA) *image.NRGBA {
	dst := image.NewNRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func removeBackdropSpecks(img *image.NRGBA, background []byte, model rowBackdrop, matchTol float64, width, height int) {
	maxSpeck := maxInt(32, (width*height)/1200)
	seen := make([]byte, len(background))
	for start := range background {
		if background[start] == 1 || seen[start] == 1 {
			continue
		}
		queue := []int{start}
		seen[start] = 1
		component := []int{start}
		backdropVotes := 0
		for head := 0; head < len(queue); head++ {
			index := queue[head]
			x := index % width
			y := index / width
			if colorDistance(pixelRGB(img, x, y), model.at(x, y)) <= matchTol+6 {
				backdropVotes++
			}
			neighbors := [4]int{index - 1, index + 1, index - width, index + width}
			valid := [4]bool{x > 0, x < width-1, y > 0, y < height-1}
			for i, next := range neighbors {
				if !valid[i] || seen[next] == 1 || background[next] == 1 {
					continue
				}
				seen[next] = 1
				queue = append(queue, next)
				component = append(component, next)
			}
		}
		if len(component) <= maxSpeck && backdropVotes*2 >= len(component) {
			for _, index := range component {
				background[index] = 1
			}
		}
	}
}

func applyBackdropMask(img, original *image.NRGBA, background []byte, model rowBackdrop, matchTol float64, keep func(int, int) bool) int {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	removed := 0
	feather := math.Max(10, matchTol*0.35)

	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			index := y*width + x
			offset := img.PixOffset(x, y)
			if background[index] == 1 {
				img.Pix[offset] = 0
				img.Pix[offset+1] = 0
				img.Pix[offset+2] = 0
				img.Pix[offset+3] = 0
				removed++
				continue
			}
			if keep(x, y) || !touchesBackground(background, width, height, x, y) {
				continue
			}
			dist := colorDistance(pixelRGB(original, x, y), model.at(x, y))
			if dist >= matchTol+feather {
				continue
			}
			alpha := clampFloat((dist-(matchTol-feather))/(feather*2), 0, 1)
			img.Pix[offset+3] = uint8(math.Round(alpha * 255))
			if img.Pix[offset+3] == 0 {
				img.Pix[offset] = 0
				img.Pix[offset+1] = 0
				img.Pix[offset+2] = 0
				removed++
			}
		}
	}
	return removed
}

func defringeBackdrop(img, original *image.NRGBA, model rowBackdrop, matchTol float64, keep func(int, int) bool) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	limit := matchTol + 10
	for pass := 0; pass < 2; pass++ {
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				offset := img.PixOffset(x, y)
				if img.Pix[offset+3] == 0 || keep(x, y) || !touchesTransparent(img, width, height, x, y) {
					continue
				}
				dist := colorDistance(pixelRGB(original, x, y), model.at(x, y))
				if dist >= limit {
					continue
				}
				alpha := clampFloat(dist/limit, 0, 1)
				img.Pix[offset+3] = uint8(math.Round(alpha * float64(img.Pix[offset+3])))
				if img.Pix[offset+3] < 12 {
					img.Pix[offset] = 0
					img.Pix[offset+1] = 0
					img.Pix[offset+2] = 0
					img.Pix[offset+3] = 0
				}
			}
		}
	}
}

func despillEdges(img, original *image.NRGBA, model rowBackdrop, matchTol float64) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	limit := matchTol + 36
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			offset := img.PixOffset(x, y)
			if img.Pix[offset+3] == 0 || !touchesTransparent(img, width, height, x, y) {
				continue
			}
			color := pixelRGB(original, x, y)
			backdrop := model.at(x, y)
			dist := colorDistance(color, backdrop)
			if dist >= limit {
				continue
			}
			bestDist := dist
			best := color
			check := func(nx, ny int) {
				if img.Pix[img.PixOffset(nx, ny)+3] == 0 {
					return
				}
				neighbor := pixelRGB(original, nx, ny)
				neighborDist := colorDistance(neighbor, model.at(nx, ny))
				if neighborDist > bestDist+8 {
					bestDist = neighborDist
					best = neighbor
				}
			}
			if x > 0 {
				check(x-1, y)
			}
			if x < width-1 {
				check(x+1, y)
			}
			if y > 0 {
				check(x, y-1)
			}
			if y < height-1 {
				check(x, y+1)
			}
			if bestDist <= dist+8 {
				continue
			}
			mix := clampFloat((limit-dist)/limit, 0.25, 0.8)
			img.Pix[offset] = clampByte(float64(color.r)*(1-mix) + float64(best.r)*mix)
			img.Pix[offset+1] = clampByte(float64(color.g)*(1-mix) + float64(best.g)*mix)
			img.Pix[offset+2] = clampByte(float64(color.b)*(1-mix) + float64(best.b)*mix)
		}
	}
}

func clearLeftoverFringe(img, original *image.NRGBA, model rowBackdrop, matchTol float64, keep func(int, int) bool) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	limit := matchTol + 4
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			offset := img.PixOffset(x, y)
			if img.Pix[offset+3] == 0 || keep(x, y) || !touchesTransparent(img, width, height, x, y) {
				continue
			}
			if colorDistance(pixelRGB(original, x, y), model.at(x, y)) > limit {
				continue
			}
			img.Pix[offset] = 0
			img.Pix[offset+1] = 0
			img.Pix[offset+2] = 0
			img.Pix[offset+3] = 0
		}
	}
}

func keepSubjectPixel(color, backdrop rgb, matchTol float64) bool {
	dist := colorDistance(color, backdrop)
	if looksLikeShirt(color) && dist > 22 {
		return true
	}
	if looksLikeSkin(color) && dist > math.Min(matchTol, 28) {
		return true
	}
	return false
}

func looksLikeSkin(color rgb) bool {
	r, g, b := int(color.r), int(color.g), int(color.b)
	return r >= g-4 && g >= b-6 && r-b >= 22 && g < 220 && r < 245
}

func looksLikeShirt(color rgb) bool {
	minC := minByte(color.r, minByte(color.g, color.b))
	maxC := maxByte(color.r, maxByte(color.g, color.b))
	return minC >= 175 && int(maxC)-int(minC) <= 42
}

func touchesTransparent(img *image.NRGBA, width, height, x, y int) bool {
	check := func(nx, ny int) bool {
		return img.Pix[img.PixOffset(nx, ny)+3] == 0
	}
	if x > 0 && check(x-1, y) {
		return true
	}
	if x < width-1 && check(x+1, y) {
		return true
	}
	if y > 0 && check(x, y-1) {
		return true
	}
	if y < height-1 && check(x, y+1) {
		return true
	}
	return false
}

func touchesBackground(background []byte, width, height, x, y int) bool {
	if x > 0 && background[y*width+x-1] == 1 {
		return true
	}
	if x < width-1 && background[y*width+x+1] == 1 {
		return true
	}
	if y > 0 && background[(y-1)*width+x] == 1 {
		return true
	}
	if y < height-1 && background[(y+1)*width+x] == 1 {
		return true
	}
	return false
}

func pixelRGB(img *image.NRGBA, x, y int) rgb {
	offset := img.PixOffset(x, y)
	return rgb{r: img.Pix[offset], g: img.Pix[offset+1], b: img.Pix[offset+2]}
}

func medianPatch(img *image.NRGBA, x0, y0, x1, y1 int) rgb {
	rs, gs, bs := make([]int, 0), make([]int, 0), make([]int, 0)
	bounds := img.Bounds()
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x < 0 || y < 0 || x >= bounds.Dx() || y >= bounds.Dy() {
				continue
			}
			color := pixelRGB(img, x, y)
			rs = append(rs, int(color.r))
			gs = append(gs, int(color.g))
			bs = append(bs, int(color.b))
		}
	}
	if len(rs) == 0 {
		return rgb{}
	}
	return rgb{r: uint8(medianInts(rs)), g: uint8(medianInts(gs)), b: uint8(medianInts(bs))}
}

func colorDistance(a, b rgb) float64 {
	dr := float64(a.r) - float64(b.r)
	dg := float64(a.g) - float64(b.g)
	db := float64(a.b) - float64(b.b)
	return math.Sqrt(dr*dr + dg*dg + db*db)
}

func medianInts(values []int) int {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)
	return sorted[len(sorted)/2]
}

func clampByte(value float64) uint8 {
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return uint8(math.Round(value))
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minByte(a, b uint8) uint8 {
	if a < b {
		return a
	}
	return b
}

func maxByte(a, b uint8) uint8 {
	if a > b {
		return a
	}
	return b
}
