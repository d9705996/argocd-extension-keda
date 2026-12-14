package scaling

import (
	"math"
	"strconv"
	"strings"
)

var suffixes = []struct {
	s string
	f float64
}{
	{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"Pi", 1 << 50}, {"Ei", 1 << 60},
	{"n", 1e-9}, {"u", 1e-6}, {"m", 1e-3}, {"k", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12}, {"P", 1e15}, {"E", 1e18},
}

// parseQuantity parses a Kubernetes quantity ("250m", "5", "1Gi").
func parseQuantity(q string) (float64, bool) {
	q = strings.TrimSpace(q)
	if v, err := strconv.ParseFloat(q, 64); err == nil { // also "1e3"
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	}
	for _, x := range suffixes {
		if n, ok := strings.CutSuffix(q, x.s); ok {
			v, err := strconv.ParseFloat(n, 64)
			return v * x.f, err == nil
		}
	}
	return 0, false
}

// formatQuantity makes a quantity readable: "12500m" becomes "12.5". Binary
// suffixes and small CPU values stay as Kubernetes writes them.
func formatQuantity(q string) string {
	if strings.HasSuffix(q, "i") {
		return q
	}
	v, ok := parseQuantity(q)
	if !ok {
		return q
	}
	if v != 0 && math.Abs(v) < 0.001 {
		return q
	}
	return strconv.FormatFloat(math.Round(v*1000)/1000, 'f', -1, 64)
}
