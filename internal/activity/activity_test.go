package activity

import (
	"encoding/json"
	"math"
	"testing"
)

func TestEpochTracksLinksAndResets(t *testing.T) {
	var m meter
	a, b := link{index: 4, rx: 1 << 40}, link{index: 9, tx: 200}
	first := m.observe([]link{a, b})
	if !first.OK || first.RX != a.rx || first.TX != b.tx || first.Epoch == 0 {
		t.Fatalf("first sample = %+v", first)
	}
	a.rx += 10
	a.tx = 300
	next := m.observe([]link{b, a})
	if next.Epoch != first.Epoch || next.RX != first.RX+10 || next.TX != first.TX+300 {
		t.Fatalf("reordered sample = %+v", next)
	}
	// A reset hidden by growth on the other link must still break the baseline.
	a.tx += 1000
	b.tx = 0
	check := func(links ...link) {
		t.Helper()
		c := m.observe(links)
		if !c.OK || c.Epoch == next.Epoch {
			t.Fatalf("expected a new epoch after %+v, got %+v", next, c)
		}
		next = c
	}
	check(a, b)
	b.index++
	check(a, b)
	a.generation++
	check(a, b)
	check(a)
	check(a, b)
	a.rx--
	check(a, b)
}

func TestUnknownBreaksBaseline(t *testing.T) {
	for name, invalid := range map[string][]link{
		"empty":       nil,
		"bad index":   {{index: 0}},
		"duplicate":   {{index: 1}, {index: 2}, {index: 1}},
		"RX overflow": {{index: 1, rx: math.MaxUint64}, {index: 2, rx: 1}},
		"TX overflow": {{index: 1, tx: 1}, {index: 2, tx: math.MaxUint64}},
	} {
		t.Run(name, func(t *testing.T) {
			var m meter
			idle := []link{{index: 2}}
			before := m.observe(idle)
			if bad := m.observe(invalid); bad != (Counters{}) {
				t.Fatalf("invalid sample reported as %+v", bad)
			}
			if after := m.observe(idle); !before.OK || !after.OK || after.Epoch == before.Epoch {
				t.Fatal("a failed read must invalidate the previous idle baseline")
			}
		})
	}
}

func TestLocalCountersExcludedFromJSON(t *testing.T) {
	raw, err := json.Marshal(Counters{RX: 10, TX: 12, Epoch: 8, OK: true})
	if err != nil || string(raw) != "{}" {
		t.Fatal("local counters must stay out of protocol and UI messages")
	}
}
