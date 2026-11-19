// Package config loads the embedded simulation assumptions, each with a source.
package config

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

//go:embed assumptions.json
var assumptionsJSON []byte

// V is an assumption value with its provenance.
type V[T any] struct {
	Value  T      `json:"value"`
	Source string `json:"source"`
}

type EntryWindow struct {
	From  string  `json:"from"`
	To    string  `json:"to"`
	Share float64 `json:"share"`
}

type EntryShareValue struct {
	Default float64       `json:"default"`
	Windows []EntryWindow `json:"windows"`
}

const curveBuckets = 76

type Assumptions struct {
	DwellS                 V[int]                          `json:"dwell_s"`
	ApproachLeadS          V[int]                          `json:"approach_lead_s"`
	ArrivingS              V[int]                          `json:"arriving_s"`
	AlightS                V[int]                          `json:"alight_s"`
	DoorsCloseLeadS        V[int]                          `json:"doors_close_lead_s"`
	DepartedAfterS         V[int]                          `json:"departed_after_s"`
	MinTurnbackS           V[int]                          `json:"min_turnback_s"`
	TrackPattern           V[[]int]                        `json:"track_pattern"`
	TrainCapacity          V[int]                          `json:"train_capacity"`
	BoardRatePaxS          V[int]                          `json:"board_rate_pax_s"`
	PlatformCapacity       V[int]                          `json:"platform_capacity"`
	EgressS                V[int]                          `json:"egress_s"`
	EgressPenaltyPerOutage V[float64]                      `json:"egress_penalty_per_outage"`
	StopPositionM          V[int]                          `json:"stop_position_m"`
	ApproachStartM         V[int]                          `json:"approach_start_m"`
	ArrivingStartM         V[int]                          `json:"arriving_start_m"`
	DepartedM              V[int]                          `json:"departed_m"`
	DailyMovements         V[map[contracts.DayType]int]    `json:"daily_movements"`
	DailyRange             V[map[contracts.DayType][2]int] `json:"daily_range"`
	Curve                  V[map[contracts.DayType][]int]  `json:"curve"`
	EntryShare             V[EntryShareValue]              `json:"entry_share"`
	CrowdBusyAt            V[float64]                      `json:"crowd_busy_at"`
	CrowdCrowdedAbove      V[float64]                      `json:"crowd_crowded_above"`

	curveSum  map[contracts.DayType]int
	entryWins []entryWin
}

type entryWin struct {
	from, to simtime.T
	share    float64
}

func validSource(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "assumption") || strings.HasPrefix(s, "PRD ")
}

// Load parses and validates the embedded assumptions.
func Load() (Assumptions, error) { return parse(assumptionsJSON) }

func parse(b []byte) (Assumptions, error) {
	var a Assumptions
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return Assumptions{}, fmt.Errorf("config: decode assumptions: %w", err)
	}
	if err := a.validate(); err != nil {
		return Assumptions{}, err
	}
	return a, nil
}

func (a *Assumptions) validate() error {
	v := reflect.ValueOf(*a)
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		if !t.Field(i).IsExported() {
			continue
		}
		name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		src := v.Field(i).FieldByName("Source").String()
		if !validSource(src) {
			return fmt.Errorf("config: %s: source %q must be an https:// URL or start with \"assumption\" or \"PRD \"", name, src)
		}
	}

	pos := []struct {
		name string
		v    int
	}{
		{"dwell_s", a.DwellS.Value}, {"approach_lead_s", a.ApproachLeadS.Value}, {"arriving_s", a.ArrivingS.Value},
		{"alight_s", a.AlightS.Value}, {"doors_close_lead_s", a.DoorsCloseLeadS.Value},
		{"departed_after_s", a.DepartedAfterS.Value}, {"min_turnback_s", a.MinTurnbackS.Value},
		{"train_capacity", a.TrainCapacity.Value}, {"board_rate_pax_s", a.BoardRatePaxS.Value},
		{"platform_capacity", a.PlatformCapacity.Value}, {"egress_s", a.EgressS.Value},
		{"stop_position_m", a.StopPositionM.Value}, {"approach_start_m", a.ApproachStartM.Value},
		{"arriving_start_m", a.ArrivingStartM.Value}, {"departed_m", a.DepartedM.Value},
	}
	for _, p := range pos {
		if p.v <= 0 {
			return fmt.Errorf("config: %s must be positive, got %d", p.name, p.v)
		}
	}
	if a.DwellS.Value <= a.AlightS.Value+a.DoorsCloseLeadS.Value {
		return fmt.Errorf("config: dwell_s (%d) must exceed alight_s + doors_close_lead_s (%d)", a.DwellS.Value, a.AlightS.Value+a.DoorsCloseLeadS.Value)
	}
	if len(a.TrackPattern.Value) == 0 {
		return fmt.Errorf("config: track_pattern must not be empty")
	}
	for _, tr := range a.TrackPattern.Value {
		if tr != 1 && tr != 2 {
			return fmt.Errorf("config: track_pattern value %d not in {1,2}", tr)
		}
	}
	if a.EgressPenaltyPerOutage.Value < 0 {
		return fmt.Errorf("config: egress_penalty_per_outage must not be negative")
	}
	if !(0 < a.CrowdBusyAt.Value && a.CrowdBusyAt.Value < a.CrowdCrowdedAbove.Value && a.CrowdCrowdedAbove.Value < 1) {
		return fmt.Errorf("config: crowd_busy_at (%v) and crowd_crowded_above (%v) need 0 < busy < crowded < 1", a.CrowdBusyAt.Value, a.CrowdCrowdedAbove.Value)
	}

	a.curveSum = map[contracts.DayType]int{}
	for _, d := range []contracts.DayType{contracts.Weekday, contracts.WeekendHoliday} {
		if a.DailyMovements.Value[d] <= 0 {
			return fmt.Errorf("config: daily_movements[%s] must be positive", d)
		}
		r := a.DailyRange.Value[d]
		if r[0] <= 0 || r[1] < r[0] {
			return fmt.Errorf("config: daily_range[%s] invalid %v", d, r)
		}
		c := a.Curve.Value[d]
		if len(c) != curveBuckets {
			return fmt.Errorf("config: curve[%s] has %d weights, want %d", d, len(c), curveBuckets)
		}
		for _, w := range c {
			if w < 0 {
				return fmt.Errorf("config: curve[%s] has negative weight", d)
			}
			a.curveSum[d] += w
		}
		if a.curveSum[d] == 0 {
			return fmt.Errorf("config: curve[%s] sums to zero", d)
		}
	}

	es := a.EntryShare.Value
	if es.Default < 0 || es.Default > 1 {
		return fmt.Errorf("config: entry_share default %v outside 0..1", es.Default)
	}
	a.entryWins = nil
	for _, w := range es.Windows {
		from, err := simtime.Parse(w.From)
		if err != nil {
			return fmt.Errorf("config: entry_share window from: %w", err)
		}
		to, err := simtime.Parse(w.To)
		if err != nil {
			return fmt.Errorf("config: entry_share window to: %w", err)
		}
		if to <= from || w.Share < 0 || w.Share > 1 {
			return fmt.Errorf("config: entry_share window %s-%s invalid", w.From, w.To)
		}
		a.entryWins = append(a.entryWins, entryWin{from, to, w.Share})
	}
	return nil
}

// EntryShareAt returns the share of platform movements that are entries at t.
func (a Assumptions) EntryShareAt(t simtime.T) float64 {
	for _, w := range a.entryWins {
		if t >= w.from && t < w.to {
			return w.share
		}
	}
	return a.EntryShare.Value.Default
}

// CurveWeight returns the normalised weight of the 15-minute bucket containing t,
// or 0 outside 05:00:00-23:59:59.
func (a Assumptions) CurveWeight(d contracts.DayType, t simtime.T) float64 {
	if !simtime.InJumpRange(t) || a.curveSum[d] == 0 {
		return 0
	}
	i := int(t-simtime.DayStart) / 900
	return float64(a.Curve.Value[d][i]) / float64(a.curveSum[d])
}
