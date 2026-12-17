// Package simtime is simulated time of day as whole seconds since midnight.
package simtime

import (
	"fmt"
	"time"
)

// T is seconds since 00:00:00.
type T int32

const (
	DayStart T = 18000
	DayEnd   T = 86399
)

// wib is Asia/Jakarta, fixed UTC+7 without DST; the container image has no tzdata.
var wib = time.FixedZone("WIB", 7*60*60)

// FromWall returns the WIB time of day and weekday of a wall-clock instant.
func FromWall(t time.Time) (T, time.Weekday) {
	t = t.In(wib)
	return T(t.Hour()*3600 + t.Minute()*60 + t.Second()), t.Weekday()
}

// Parse reads strict HH:MM:SS (00-23, 00-59, 00-59).
func Parse(s string) (T, error) {
	if len(s) != 8 || s[2] != ':' || s[5] != ':' {
		return 0, fmt.Errorf("simtime: %q is not HH:MM:SS", s)
	}
	var f [3]int
	for i, p := range [3]int{0, 3, 6} {
		a, b := s[p], s[p+1]
		if a < '0' || a > '9' || b < '0' || b > '9' {
			return 0, fmt.Errorf("simtime: %q is not HH:MM:SS", s)
		}
		f[i] = int(a-'0')*10 + int(b-'0')
	}
	if f[0] > 23 || f[1] > 59 || f[2] > 59 {
		return 0, fmt.Errorf("simtime: %q out of range", s)
	}
	return T(f[0]*3600 + f[1]*60 + f[2]), nil
}

func (t T) String() string {
	return fmt.Sprintf("%02d:%02d:%02d", t/3600, t/60%60, t%60)
}

// InJumpRange reports whether t is a valid jump target (05:00:00 to 23:59:59).
func InJumpRange(t T) bool { return t >= DayStart && t <= DayEnd }
