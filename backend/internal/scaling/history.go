package scaling

import (
	"sync"
	"time"
)

const (
	historyWindow = 3 * time.Hour
	historyPoints = 720 // per HPA; the oldest go first
)

// Point says that an HPA counted N pods from T (unix seconds) on.
type Point struct {
	T int64 `json:"t"`
	N int32 `json:"n"`
}

// history remembers how many pods each HPA counted, as far as the backend saw
// it: in memory, from the start of the watch, and only the changes.
type history struct {
	now func() time.Time // replaceable in tests

	mu     sync.Mutex
	points map[string][]Point // by namespace/name
}

func newHistory() *history { return &history{now: time.Now, points: map[string][]Point{}} }

func (h *history) record(o *HPA) {
	key, n := o.Metadata.Namespace+"/"+o.Metadata.Name, o.Status.CurrentReplicas
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.points[key]
	if len(p) > 0 && p[len(p)-1].N == n {
		return
	}
	p = trim(append(p, Point{T: h.now().Unix(), N: n}), h.now().Add(-historyWindow).Unix())
	if len(p) > historyPoints {
		p = append([]Point(nil), p[len(p)-historyPoints:]...)
	}
	h.points[key] = p
}

func (h *history) forget(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.points, key)
}

// get returns the points of the window. The first may be older: it is the
// value the window starts with.
func (h *history) get(key string) []Point {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Point(nil), trim(h.points[key], h.now().Add(-historyWindow).Unix())...)
}

// trim drops points that ended before start.
func trim(p []Point, start int64) []Point {
	for len(p) > 1 && p[1].T <= start {
		p = p[1:]
	}
	return p
}
