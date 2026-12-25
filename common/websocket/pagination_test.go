package websocket

import "testing"

func TestPageBoundsOverflowReturnsEmptyPage(t *testing.T) {
	items := []int{1, 2, 3}
	start, end := pageBounds(9223372036854775807, 20, len(items))
	if start < 0 || end < start || end > len(items) {
		t.Fatalf("bounds [%d:%d] are not a valid slice of %d items", start, end, len(items))
	}
	if got := items[start:end]; len(got) != 0 {
		t.Fatalf("expected an empty page, got %v", got)
	}

	start, end = pageBounds(2, int(^uint(0)>>1), len(items))
	if start < 0 || end < start || end > len(items) {
		t.Fatalf("bounds [%d:%d] are not a valid slice of %d items", start, end, len(items))
	}
	_ = items[start:end]
}

func TestPageBoundsNormalPage(t *testing.T) {
	start, end := pageBounds(2, 2, 5)
	if start != 2 || end != 4 {
		t.Fatalf("got [%d:%d], want [2:4]", start, end)
	}
	start, end = pageBounds(4, 2, 5)
	if start != 5 || end != 5 {
		t.Fatalf("got [%d:%d], want [5:5]", start, end)
	}
}
