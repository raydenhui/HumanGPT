package tui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"
)

// DecodeDataURI decodes a local base64 data:image/... URI without making network requests.
func DecodeDataURI(dataURI string) (ext string, raw []byte, img image.Image, err error) {
	if !strings.HasPrefix(dataURI, "data:image/") {
		return "", nil, nil, errors.New("not an inline data:image URI")
	}
	rest := strings.TrimPrefix(dataURI, "data:image/")
	semi := strings.IndexByte(rest, ';')
	comma := strings.IndexByte(rest, ',')
	if semi <= 0 || comma < semi || !strings.Contains(rest[semi:comma], "base64") {
		return "", nil, nil, errors.New("unsupported data URI encoding")
	}
	ext = strings.ToLower(strings.TrimSpace(rest[:semi]))
	if ext == "jpeg" {
		ext = "jpg"
	}
	raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(rest[comma+1:]))
	if err != nil {
		return "", nil, nil, err
	}
	img, _, err = image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", nil, nil, err
	}
	return ext, raw, img, nil
}

// RenderInlineImagePreview turns an inline image data URI into a compact
// Unicode half-block truecolor preview suitable for terminal viewports.
func RenderInlineImagePreview(dataURI string, maxCols, maxRows int) (preview, meta string, ok bool) {
	ext, _, img, err := DecodeDataURI(dataURI)
	if err != nil {
		return "", "", false
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 || maxCols <= 0 || maxRows <= 0 {
		return "", "", false
	}
	meta = fmt.Sprintf("%s %dx%d", ext, srcW, srcH)

	// Each terminal cell renders 1 col x 2 pixel rows using upper half-block ▀.
	targetW := min(maxCols, srcW)
	targetH := (srcH * targetW) / max(1, srcW)
	if targetH > maxRows*2 {
		targetH = maxRows * 2
		targetW = max(1, (srcW*targetH)/max(1, srcH))
	}
	if targetH < 2 {
		targetH = 2
	}
	if targetH%2 != 0 {
		targetH++
	}

	var out strings.Builder
	for y := 0; y < targetH; y += 2 {
		out.WriteString("  ")
		syTop := b.Min.Y + (y*srcH)/targetH
		syBot := b.Min.Y + ((y+1)*srcH)/targetH
		if syBot >= b.Max.Y {
			syBot = b.Max.Y - 1
		}
		for x := 0; x < targetW; x++ {
			sx := b.Min.X + (x*srcW)/targetW
			r1, g1, b1, _ := img.At(sx, syTop).RGBA()
			r2, g2, b2, _ := img.At(sx, syBot).RGBA()
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀",
				r1>>8, g1>>8, b1>>8, r2>>8, g2>>8, b2>>8)
		}
		out.WriteString("\x1b[0m\n")
	}
	return strings.TrimSuffix(out.String(), "\n"), meta, true
}

// SaveInlineImageTemp writes a data:image URI to a temporary file for external viewing.
func SaveInlineImageTemp(dataURI string) (string, error) {
	ext, raw, _, err := DecodeDataURI(dataURI)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "humangpt-image-*."+ext)
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	return path, f.Close()
}
