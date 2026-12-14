package scaling

import (
	"reflect"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	start := time.Unix(1_000_000, 0)
	now := start
	h := newHistory()
	h.now = func() time.Time { return now }
	see := func(after time.Duration, n int32) {
		now = start.Add(after)
		o := HPA{}
		o.Metadata.Namespace, o.Metadata.Name = "shop", "web"
		o.Status.CurrentReplicas = n
		h.record(&o)
	}
	see(0, 1)
	see(time.Minute, 1) // no change
	see(2*time.Minute, 3)
	see(time.Hour, 2)
	want := []Point{{1_000_000, 1}, {1_000_120, 3}, {1_003_600, 2}}
	if got := h.get("shop/web"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// The value at the start of the window stays, what ended before goes.
	now = start.Add(historyWindow + 30*time.Minute)
	if got := h.get("shop/web"); !reflect.DeepEqual(got, want[1:]) {
		t.Fatalf("after the window: %v", got)
	}
	for i := range historyPoints + 10 {
		see(4*time.Hour+time.Duration(i)*time.Second, int32(i%2)+5)
	}
	if got := h.get("shop/web"); len(got) != historyPoints {
		t.Fatalf("%d points", len(got))
	}
	h.forget("shop/web")
	if got := h.get("shop/web"); len(got) != 0 {
		t.Fatalf("forgotten: %v", got)
	}
	if got := (*history)(nil).get("shop/web"); got != nil {
		t.Fatalf("without a cache: %v", got)
	}
}
