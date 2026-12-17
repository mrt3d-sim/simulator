package seed

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/testenv"
)

func TestSIM06_SeedCounts(t *testing.T) {
	for _, c := range []struct {
		d contracts.DayType
		n int
	}{{contracts.Weekday, 142}, {contracts.WeekendHoliday, 109}} {
		tt, err := Timetable(c.d)
		if err != nil {
			t.Fatal(err)
		}
		if len(tt) != c.n {
			t.Errorf("%s: %d departures; want %d", c.d, len(tt), c.n)
		}
		if tt[0].String() != "05:06:30" || tt[len(tt)-1].String() != "23:31:30" {
			t.Errorf("%s: first %s last %s", c.d, tt[0], tt[len(tt)-1])
		}
		for i := 1; i < len(tt); i++ {
			if tt[i] <= tt[i-1] {
				t.Fatalf("%s: not strictly increasing at %d", c.d, i)
			}
		}
	}
	if _, err := Timetable("bogus"); err == nil {
		t.Error("unknown day type must error")
	}
}

func TestSeedMatchesPlatform(t *testing.T) {
	p := filepath.Join(testenv.PlatformDir(t), "docs", "research", "data", "bundaran-hi-timetable.csv")
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(timetableCSV, want) {
		t.Error("embedded CSV differs from platform copy")
	}
}

func TestSIM15_Registry(t *testing.T) {
	fs, err := Facilities()
	if err != nil {
		t.Fatal(err)
	}
	pat := regexp.MustCompile(`^(ESC-[CP][1-9]|STR-[CP][1-9]|LFT-[1-9]|GATE-[1-9][0-9]?|PSD-[1-9])$`)
	count := map[string]int{}
	seen := map[string]bool{}
	types := map[string]bool{"escalator": true, "stair": true, "lift": true, "gate_array": true, "platform_screen_doors": true}
	for _, f := range fs {
		if !pat.MatchString(f.ID) || seen[f.ID] {
			t.Errorf("bad or duplicate id %q", f.ID)
		}
		seen[f.ID] = true
		count[strings.SplitN(f.ID, "-", 2)[0]]++
		if f.Source == "" || f.LabelID == "" || f.LabelEN == "" || !types[f.Type] || (f.Level != "concourse" && f.Level != "platform") {
			t.Errorf("incomplete row %+v", f)
		}
	}
	want := map[string]int{"ESC": 6, "STR": 7, "LFT": 3, "PSD": 2, "GATE": 2}
	for k, n := range want {
		if count[k] != n {
			t.Errorf("%s: %d; want %d", k, count[k], n)
		}
	}
	var got []string
	for _, f := range fs {
		got = append(got, f.ID+" "+f.Level)
	}
	wantRows := []string{
		"ESC-C1 concourse", "ESC-C2 concourse", "ESC-C3 concourse", "ESC-C4 concourse", "ESC-P1 platform", "ESC-P2 platform",
		"STR-C1 concourse", "STR-C2 concourse", "STR-C3 concourse", "STR-C4 concourse",
		"STR-P1 platform", "STR-P2 platform", "STR-P3 platform",
		"LFT-1 platform", "LFT-2 concourse", "LFT-3 concourse",
		"GATE-1 concourse", "GATE-2 concourse", "PSD-1 platform", "PSD-2 platform",
	}
	if !slices.Equal(got, wantRows) {
		t.Errorf("registry %v; want %v", got, wantRows)
	}
}
