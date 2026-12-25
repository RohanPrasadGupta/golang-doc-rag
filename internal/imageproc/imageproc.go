package imageproc

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	MaxInputBytes    = 10 << 20
	MaxPixels        = 40_000_000
	MaxOutputSide    = 8192
	defaultQuality   = 0.86
	defaultTolerance = 46
	defaultFill      = "#ffffff"
)

var (
	ErrUnsupported = errors.New("only PNG, JPEG, or WebP images are supported")
	ErrInvalid     = errors.New("invalid image options")
	ErrTooLarge    = errors.New("image is too large to process")
	ErrBackground  = errors.New("could not detect a clear backdrop. Try a photo with empty space above the subject, or raise tolerance")
)

type CropRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type Options struct {
	RemoveBackground bool      `json:"removeBackground"`
	BgTolerance      int       `json:"bgTolerance"`
	Crop             *CropRect `json:"crop"`
	Align            string    `json:"align"`
	Width            *int      `json:"width"`
	Height           *int      `json:"height"`
	Fit              string    `json:"fit"`
	Format           string    `json:"format"`
	Quality          float64   `json:"quality"`
	TargetKb         *float64  `json:"targetKb"`
	FillColor        string    `json:"fillColor"`
	Transparent      bool      `json:"transparent"`
}

type Result struct {
	Data        []byte
	ContentType string
	Width       int
	Height      int
	Quality     float64
	Warning     string
}

func Process(data []byte, opts Options) (*Result, error) {
	if len(data) == 0 {
		return nil, ErrUnsupported
	}
	if len(data) > MaxInputBytes {
		return nil, fmt.Errorf("%w: maximum upload size is 10MB", ErrTooLarge)
	}
	if !isSupportedImage(data) {
		return nil, ErrUnsupported
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, ErrUnsupported
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > MaxPixels {
		return nil, fmt.Errorf("%w: image dimensions are too large", ErrTooLarge)
	}

	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrUnsupported
	}

	img := toNRGBA(src)
	normalized, err := normalizeOptions(opts)
	if err != nil {
		return nil, err
	}

	if normalized.RemoveBackground {
		if err := removeBackground(img, normalized.BgTolerance); err != nil {
			return nil, err
		}
	}

	cropped := cropImage(img, normalized.Crop)
	destW, destH := outputSize(cropped.Bounds(), normalized.Width, normalized.Height)
	if destW > MaxOutputSide || destH > MaxOutputSide {
		return nil, fmt.Errorf("%w: output size cannot exceed %dpx", ErrTooLarge, MaxOutputSide)
	}

	fill, err := parseFillColor(normalized.FillColor)
	if err != nil {
		return nil, err
	}

	rendered := render(cropped, destW, destH, normalized.Fit, normalized.Align, fill, normalized.Format, normalized.Transparent)
	return encodeResult(rendered, normalized)
}

func normalizeOptions(opts Options) (Options, error) {
	if opts.BgTolerance <= 0 {
		opts.BgTolerance = defaultTolerance
	}
	if opts.BgTolerance < 18 {
		opts.BgTolerance = 18
	}
	if opts.BgTolerance > 72 {
		opts.BgTolerance = 72
	}
	if opts.Quality <= 0 {
		opts.Quality = defaultQuality
	}
	opts.Quality = clampFloat(opts.Quality, 0.1, 1)
	if strings.TrimSpace(opts.Align) == "" {
		opts.Align = "center"
	}
	if !validAlign(opts.Align) {
		return Options{}, fmt.Errorf("%w: unknown align value", ErrInvalid)
	}
	if strings.TrimSpace(opts.Fit) == "" {
		opts.Fit = "cover"
	}
	switch opts.Fit {
	case "contain", "cover", "stretch":
	default:
		return Options{}, fmt.Errorf("%w: fit must be contain, cover, or stretch", ErrInvalid)
	}
	format, err := normalizeFormat(opts.Format)
	if err != nil {
		return Options{}, err
	}
	opts.Format = format
	if strings.TrimSpace(opts.FillColor) == "" {
		opts.FillColor = defaultFill
	}
	if opts.Width != nil && *opts.Width < 1 {
		opts.Width = nil
	}
	if opts.Height != nil && *opts.Height < 1 {
		opts.Height = nil
	}
	if (opts.Width == nil) != (opts.Height == nil) {
		return Options{}, fmt.Errorf("%w: width and height must both be set", ErrInvalid)
	}
	if opts.Crop != nil {
		if opts.Crop.Width <= 0 || opts.Crop.Height <= 0 {
			return Options{}, fmt.Errorf("%w: crop size must be positive", ErrInvalid)
		}
	}
	if opts.TargetKb != nil && *opts.TargetKb <= 0 {
		opts.TargetKb = nil
	}
	return opts, nil
}

func normalizeFormat(format string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "png", "image/png":
		return "image/png", nil
	case "jpg", "jpeg", "image/jpeg":
		return "image/jpeg", nil
	case "webp", "image/webp":
		return "image/webp", nil
	default:
		return "", fmt.Errorf("%w: format must be PNG, JPEG, or WebP", ErrInvalid)
	}
}

func validAlign(align string) bool {
	switch align {
	case "top-left", "top", "top-right", "left", "center", "right", "bottom-left", "bottom", "bottom-right":
		return true
	default:
		return false
	}
}

func isSupportedImage(data []byte) bool {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		return true
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return true
	}
	return false
}

func toNRGBA(src image.Image) *image.NRGBA {
	bounds := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	for y := 0; y < bounds.Dy(); y++ {
		for x := 0; x < bounds.Dx(); x++ {
			dst.Set(x, y, src.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return dst
}

func cropImage(src *image.NRGBA, crop *CropRect) *image.NRGBA {
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	rect := image.Rect(0, 0, width, height)
	if crop != nil {
		x := clampInt(int(math.Round(crop.X*float64(width))), 0, width-1)
		y := clampInt(int(math.Round(crop.Y*float64(height))), 0, height-1)
		w := clampInt(int(math.Round(crop.Width*float64(width))), 1, width-x)
		h := clampInt(int(math.Round(crop.Height*float64(height))), 1, height-y)
		rect = image.Rect(x, y, x+w, y+h)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	for y := 0; y < rect.Dy(); y++ {
		srcOff := src.PixOffset(rect.Min.X, rect.Min.Y+y)
		dstOff := dst.PixOffset(0, y)
		copy(dst.Pix[dstOff:dstOff+rect.Dx()*4], src.Pix[srcOff:srcOff+rect.Dx()*4])
	}
	return dst
}

func outputSize(bounds image.Rectangle, width, height *int) (int, int) {
	if width != nil && height != nil {
		return *width, *height
	}
	return bounds.Dx(), bounds.Dy()
}

func parseFillColor(value string) (color.NRGBA, error) {
	raw := strings.TrimPrefix(strings.TrimSpace(value), "#")
	if len(raw) != 6 {
		return color.NRGBA{}, fmt.Errorf("%w: fill color must be a hex value like #ffffff", ErrInvalid)
	}
	var rgb [3]uint8
	for i := 0; i < 3; i++ {
		var n uint8
		for j := 0; j < 2; j++ {
			c := raw[i*2+j]
			n <<= 4
			switch {
			case c >= '0' && c <= '9':
				n |= c - '0'
			case c >= 'a' && c <= 'f':
				n |= c - 'a' + 10
			case c >= 'A' && c <= 'F':
				n |= c - 'A' + 10
			default:
				return color.NRGBA{}, fmt.Errorf("%w: fill color must be a hex value like #ffffff", ErrInvalid)
			}
		}
		rgb[i] = n
	}
	return color.NRGBA{R: rgb[0], G: rgb[1], B: rgb[2], A: 255}, nil
}

func clampInt(value, min, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func clampFloat(value, min, max float64) float64 {
	return math.Min(max, math.Max(min, value))
}
