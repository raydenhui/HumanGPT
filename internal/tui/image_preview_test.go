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
