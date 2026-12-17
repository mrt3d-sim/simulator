package world

import (
	"fmt"
	"math"
	"strconv"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

// CrowdLevel classifies platform occupancy (SIM-13): below CrowdBusyAt normal, up to and
// including CrowdCrowdedAbove busy, above it crowded.
func CrowdLevel(occ float64, a config.Assumptions) contracts.CrowdLevel {
	switch {
	case occ > a.CrowdCrowdedAbove.Value:
		return contracts.Crowded
	case occ >= a.CrowdBusyAt.Value:
		return contracts.Busy
	default:
		return contracts.Normal
	}
}

// occupancy is the platform occupancy of track index k, rounded to 2 dp as published.
func (w *World) occupancy(k int) float64 {
	n := w.waiting[k]
	for _, c := range w.egress[k] {
		n += c.n
	}
	occ := min(1, float64(n)/float64(w.p.A.PlatformCapacity.Value))
	return math.Round(occ*100) / 100
}

func (w *World) renderPlatforms(t simtime.T) []contracts.Platform {
	next := [tracks]simtime.T{-1, -1}
	if t >= simtime.DayStart {
		next = w.nextDepartures()
	}
	out := make([]contracts.Platform, 0, len(next))
	for i, d := range next {
		occ := w.occupancy(i)
		p := contracts.Platform{
			Track:      i + 1,
			Waiting:    w.waiting[i],
			Occupancy:  float32(occ),
			CrowdLevel: CrowdLevel(occ, w.p.A),
		}
		if d >= 0 {
			s := d.String()
			p.NextDeparture = &s
		}
		out = append(out, p)
	}
	return out
}

func (w *World) newAlertID() string {
	w.alertSeq++
	return fmt.Sprintf("alr-%04d", w.alertSeq)
}

// crowdAlerts raises alert.platform_crowded when a platform turns crowded and ends it once
// occupancy falls below CrowdCrowdedAbove (SIM-14). It returns prev unchanged if nothing changed.
func (w *World) crowdAlerts(prev []contracts.Alert, platforms []contracts.Platform, t simtime.T) []contracts.Alert {
	out := prev
	changed := false
	for _, p := range platforms {
		track := strconv.Itoa(p.Track)
		active := -1
		for i, al := range out {
			if al.Key == contracts.AlertPlatformCrowded && al.Subject.Id == track {
				active = i
				break
			}
		}
		occ := float64(p.Occupancy)
		switch {
		case active < 0 && p.CrowdLevel == contracts.Crowded:
			if !changed {
				out, changed = append([]contracts.Alert{}, out...), true
			}
			out = append(out, contracts.Alert{
				Id:       w.newAlertID(),
				Key:      contracts.AlertPlatformCrowded,
				Params:   map[string]string{"track": track},
				Severity: contracts.Warning,
				Subject:  contracts.AlertSubject{Kind: contracts.AlertSubjectKindPlatform, Id: track},
				RaisedAt: t.String(),
			})
		case active >= 0 && occ < w.p.A.CrowdCrowdedAbove.Value:
			n := make([]contracts.Alert, 0, len(out)-1)
			n = append(n, out[:active]...)
			out, changed = append(n, out[active+1:]...), true
		}
	}
	return out
}
