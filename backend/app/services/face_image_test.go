package services

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func jpegOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x += 7 {
		img.Set(x, x%h, color.White)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestFaceImageShrinksLargePhotos(t *testing.T) {
	out := faceImage(jpegOf(t, 3000, 2000))
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != FaceImageMaxSide || cfg.Height != 682 {
		t.Fatalf("size = %dx%d", cfg.Width, cfg.Height)
	}
	tall := faceImage(jpegOf(t, 1080, 1920))
	cfg, _, _ = image.DecodeConfig(bytes.NewReader(tall))
	if cfg.Height != FaceImageMaxSide || cfg.Width != 576 {
		t.Fatalf("portrait size = %dx%d", cfg.Width, cfg.Height)
	}
}

func TestFaceImageLeavesSmallOrUnknownImagesAlone(t *testing.T) {
	small := jpegOf(t, 800, 600)
	if !bytes.Equal(faceImage(small), small) {
		t.Fatal("changed a small image")
	}
	junk := []byte("not an image")
	if !bytes.Equal(faceImage(junk), junk) {
		t.Fatal("changed bytes that are not an image")
	}
}
