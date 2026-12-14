package tui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
)

type rect struct {
	x, y, w, h int
}

func (r rect) contains(px, py int) bool {
	return r.w > 0 && r.h > 0 && px >= r.x && px < r.x+r.w && py >= r.y && py < r.y+r.h
}

type openZone struct {
	key string
	x   int
	y   int
}

type zoneManager struct {
	nextID  int
	idToKey map[int]string
	rects   map[string]rect
	order   []string
}

func newZoneManager() *zoneManager {
	return &zoneManager{
		nextID:  90000,
		idToKey: map[int]string{},
		rects:   map[string]rect{},
	}
}

func (z *zoneManager) beginFrame() {
	z.nextID = 90000
	clear(z.idToKey)
	clear(z.rects)
	z.order = z.order[:0]
}

func (z *zoneManager) mark(key, content string) string {
	if z == nil || key == "" {
		return content
	}
	id := z.nextID
	z.nextID++
	z.idToKey[id] = key
	return fmt.Sprintf("\x1b[%dz%s\x1b[%dz", id, content, id)
}

func (z *zoneManager) scan(rendered string) string {
	if z == nil {
		return rendered
	}
	clear(z.rects)
	z.order = z.order[:0]

	opened := make(map[string]openZone, len(z.idToKey))
	var openSeq []string

	var out strings.Builder
	out.Grow(len(rendered))

	x, y := 0, 0
	for i := 0; i < len(rendered); {
		if rendered[i] == '\x1b' && i+1 < len(rendered) && rendered[i+1] == '[' {
			j := i + 2
			for j < len(rendered) && (rendered[j] < '@' || rendered[j] > '~') {
				j++
			}
			if j < len(rendered) {
				finalByte := rendered[j]
				params := rendered[i+2 : j]
				j++
				if finalByte == 'z' {
					if id, err := strconv.Atoi(params); err == nil {
						if key, ok := z.idToKey[id]; ok {
							if oz, isOpen := opened[key]; isOpen {
								delete(opened, key)
								w := x - oz.x
								if w < 1 {
									w = 1
								}
								h := y - oz.y + 1
								if h < 1 {
									h = 1
								}
								z.rects[key] = rect{x: oz.x, y: oz.y, w: w, h: h}
							} else {
								opened[key] = openZone{key: key, x: x, y: y}
								z.order = append(z.order, key)
								openSeq = append(openSeq, key)
							}
							i = j
							continue
						}
					}
				}
				out.WriteString(rendered[i:j])
				i = j
				continue
			}
		}

		b := rendered[i]
		if b == '\n' {
			out.WriteByte('\n')
			y++
			x = 0
			i++
			continue
		}
		if b == '\r' {
			out.WriteByte('\r')
			i++
			continue
		}

		r, size := utf8.DecodeRuneInString(rendered[i:])
		out.WriteString(rendered[i : i+size])
		x += lipgloss.Width(string(r))
		i += size
	}

	// Close any marker left open due to truncation.
	for _, key := range openSeq {
		if oz, ok := opened[key]; ok {
			w := max(1, x-oz.x)
			h := max(1, y-oz.y+1)
			z.rects[key] = rect{x: oz.x, y: oz.y, w: w, h: h}
		}
	}

	return out.String()
}

func (z *zoneManager) rectOf(key string) (rect, bool) {
	if z == nil {
		return rect{}, false
	}
	r, ok := z.rects[key]
	return r, ok
}

func (z *zoneManager) inRect(key string, px, py int) bool {
	r, ok := z.rectOf(key)
	return ok && r.contains(px, py)
}

func (z *zoneManager) hit(px, py int, prefixes ...string) string {
	if z == nil {
		return ""
	}
	for i := len(z.order) - 1; i >= 0; i-- {
		key := z.order[i]
		if len(prefixes) > 0 {
			matched := false
			for _, p := range prefixes {
				if strings.HasPrefix(key, p) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if r, ok := z.rects[key]; ok && r.contains(px, py) {
			return key
		}
	}
	return ""
}
