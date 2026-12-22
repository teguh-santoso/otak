package hlc

import "testing"

func TestClockMonotonicAndObserve(t *testing.T) {
	a := NewClock("laptop")
	b := NewClock("desktop")
	t1 := a.Next()
	t2 := a.Next()
	if Compare(t1, t2) >= 0 {
		t.Fatalf("expected t1 < t2: %s >= %s", t1, t2)
	}
	parsed, err := Parse(t2.String())
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if Compare(t2, parsed) != 0 {
		t.Fatalf("roundtrip mismatch: %s != %s", t2, parsed)
	}
	b.Observe(Timestamp{Wall: t2.Wall + 60_000, Counter: 5, Device: "laptop"})
	t3 := b.Next()
	if t3.Wall < t2.Wall+60_000 {
		t.Fatalf("expected Observe to advance clock beyond future remote: got %s", t3)
	}
}

func TestNewIDUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewID()
		if len(id) != 12 {
			t.Fatalf("unexpected id length: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id generated: %s", id)
		}
		seen[id] = true
	}
}
