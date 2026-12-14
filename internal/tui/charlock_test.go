package tui

import (
	"testing"
	"time"
)

func TestCharBufferZeroDelayLocksImmediately(t *testing.T) {
	var b CharBuffer
	t0 := time.Unix(100, 0)
	b.Sync("hi!", t0)
	locked, rem, next := b.Flush(t0, 0)
	if locked != "hi!" || rem != "" || next != 0 {
		t.Fatalf("got locked=%q rem=%q next=%v", locked, rem, next)
	}
}

func TestCharBufferTypoCorrectionAndIncrementalFlush(t *testing.T) {
	var b CharBuffer
	delay := 200 * time.Millisecond
	t0 := time.Unix(100, 0)

	// User types "h", then "e", then "x" (typo) over 100ms.
	b.Sync("h", t0)
	b.Sync("he", t0.Add(50*time.Millisecond))
	b.Sync("hex", t0.Add(100*time.Millisecond))

	// At t0+150ms nothing has matured yet.
	if locked, rem, next := b.Flush(t0.Add(150*time.Millisecond), delay); locked != "" || rem != "hex" || next != 50*time.Millisecond {
		t.Fatalf("t+150: locked=%q rem=%q next=%v", locked, rem, next)
	}

	// User notices typo at t0+160ms and backspaces "x", replacing with "llo".
	b.Sync("he", t0.Add(160*time.Millisecond))
	b.Sync("hello", t0.Add(170*time.Millisecond))

	// At t0+210ms only "h" (stamped at t0) matures; "e" matures at t0+250ms, typo "x" never sent!
	locked, rem, next := b.Flush(t0.Add(210*time.Millisecond), delay)
	if locked != "h" || rem != "ello" || next != 40*time.Millisecond {
		t.Fatalf("t+210: locked=%q rem=%q next=%v", locked, rem, next)
	}

	// At t0+370ms everything remaining matures.
	locked2, rem2, next2 := b.Flush(t0.Add(370*time.Millisecond), delay)
	if locked2 != "ello" || rem2 != "" || next2 != 0 {
		t.Fatalf("t+370: locked=%q rem=%q next=%v", locked2, rem2, next2)
	}
}

func TestCharBufferUTF8Runes(t *testing.T) {
	var b CharBuffer
	t0 := time.Unix(100, 0)
	b.Sync("a", t0)
	b.Sync("a🙂", t0.Add(100*time.Millisecond))

	locked, rem, _ := b.Flush(t0.Add(150*time.Millisecond), 120*time.Millisecond)
	if locked != "a" || rem != "🙂" {
		t.Fatalf("locked=%q rem=%q", locked, rem)
	}
}
