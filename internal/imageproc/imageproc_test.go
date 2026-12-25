package imageproc

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestProcessResizesPNG(t *testing.T) {
	src := solidPNG(t, 40, 20, color.NRGBA{R: 20, G: 80, B: 180, A: 255})
	width, height := 10, 10
	result, err := Process(src, Options{
		Width:  &width,
		Height: &height,
		Fit:    "cover",
		Align:  "center",
		Format: "image/png",
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if result.Width != 10 || result.Height != 10 {
		t.Fatalf("got %dx%d, want 10x10", result.Width, result.Height)
	}
	if result.ContentType != "image/png" {
		t.Fatalf("content type %s", result.ContentType)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(result.Data))
	if err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if cfg.Width != 10 || cfg.Height != 10 {
		t.Fatalf("encoded %dx%d", cfg.Width, cfg.Height)
	}
}

func TestProcessJPEGTargetKb(t *testing.T) {
	src := noisyPNG(t, 120, 80)
	target := 8.0
	result, err := Process(src, Options{
		Format:   "image/jpeg",
		Quality:  0.92,
		TargetKb: &target,
		Fit:      "stretch",
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if result.ContentType != "image/jpeg" {
		t.Fatalf("content type %s", result.ContentType)
	}
	if len(result.Data) == 0 {
		t.Fatal("empty jpeg")
	}
}

func TestRemoveGradientBackdropKeepsShirt(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 80, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 80; x++ {
			t := float64(x) / 79
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(120 + 110*t),
				G: uint8(40 + 90*t),
				B: uint8(170 + 40*t),
				A: 255,
			})
		}
	}
	for y := 28; y < 80; y++ {
		for x := 24; x < 56; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 246, G: 246, B: 246, A: 255})
		}
	}
	for y := 12; y < 30; y++ {
		for x := 30; x < 50; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 214, G: 176, B: 148, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	result, err := Process(buf.Bytes(), Options{
		RemoveBackground: true,
		BgTolerance:      46,
		Format:           "image/png",
		Fit:              "stretch",
		Transparent:      true,
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	decoded, err := png.Decode(bytes.NewReader(result.Data))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, leftAlpha := decoded.At(3, 8).RGBA()
	_, _, _, rightAlpha := decoded.At(76, 8).RGBA()
	if leftAlpha != 0 || rightAlpha != 0 {
		t.Fatalf("expected both gradient sides to clear, left=%d right=%d", leftAlpha, rightAlpha)
	}
	_, _, _, shirtAlpha := decoded.At(40, 60).RGBA()
	if shirtAlpha == 0 {
		t.Fatal("white shirt pixels were removed")
	}
	_, _, _, faceAlpha := decoded.At(40, 20).RGBA()
	if faceAlpha == 0 {
		t.Fatal("subject pixels were removed")
	}
}

func TestRemoveStudioBackdrop(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 168, G: 92, B: 196, A: 255})
		}
	}
	for y := 14; y < 40; y++ {
		for x := 12; x < 28; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 232, G: 214, B: 196, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	result, err := Process(buf.Bytes(), Options{
		RemoveBackground: true,
		BgTolerance:      46,
		Format:           "image/png",
		Fit:              "stretch",
		Transparent:      true,
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	decoded, err := png.Decode(bytes.NewReader(result.Data))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, topAlpha := decoded.At(2, 2).RGBA()
	if topAlpha != 0 {
		t.Fatalf("expected transparent backdrop, alpha=%d", topAlpha)
	}
	_, _, _, subjectAlpha := decoded.At(20, 30).RGBA()
	if subjectAlpha == 0 {
		t.Fatal("subject pixels were removed")
	}
}

func TestHigherToleranceKeepsSkin(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 96, 96))
	for y := 0; y < 96; y++ {
		for x := 0; x < 96; x++ {
			t := float64(x) / 95
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(130 + 110*t),
				G: uint8(48 + 120*t),
				B: uint8(160 + 40*t),
				A: 255,
			})
		}
	}
	for y := 34; y < 96; y++ {
		for x := 28; x < 68; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 236, G: 232, B: 228, A: 255})
		}
	}
	for y := 16; y < 40; y++ {
		for x := 34; x < 62; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 210, G: 170, B: 144, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	result, err := Process(buf.Bytes(), Options{
		RemoveBackground: true,
		BgTolerance:      64,
		Format:           "image/png",
		Fit:              "stretch",
		Transparent:      true,
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(result.Data))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, corner := decoded.At(3, 3).RGBA()
	if corner != 0 {
		t.Fatalf("expected backdrop to clear, alpha=%d", corner)
	}
	_, _, _, face := decoded.At(48, 26).RGBA()
	if face == 0 {
		t.Fatal("skin pixels were removed at higher tolerance")
	}
	_, _, _, shirt := decoded.At(48, 70).RGBA()
	if shirt == 0 {
		t.Fatal("shirt pixels were removed at higher tolerance")
	}
}

func TestFillColorReplacesTransparentPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 180, G: 40, B: 190, A: 255})
		}
	}
	for y := 8; y < 20; y++ {
		for x := 8; x < 16; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 230, G: 220, B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	width, height := 24, 32
	result, err := Process(buf.Bytes(), Options{
		RemoveBackground: true,
		BgTolerance:      46,
		Width:            &width,
		Height:           &height,
		Fit:              "cover",
		Align:            "center",
		Format:           "image/png",
		FillColor:        "#c81e1e",
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(result.Data))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := decoded.At(1, 1).RGBA()
	if a != 0xffff {
		t.Fatalf("expected opaque fill, alpha=%d", a)
	}
	if uint8(r>>8) < 180 || uint8(g>>8) > 50 || uint8(b>>8) > 50 {
		t.Fatalf("expected red fill, got %d %d %d", r>>8, g>>8, b>>8)
	}

	kept, err := Process(buf.Bytes(), Options{
		RemoveBackground: true,
		BgTolerance:      46,
		Format:           "image/png",
		Fit:              "stretch",
		Transparent:      true,
		FillColor:        "#c81e1e",
	})
	if err != nil {
		t.Fatalf("transparent Process: %v", err)
	}
	keptImg, err := png.Decode(bytes.NewReader(kept.Data))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, alpha := keptImg.At(1, 1).RGBA()
	if alpha != 0 {
		t.Fatalf("expected transparent backdrop, alpha=%d", alpha)
	}
}

func TestRejectsNonImage(t *testing.T) {
	_, err := Process([]byte("%PDF-1.4"), Options{Format: "image/png"})
	if err != ErrUnsupported {
		t.Fatalf("got %v, want ErrUnsupported", err)
	}
}

func TestWebPRoundTrip(t *testing.T) {
	src := solidPNG(t, 16, 16, color.NRGBA{R: 10, G: 200, B: 90, A: 255})
	encoded, err := Process(src, Options{Format: "image/webp", Fit: "stretch"})
	if err != nil {
		t.Fatalf("encode webp: %v", err)
	}
	decoded, err := Process(encoded.Data, Options{Format: "image/png", Fit: "stretch"})
	if err != nil {
		t.Fatalf("decode webp: %v", err)
	}
	if decoded.Width != 16 || decoded.Height != 16 {
		t.Fatalf("webp round trip %dx%d", decoded.Width, decoded.Height)
	}
}

func solidPNG(t *testing.T, width, height int, fill color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func noisyPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 17) % 255),
				G: uint8((y * 29) % 255),
				B: uint8((x * y) % 255),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
