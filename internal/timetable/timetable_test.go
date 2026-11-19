package timetable

import (
	"math/rand/v2"
	"regexp"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/seed"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

func setup(t *testing.T) ([]simtime.T, config.Assumptions) {
	t.Helper()
	deps, err := seed.Timetable(contracts.Weekday)
	if err != nil {
		t.Fatal(err)
	}
	a, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return deps, a
}

func newRNG(seed int64) *rand.Rand { return rand.New(rand.NewPCG(uint64(seed), 0x4d5254)) }

func TestSIM07_ArrivalIsDwellBefore(t *testing.T) {
	deps, a := setup(t)
	s := Build(deps, a, newRNG(42))
	if len(s) != len(deps) {
		t.Fatalf("len %d want %d", len(s), len(deps))
	}
	for i, d := range s {
		if d.Index != i || d.Time != deps[i] || d.Arrival != d.Time-simtime.T(a.DwellS.Value) {
			t.Fatalf("departure %d: %+v", i, d)
		}
	}
	if a.DwellS.Value != 240 || s[0].Arrival != s[0].Time-240 {
		t.Errorf("dwell %d", a.DwellS.Value)
	}
}

func TestSIM09_Alternates(t *testing.T) {
	deps, a := setup(t)
	s := Build(deps, a, newRNG(1))
	for i := 1; i < len(s); i++ {
		if s[i].Track == s[i-1].Track {
			t.Fatalf("tracks equal at %d", i)
		}
	}
	a.TrackPattern.Value = []int{1, 1, 2}
	s = Build(deps, a, newRNG(1))
	for i, d := range s {
		if want := []int{1, 1, 2}[i%3]; d.Track != want {
			t.Fatalf("i=%d track %d want %d", i, d.Track, want)
		}
	}
}

func TestSIM10_TrainsetIDs(t *testing.T) {
	deps, a := setup(t)
	re := regexp.MustCompile(`^TS-(0[1-9]|1[0-6])$`)
	for _, d := range Build(deps, a, newRNG(42)) {
		if !re.MatchString(d.Trainset) {
			t.Fatalf("bad id %q", d.Trainset)
		}
	}
	x, y := Build(deps, a, newRNG(7)), Build(deps, a, newRNG(7))
	for i := range x {
		if x[i] != y[i] {
			t.Fatalf("same seed differs at %d", i)
		}
	}
	offs := map[string]bool{}
	for sd := int64(1); sd <= 5; sd++ {
		offs[Build(deps, a, newRNG(sd))[0].Trainset] = true
	}
	if len(offs) < 2 {
		t.Errorf("seeds 1..5 give one offset: %v", offs)
	}
}
