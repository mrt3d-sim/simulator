package world

import (
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
)

// applyDelta applies d's train upserts and removals to a client-side store keyed by id.
func applyDelta(store map[contracts.TrainId]contracts.Train, d contracts.Delta) {
	if d.TrainsRemoved != nil {
		for _, id := range *d.TrainsRemoved {
			delete(store, id)
		}
	}
	if d.Trains != nil {
		for _, tr := range *d.Trains {
			store[tr.Id] = tr
		}
	}
}

func TestDiffTrainsByIdentityAcrossRebuild(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*contracts.Clock)
	}{
		{"seed change", func(c *contracts.Clock) { c.Seed = 7 }},
		{"day type change", func(c *contracts.Clock) { c.DayType = contracts.WeekendHoliday }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, contracts.Weekday, "07:00:00")
			store := map[contracts.TrainId]contracts.Train{}
			for _, tr := range w.Snapshot().Trains {
				store[tr.Id] = tr
			}
			prev := w.cur
			tc.mod(&w.clock)
			w.rebuild(w.Now())
			after := map[contracts.TrainId]contracts.Train{}
			for _, tr := range w.Snapshot().Trains {
				after[tr.Id] = tr
			}
			gone := 0
			for id := range store {
				if _, ok := after[id]; !ok {
					gone++
				}
			}
			if gone == 0 {
				t.Fatal("no trainset left the live set; test is vacuous")
			}
			applyDelta(store, diff(prev, w.cur, 1))
			if len(store) != len(after) {
				t.Fatalf("client has %d trains, world has %d: %+v vs %+v", len(store), len(after), store, after)
			}
			for id, tr := range after {
				if store[id] != tr {
					t.Fatalf("client %s = %+v, world %+v", id, store[id], tr)
				}
			}
		})
	}
}
