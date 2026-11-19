// Package timetable turns seed departure times into a schedule with tracks and trainsets.
package timetable

import (
	"fmt"
	"math/rand/v2"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

const trainsets = 16

// Departure is one scheduled departure towards Lebak Bulus.
type Departure struct {
	Index    int
	Time     simtime.T
	Arrival  simtime.T
	Track    int
	Trainset string
}

// Build assigns arrival, track and trainset to each departure. It draws once from rng.
func Build(deps []simtime.T, a config.Assumptions, rng *rand.Rand) []Departure {
	offset := rng.IntN(trainsets)
	pattern := a.TrackPattern.Value
	out := make([]Departure, len(deps))
	for i, t := range deps {
		out[i] = Departure{
			Index:    i,
			Time:     t,
			Arrival:  t - simtime.T(a.DwellS.Value),
			Track:    pattern[i%len(pattern)],
			Trainset: fmt.Sprintf("TS-%02d", (offset+i)%trainsets+1),
		}
	}
	return out
}
