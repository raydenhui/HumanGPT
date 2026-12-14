package tui

import "time"

// CharBuffer tracks typed runes with timestamps so char-chunk mode only locks
// and streams characters after a typo-correction grace delay.
type CharBuffer struct {
	runes []rune
	times []time.Time
}

// Sync reconciles the buffer against current textarea contents, keeping
// timestamps for the untouched prefix and stamping new/edited tail runes at now.
func (b *CharBuffer) Sync(current string, now time.Time) {
	next := []rune(current)
	common := 0
	limit := min(len(b.runes), len(next))
	for common < limit && b.runes[common] == next[common] {
		common++
	}
	b.runes = append(b.runes[:common], next[common:]...)
	b.times = b.times[:common]
	for i := common; i < len(next); i++ {
		b.times = append(b.times, now)
	}
}

// Flush pops any leading runes whose age at now is at least delay, returning
// the newly locked delta string, the remaining unlocked text, and how long
// until the next buffered rune matures (0 when empty).
func (b *CharBuffer) Flush(now time.Time, delay time.Duration) (locked, remaining string, nextDue time.Duration) {
	cut := 0
	for cut < len(b.times) {
		if delay > 0 && now.Sub(b.times[cut]) < delay {
			break
		}
		cut++
	}
	if cut > 0 {
		locked = string(b.runes[:cut])
		b.runes = b.runes[cut:]
		b.times = b.times[cut:]
	}
	remaining = string(b.runes)
	if len(b.times) > 0 && delay > 0 {
		nextDue = delay - now.Sub(b.times[0])
		if nextDue <= 0 {
			nextDue = time.Millisecond
		}
	}
	return locked, remaining, nextDue
}

// Remaining returns all buffered, un-emitted characters.
func (b *CharBuffer) Remaining() string {
	return string(b.runes)
}
