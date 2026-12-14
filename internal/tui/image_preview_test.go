package tui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

func makeTestPNGURI(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 30), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestRenderInlineImagePreviewAndSaveTemp(t *testing.T) {
	uri := makeTestPNGURI(t)

	preview, meta, ok := RenderInlineImagePreview(uri, 16, 6)
	if !ok || meta != "png 8x8" || !strings.Contains(preview, "▀") {
		t.Fatalf("ok=%v meta=%q preview=%q", ok, meta, preview)
	}

	// Non-data URLs must never be fetched or rendered.
	if _, _, ok := RenderInlineImagePreview("https://example.com/cat.png", 16, 6); ok {
		t.Fatal("expected https URL to be ignored by RenderInlineImagePreview")
	}

	path, err := SaveInlineImageTemp(uri)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if !strings.HasSuffix(path, ".png") {
		t.Fatalf("unexpected temp path: %q", path)
	}
}

func TestParseDataURIAndAlphaCompositedPreview(t *testing.T) {
	// Non-Go-decoded image formats (like SVG) can still be saved for external viewers.
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"></svg>`
	svgURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
	ext, raw, err := ParseDataURI(svgURI)
	if err != nil || ext != "svg" || string(raw) != svg {
		t.Fatalf("ParseDataURI svg ext=%q err=%v", ext, err)
	}
	svgPath, err := SaveInlineImageTemp(svgURI)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(svgPath)
	if !strings.HasSuffix(svgPath, ".svg") {
		t.Fatalf("expected .svg temp file, got %q", svgPath)
	}

	// Transparent PNG composites cleanly onto dark slate (17, 24, 39) during area sampling.
	trans := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var buf bytes.Buffer
	if err := png.Encode(&buf, trans); err != nil {
		t.Fatal(err)
	}
	transURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	preview, meta, ok := RenderInlineImagePreview(transURI, 4, 2)
	if !ok || meta != "png 8x8" || !strings.Contains(preview, "17;24;39") {
		t.Fatalf("expected alpha composite onto 17;24;39, ok=%v meta=%q preview=%q", ok, meta, preview)
	}
}
