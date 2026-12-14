package tui

import (
	"reflect"
	"testing"
)

func TestLockWordsSingleAndTail(t *testing.T) {
	deltas, tail := LockWords("1 ")
	if !reflect.DeepEqual(deltas, []string{"1"}) || tail != " " {
		t.Fatalf("got deltas=%v tail=%q", deltas, tail)
	}

	for _, bare := range []string{"1", "hel", "   "} {
		d, tl := LockWords(bare)
		if len(d) != 0 || tl != bare {
			t.Fatalf("%q: got deltas=%v tail=%q", bare, d, tl)
		}
	}

	deltas, tail = LockWords(" 2 ")
	if !reflect.DeepEqual(deltas, []string{" 2"}) || tail != " " {
		t.Fatalf("got deltas=%v tail=%q", deltas, tail)
	}
}

func TestLockWordsMultiWordPaste(t *testing.T) {
	deltas, tail := LockWords("hello world ")
	if !reflect.DeepEqual(deltas, []string{"hello", " world"}) || tail != " " {
		t.Fatalf("got deltas=%v tail=%q", deltas, tail)
	}

	deltas, tail = LockWords("  alpha\n\tbeta gamma")
	if !reflect.DeepEqual(deltas, []string{"  alpha", "\n\tbeta"}) || tail != " gamma" {
		t.Fatalf("got deltas=%v tail=%q", deltas, tail)
	}
}

func TestSimulateTyping(t *testing.T) {
	deltas, full := SimulateTyping("1 2 3 4 5")
	want := []string{"1", " 2", " 3", " 4", " 5"}
	if !reflect.DeepEqual(deltas, want) || full != "1 2 3 4 5" {
		t.Fatalf("got deltas=%v full=%q", deltas, full)
	}

	deltas, full = SimulateTyping("1 2 3 ")
	if !reflect.DeepEqual(deltas, []string{"1", " 2", " 3"}) || full != "1 2 3" {
		t.Fatalf("trailing space: deltas=%v full=%q", deltas, full)
	}

	deltas, full = SimulateTyping("hello")
	if !reflect.DeepEqual(deltas, []string{"hello"}) || full != "hello" {
		t.Fatalf("single word: deltas=%v full=%q", deltas, full)
	}

	deltas, full = SimulateTyping("a\nb\tc")
	if full != "a\nb\tc" || len(deltas) != 3 {
		t.Fatalf("multiline: deltas=%v full=%q", deltas, full)
	}

	deltas, full = SimulateTyping("你好 世界 ")
	if !reflect.DeepEqual(deltas, []string{"你好", " 世界"}) || full != "你好 世界" {
		t.Fatalf("unicode: deltas=%v full=%q", deltas, full)
	}
}
