// Package activity reads local traffic totals without inspecting packets.
package activity

import (
	"cmp"
	"math"
	"slices"
	"sync"
)

// Counters reports bytes on active physical links. Epoch is a process-local
// generation number. Compare samples only when both are OK and epochs match.
type Counters struct {
	RX, TX uint64 `json:"-"`
	Epoch  uint64 `json:"-"`
	OK     bool   `json:"-"`
}

type link struct {
	index, generation uint64
	rx, tx            uint64
}

type meter struct {
	last  []link
	epoch uint64
}

var (
	mu    sync.Mutex
	local meter
)

// Read takes one sample on demand. Missing or incomplete samples break the
// baseline so an unavailable counter can never be mistaken for an idle link.
func Read() Counters {
	mu.Lock()
	defer mu.Unlock()
	return local.observe(readLinks())
}

func (m *meter) observe(links []link) Counters {
	last := m.last
	m.last = nil
	if len(links) == 0 {
		return Counters{}
	}
	slices.SortFunc(links, func(a, b link) int { return cmp.Compare(a.index, b.index) })
	changed := len(last) != len(links)
	var out Counters
	for i, l := range links {
		if l.index == 0 || (i > 0 && l.index == links[i-1].index) ||
			l.rx > math.MaxUint64-out.RX || l.tx > math.MaxUint64-out.TX {
			return Counters{}
		}
		// A reset on one adapter can be masked by growth on another.
		if !changed {
			prev := last[i]
			changed = prev.index != l.index || prev.generation != l.generation || prev.rx > l.rx || prev.tx > l.tx
		}
		out.RX += l.rx
		out.TX += l.tx
	}
	if changed {
		m.epoch++
	}
	m.last = links
	out.Epoch, out.OK = m.epoch, true
	return out
}
