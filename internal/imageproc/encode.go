package imageproc

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"

	"github.com/HugoSmits86/nativewebp"
)

func encodeResult(img *image.NRGBA, opts Options) (*Result, error) {
	if opts.TargetKb != nil {
		return encodeToTarget(img, opts)
	}
	data, err := encodeImage(img, opts.Format, opts.Quality)
	if err != nil {
		return nil, err
	}
	return &Result{
		Data:        data,
		ContentType: opts.Format,
		Width:       img.Bounds().Dx(),
		Height:      img.Bounds().Dy(),
		Quality:     outputQuality(opts.Format, opts.Quality),
	}, nil
}

func encodeToTarget(img *image.NRGBA, opts Options) (*Result, error) {
	targetBytes := int(math.Max(1, math.Round(*opts.TargetKb*1024)))
	result := &Result{
		ContentType: opts.Format,
		Width:       img.Bounds().Dx(),
		Height:      img.Bounds().Dy(),
		Quality:     outputQuality(opts.Format, opts.Quality),
	}

	if opts.Format != "image/jpeg" {
		data, err := encodeImage(img, opts.Format, 1)
		if err != nil {
			return nil, err
		}
		result.Data = data
		result.Quality = 1
		if len(data) > targetBytes {
			label := "PNG"
			if opts.Format == "image/webp" {
				label = "WebP"
			}
			result.Warning = fmt.Sprintf("%s output is lossless (%d KB). Switch to JPEG to hit %.0f KB.", label, int(math.Ceil(float64(len(data))/1024)), *opts.TargetKb)
		}
		return result, nil
	}

	high := clampFloat(opts.Quality, 0.12, 1)
	best, err := encodeImage(img, opts.Format, high)
	if err != nil {
		return nil, err
	}
	bestQuality := high
	if len(best) <= targetBytes {
		result.Data = best
		result.Quality = bestQuality
		return result, nil
	}

	low := 0.12
	lowest, err := encodeImage(img, opts.Format, low)
	if err != nil {
		return nil, err
	}
	if len(lowest) < len(best) {
		best = lowest
		bestQuality = low
	}
	if len(lowest) <= targetBytes {
		best = lowest
		bestQuality = low
		for i := 0; i < 8; i++ {
			mid := (low + high) / 2
			blob, err := encodeImage(img, opts.Format, mid)
			if err != nil {
				return nil, err
			}
			if len(blob) <= targetBytes {
				best = blob
				bestQuality = mid
				low = mid
			} else {
				high = mid
			}
		}
	}

	result.Data = best
	result.Quality = bestQuality
	if len(best) > targetBytes {
		result.Warning = fmt.Sprintf("Could not reach %.0f KB at the current pixel size. Try a smaller size or lower quality.", *opts.TargetKb)
	}
	return result, nil
}

func encodeImage(img image.Image, format string, quality float64) ([]byte, error) {
	var buf bytes.Buffer
	switch format {
	case "image/jpeg":
		q := int(math.Round(clampFloat(quality, 0.1, 1) * 100))
		if q < 1 {
			q = 1
		}
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
	case "image/webp":
		if err := nativewebp.Encode(&buf, img, &nativewebp.Options{CompressionLevel: nativewebp.DefaultCompression}); err != nil {
			return nil, err
		}
	default:
		encoder := png.Encoder{CompressionLevel: png.DefaultCompression}
		if err := encoder.Encode(&buf, img); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func outputQuality(format string, quality float64) float64 {
	if format == "image/jpeg" {
		return quality
	}
	return 1
}
