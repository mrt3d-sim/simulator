package config

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

func sources(v reflect.Value, path string, out map[string]string) {
	switch v.Kind() {
	case reflect.Struct:
		if f := v.FieldByName("Source"); f.IsValid() && f.Kind() == reflect.String {
			out[path] = f.String()
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				sources(v.Field(i), path+"."+v.Type().Field(i).Name, out)
			}
		}
	}
}

func TestAssumptionsSources(t *testing.T) {
	a, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	sources(reflect.ValueOf(a), "A", got)
	if len(got) < 20 {
		t.Fatalf("only %d sources found", len(got))
	}
	for p, s := range got {
		if !validSource(s) {
			t.Errorf("%s: bad source %q", p, s)
		}
	}
	bad := bytes.Replace(assumptionsJSON, []byte(`"source": "assumption — turnback`), []byte(`"source": "`), 1)
	if bytes.Equal(bad, assumptionsJSON) {
		t.Fatal("fixture replace failed")
	}
	if _, err := parse(bad); err == nil || !strings.Contains(err.Error(), "dwell_s") {
		t.Errorf("empty source: err = %v", err)
	}
}

func TestLoadRangeValidation(t *testing.T) {
	cases := []struct{ name, old, new, field string }{
		{"dwell", `"dwell_s": {"value": 240`, `"dwell_s": {"value": 80`, "dwell_s"},
		{"track", `"value": [1, 2]`, `"value": [1, 3]`, "track_pattern"},
		{"trackEmpty", `"value": [1, 2]`, `"value": []`, "track_pattern"},
		{"capacity", `"value": 1950`, `"value": 0`, "train_capacity"},
		{"thresholds", `"value": 0.6`, `"value": 0.9`, "crowd_busy_at"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := bytes.Replace(assumptionsJSON, []byte(c.old), []byte(c.new), 1)
			if bytes.Equal(b, assumptionsJSON) {
				t.Fatal("replace failed")
			}
			if _, err := parse(b); err == nil || !strings.Contains(err.Error(), c.field) {
				t.Errorf("err = %v; want mention of %s", err, c.field)
			}
		})
	}
}

func TestSIM12_CurveShape(t *testing.T) {
	a, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	total := map[contracts.DayType]float64{}
	for _, d := range []contracts.DayType{contracts.Weekday, contracts.WeekendHoliday} {
		c := a.Curve.Value[d]
		if len(c) != 76 {
			t.Fatalf("%s: %d buckets", d, len(c))
		}
		for _, w := range c {
			total[d] += float64(w)
		}
	}
	for _, w := range [][2]string{{"07:00:00", "09:00:00"}, {"17:00:00", "19:00:00"}} {
		from, _ := simtime.Parse(w[0])
		to, _ := simtime.Parse(w[1])
		var sum float64
		for t := from; t < to; t += 900 {
			sum += a.CurveWeight(contracts.Weekday, t) * total[contracts.Weekday]
		}
		if r := sum / total[contracts.Weekday]; r < 0.15 || r > 0.20 {
			t.Errorf("weekday %s share %.3f", w[0], r)
		}
	}
	if r := total[contracts.WeekendHoliday] / total[contracts.Weekday]; r < 0.60 || r > 0.70 {
		t.Errorf("weekend/weekday curve total %.3f", r)
	}
	if r := float64(a.DailyMovements.Value[contracts.WeekendHoliday]) / float64(a.DailyMovements.Value[contracts.Weekday]); r < 0.60 || r > 0.70 {
		t.Errorf("weekend/weekday movements %.3f", r)
	}
	if a.CurveWeight(contracts.Weekday, 18000-1) != 0 || a.CurveWeight(contracts.Weekday, 0) != 0 {
		t.Error("weight outside day must be 0")
	}
	if a.CurveWeight(contracts.Weekday, 18000) <= 0 || a.CurveWeight(contracts.Weekday, simtime.DayEnd) <= 0 {
		t.Error("weight inside day must be > 0")
	}
	var norm float64
	for t := simtime.DayStart; t <= simtime.DayEnd; t += 900 {
		norm += a.CurveWeight(contracts.WeekendHoliday, t)
	}
	if norm < 0.999 || norm > 1.001 {
		t.Errorf("normalised sum %f", norm)
	}
}

func TestEntryShareAt(t *testing.T) {
	a, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		s    string
		want float64
	}{{"06:59:59", 0.5}, {"07:00:00", 0.2}, {"08:59:59", 0.2}, {"09:00:00", 0.5}, {"17:00:00", 0.8}, {"19:00:00", 0.5}} {
		v, _ := simtime.Parse(c.s)
		if got := a.EntryShareAt(v); got != c.want {
			t.Errorf("EntryShareAt(%s) = %v; want %v", c.s, got, c.want)
		}
	}
}
