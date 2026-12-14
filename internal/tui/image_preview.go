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

	_ "golang.org/x/image/webp"
)

// ParseDataURI extracts the safe file extension and raw bytes of a base64
// data:image/... URI without calling image.Decode or making network requests.
func ParseDataURI(dataURI string) (ext string, raw []byte, err error) {
	if !strings.HasPrefix(dataURI, "data:image/") {
		return "", nil, errors.New("not an inline data:image URI")
	}
	rest := strings.TrimPrefix(dataURI, "data:image/")
	semi := strings.IndexByte(rest, ';')
	comma := strings.IndexByte(rest, ',')
	if semi <= 0 || comma < semi || !strings.Contains(rest[semi:comma], "base64") {
		return "", nil, errors.New("unsupported data URI encoding")
	}
	subtype := strings.ToLower(strings.TrimSpace(rest[:semi]))
	switch subtype {
	case "jpeg":
		ext = "jpg"
	case "svg+xml":
		ext = "svg"
	default:
		ext = strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			return -1
		}, subtype)
		if ext == "" {
			ext = "bin"
		}
	}
	payload := strings.TrimSpace(rest[comma+1:])
	raw, err = base64.StdEncoding.DecodeString(payload)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
		if err != nil {
			return "", nil, err
		}
	}
	return ext, raw, nil
}

// DecodeDataURI decodes a local base64 data:image/... URI without making network requests.
func DecodeDataURI(dataURI string) (ext string, raw []byte, img image.Image, err error) {
	ext, raw, err = ParseDataURI(dataURI)
	if err != nil {
		return "", nil, nil, err
	}
	img, _, err = image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", nil, nil, err
	}
	return ext, raw, img, nil
}

func sampleBoxRGB(img image.Image, b image.Rectangle, sx0, sx1, sy0, sy1 int) (uint8, uint8, uint8) {
	sx0 = max(b.Min.X, sx0)
	sx1 = min(b.Max.X, sx1)
	if sx1 <= sx0 {
		sx1 = min(b.Max.X, sx0+1)
	}
	sy0 = max(b.Min.Y, sy0)
	sy1 = min(b.Max.Y, sy1)
	if sy1 <= sy0 {
		sy1 = min(b.Max.Y, sy0+1)
	}
	stepX := max(1, (sx1-sx0)/8)
	stepY := max(1, (sy1-sy0)/8)

	// Composite premultiplied alpha onto dark slate (#111827 -> 17, 24, 39).
	const bgR, bgG, bgB uint64 = 17 * 257, 24 * 257, 39 * 257
	var sumR, sumG, sumB, count uint64
	for y := sy0; y < sy1; y += stepY {
		for x := sx0; x < sx1; x += stepX {
			r, g, bl, a := img.At(x, y).RGBA()
			invA := uint64(65535 - a)
			sumR += uint64(r) + (bgR*invA)/65535
			sumG += uint64(g) + (bgG*invA)/65535
			sumB += uint64(bl) + (bgB*invA)/65535
			count++
		}
	}
	if count == 0 {
		return 17, 24, 39
	}
	return uint8((sumR / count) >> 8), uint8((sumG / count) >> 8), uint8((sumB / count) >> 8)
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
		if targetH < maxRows*2 {
			targetH++
		} else if targetH > 2 {
			targetH--
		}
	}

	var out strings.Builder
	for y := 0; y < targetH; y += 2 {
		out.WriteString("  ")
		sy0Top := b.Min.Y + (y*srcH)/targetH
		sy1Top := b.Min.Y + ((y+1)*srcH)/targetH
		sy0Bot := sy1Top
		sy1Bot := b.Min.Y + ((y+2)*srcH)/targetH
		if y+1 >= targetH {
			sy0Bot, sy1Bot = sy0Top, sy1Top
		}
		for x := 0; x < targetW; x++ {
			sx0 := b.Min.X + (x*srcW)/targetW
			sx1 := b.Min.X + ((x+1)*srcW)/targetW
			r1, g1, b1 := sampleBoxRGB(img, b, sx0, sx1, sy0Top, sy1Top)
			r2, g2, b2 := sampleBoxRGB(img, b, sx0, sx1, sy0Bot, sy1Bot)
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀",
				r1, g1, b1, r2, g2, b2)
		}
		out.WriteString("\x1b[0m\n")
	}
	return strings.TrimSuffix(out.String(), "\n"), meta, true
}

// SaveInlineImageTemp writes a data:image URI to a temporary file for external viewing.
func SaveInlineImageTemp(dataURI string) (string, error) {
	ext, raw, err := ParseDataURI(dataURI)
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
