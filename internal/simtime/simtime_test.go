package simtime

import "testing"

func TestSimtimeParseFormat(t *testing.T) {
	ok := []struct {
		in   string
		want T
	}{{"07:00:00", 25200}, {"23:59:59", 86399}, {"00:00:00", 0}, {"05:06:30", 18390}}
	for _, c := range ok {
		got, err := Parse(c.in)
		if err != nil || got != c.want {
			t.Errorf("Parse(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
		if got.String() != c.in {
			t.Errorf("String() = %q; want %q", got.String(), c.in)
		}
	}
	for _, in := range []string{"24:00:00", "7:00:00", "07:60:00", "07:00:60", "", "07:00", "07-00-00", "+7:00:00", "07:00:0a"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) want error", in)
		}
	}
}

func TestSIM04_JumpRange(t *testing.T) {
	for _, c := range []struct {
		s    string
		want bool
	}{{"04:59:59", false}, {"05:00:00", true}, {"23:59:59", true}} {
		v, err := Parse(c.s)
		if err != nil {
			t.Fatal(err)
		}
		if InJumpRange(v) != c.want {
			t.Errorf("InJumpRange(%s) = %v; want %v", c.s, !c.want, c.want)
		}
	}
	if DayStart != 18000 || DayEnd != 86399 {
		t.Error("day bounds")
	}
}
