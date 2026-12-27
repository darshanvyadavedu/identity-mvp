package services

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png" // a PNG selfie or ID photo decodes too

	"golang.org/x/image/draw"
)

// FaceImageMaxSide is the longest side, in pixels, of an image sent for face
// detection. Azure and AWS find faces well far below it, and a smaller image
// uploads several times faster: the selfie is sent up to three times per check.
const FaceImageMaxSide = 1024

// faceImage returns img as a JPEG no longer than FaceImageMaxSide on its longest
// side, for face detection. An image already small enough, or one that can't be
// decoded, is returned as it is, so the provider still decides.
func faceImage(img []byte) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil || max(cfg.Width, cfg.Height) <= FaceImageMaxSide {
		return img
	}
	src, _, err := image.Decode(bytes.NewReader(img))
	if err != nil {
		return img
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w >= h {
		h, w = h*FaceImageMaxSide/w, FaceImageMaxSide
	} else {
		w, h = w*FaceImageMaxSide/h, FaceImageMaxSide
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 90}); err != nil {
		return img
	}
	return out.Bytes()
}
