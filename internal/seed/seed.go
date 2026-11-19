// Package seed holds the embedded reference data: timetable CSV and facility registry.
package seed

import (
	"bytes"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

//go:embed bundaran-hi-timetable.csv
var timetableCSV []byte

//go:embed facilities.json
var facilitiesJSON []byte

const directionLebakBulus = "to_lebak_bulus"

// Timetable returns the sorted departure times towards Lebak Bulus for a day type.
func Timetable(d contracts.DayType) ([]simtime.T, error) {
	if d != contracts.Weekday && d != contracts.WeekendHoliday {
		return nil, fmt.Errorf("seed: unknown day type %q", d)
	}
	r := csv.NewReader(bytes.NewReader(timetableCSV))
	head, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("seed: read timetable header: %w", err)
	}
	col := map[string]int{}
	for i, h := range head {
		col[h] = i
	}
	for _, h := range []string{"day_type", "direction", "departure_time"} {
		if _, ok := col[h]; !ok {
			return nil, fmt.Errorf("seed: timetable missing column %q", h)
		}
	}
	var out []simtime.T
	for line := 2; ; line++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("seed: timetable line %d: %w", line, err)
		}
		if rec[col["day_type"]] != string(d) || rec[col["direction"]] != directionLebakBulus {
			continue
		}
		t, err := simtime.Parse(rec[col["departure_time"]])
		if err != nil {
			return nil, fmt.Errorf("seed: timetable line %d: %w", line, err)
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	for i := 1; i < len(out); i++ {
		if out[i] == out[i-1] {
			return nil, fmt.Errorf("seed: duplicate departure %s", out[i])
		}
	}
	return out, nil
}

// Facility is one registry row.
type Facility struct {
	ID, Type, Level, LabelID, LabelEN, Source string
}

type facilityRow struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Level string `json:"level"`
	Label struct {
		ID string `json:"id"`
		EN string `json:"en"`
	} `json:"label"`
	Source string `json:"source"`
}

// Facilities returns the embedded facility registry in file order.
func Facilities() ([]Facility, error) {
	var rows []facilityRow
	if err := json.Unmarshal(facilitiesJSON, &rows); err != nil {
		return nil, fmt.Errorf("seed: parse facilities.json: %w", err)
	}
	out := make([]Facility, len(rows))
	for i, r := range rows {
		out[i] = Facility{r.ID, r.Type, r.Level, r.Label.ID, r.Label.EN, r.Source}
	}
	return out, nil
}
