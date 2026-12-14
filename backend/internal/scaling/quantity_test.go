package scaling

import "testing"

func TestQuantity(t *testing.T) {
	for q, want := range map[string]float64{"5": 5, "250m": 0.25, "12500m": 12.5, "1k": 1000, "1Ki": 1024, "2Gi": 2 << 30, "1e3": 1000, "-3": -3} {
		if v, ok := parseQuantity(q); !ok || v != want {
			t.Errorf("parse %s: %v %v, want %v", q, v, ok, want)
		}
	}
	for _, q := range []string{"", "abc", "m", "1x"} {
		if _, ok := parseQuantity(q); ok {
			t.Errorf("parse %q: no error", q)
		}
	}
	for q, want := range map[string]string{"12500m": "12.5", "5": "5", "64Mi": "64Mi", "333334m": "333.334", "x": "x"} {
		if got := formatQuantity(q); got != want {
			t.Errorf("format %s: %s, want %s", q, got, want)
		}
	}
}

func TestTidy(t *testing.T) {
	for in, want := range map[string]string{
		"New size: 3; reason: external metric s0-cron(&LabelSelector{MatchLabels:map[string]string{scaledobject.keda.sh/name: a,},MatchExpressions:[]LabelSelectorRequirement{},}) above target": "New size: 3; reason: external metric s0-cron above target",
		"unable to get external metric shop/s0-redis/&LabelSelector{MatchLabels:map[string]string{scaledobject.keda.sh/name: a,},MatchExpressions:[]LabelSelectorRequirement{},}: unable":        "unable to get external metric shop/s0-redis: unable",
		"dial amqp://user:p%40ss@mq:5672/: refused": "dial amqp://***@mq:5672/: refused",
	} {
		if got := tidy(in); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
