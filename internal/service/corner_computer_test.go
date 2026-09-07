package service_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// cornerGeometry builds a 900 m straight line with corners at the given arc
// lengths, plus the mapper that places them.
func cornerGeometry(t *testing.T, apexesM ...float64) (model.ConfigGeometry, *service.DistanceMapper) {
	t.Helper()
	const metresPerDegLat = 111_320.0
	at := func(m float64) float64 { return 36.0 + m/metresPerDegLat }

	line := straightLine(900, 200)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	require.NotNil(t, mapper)

	corners := make([][]float64, 0, len(apexesM))
	for _, m := range apexesM {
		corners = append(corners, []float64{at(m), -121.0})
	}
	return model.ConfigGeometry{
		DrivingLine: rawJSON(t, map[string]any{"points": line}),
		Corners:     rawJSON(t, corners),
	}, mapper
}

// cornerLapSamples builds one lap of samples advancing 5 m per 0.1 s, with the
// speed and longitudinal acceleration at each metre supplied by the caller.
func cornerLapSamples(lapNumber int, lengthM float64, speedAt func(m float64) float64, accelXAt func(m float64) float64) []model.TelemetrySample {
	const step = 5.0
	var out []model.TelemetrySample
	for i := 0; float64(i)*step <= lengthM; i++ {
		d := float64(i) * step
		out = append(out, model.TelemetrySample{
			ID:        uuid.New(),
			ElapsedS:  float64(i) * 0.1,
			LapNumber: &lapNumber,
			SpeedMPH:  speedAt(d),
			AccelX:    accelXAt(d),
			DistanceM: &d,
		})
	}
	return out
}

// ── DeriveCornerPlan ──────────────────────────────────────────────────────────

func TestDeriveCornerPlan_WindowsReachHalfwayToNeighbours(t *testing.T) {
	geom, mapper := cornerGeometry(t, 200, 400, 700)

	plan := service.DeriveCornerPlan(geom, mapper, service.DefaultCornerComputerParams())
	require.NotNil(t, plan)
	require.Equal(t, 3, plan.Count())

	assert.InDelta(t, 200, plan.Apexes[0], 5)
	assert.InDelta(t, 400, plan.Apexes[1], 5)
	assert.InDelta(t, 700, plan.Apexes[2], 5)

	// Every metre of track belongs to at most one corner, so a driver reading
	// "T2 entry speed" is reading a number measured before T2 rather than
	// during T1.
	assert.InDelta(t, 300, plan.Ends[0], 5)
	assert.InDelta(t, 300, plan.Starts[1], 5)
	assert.InDelta(t, 550, plan.Ends[1], 5)
	assert.InDelta(t, 550, plan.Starts[2], 5)
}

func TestDeriveCornerPlan_CapsWindowAtMaxHalfWidth(t *testing.T) {
	geom, mapper := cornerGeometry(t, 450)

	p := service.DefaultCornerComputerParams()
	p.MaxWindowHalfM = 100
	plan := service.DeriveCornerPlan(geom, mapper, p)
	require.NotNil(t, plan)

	// A lone corner would otherwise annex the whole lap and take its entry
	// speed from wherever the car happened to be at the start line.
	assert.InDelta(t, 350, plan.Starts[0], 5)
	assert.InDelta(t, 550, plan.Ends[0], 5)
}

func TestDeriveCornerPlan_NoCornersOrNoLineYieldsNothing(t *testing.T) {
	_, mapper := cornerGeometry(t, 200)

	assert.Nil(t, service.DeriveCornerPlan(model.ConfigGeometry{}, mapper,
		service.DefaultCornerComputerParams()),
		"a config with no corners is a reason to skip corner metrics, not to invent apexes")

	geom, _ := cornerGeometry(t, 200)
	assert.Nil(t, service.DeriveCornerPlan(geom, nil,
		service.DefaultCornerComputerParams()),
		"corners cannot be placed without a racing line to place them on")
}

// ── ComputeLapCorners ─────────────────────────────────────────────────────────

func TestComputeLapCorners_FindsTheApexTheDriverActuallyUsed(t *testing.T) {
	geom, mapper := cornerGeometry(t, 400)
	plan := service.DeriveCornerPlan(geom, mapper, service.DefaultCornerComputerParams())
	require.NotNil(t, plan)

	// The driver's minimum speed is at 360 m — forty metres before the
	// authored apex, which is the "turning in too early" finding the metric
	// exists to surface.
	samples := cornerLapSamples(1, 900,
		func(m float64) float64 {
			if m < 360 {
				return 100 - (m/360)*50
			}
			return 50 + ((m-360)/540)*50
		},
		func(float64) float64 { return 0 })

	corners := service.ComputeLapCorners(uuid.New(), cleanLap(1, 90000), samples, plan,
		service.DefaultCornerComputerParams())
	require.Len(t, corners, 1)

	c := corners[0]
	require.NotNil(t, c.ApexDistanceM)
	assert.InDelta(t, 360, *c.ApexDistanceM, 5,
		"the apex reported is where the driver slowed most, not where the config says the corner is")
	require.NotNil(t, c.MinSpeedMPH)
	assert.InDelta(t, 50, *c.MinSpeedMPH, 1)
	require.NotNil(t, c.EntrySpeedMPH)
	require.NotNil(t, c.ExitSpeedMPH)
	assert.Greater(t, *c.EntrySpeedMPH, *c.MinSpeedMPH)
	assert.Greater(t, *c.ExitSpeedMPH, *c.MinSpeedMPH)
}

func TestComputeLapCorners_BrakePointIsDistanceBeforeTheApex(t *testing.T) {
	geom, mapper := cornerGeometry(t, 400)
	plan := service.DeriveCornerPlan(geom, mapper, service.DefaultCornerComputerParams())
	require.NotNil(t, plan)

	// Braking from 300 m to the apex at 400 m, then on the power out of it.
	samples := cornerLapSamples(1, 900,
		func(m float64) float64 {
			if m < 400 {
				return 100 - 50*clampFraction((m-300)/100)
			}
			return 50 + 50*clampFraction((m-400)/200)
		},
		func(m float64) float64 {
			switch {
			case m >= 300 && m < 400:
				return -0.8
			case m >= 400 && m < 600:
				return 0.4
			default:
				return 0
			}
		})

	corners := service.ComputeLapCorners(uuid.New(), cleanLap(1, 90000), samples, plan,
		service.DefaultCornerComputerParams())
	require.Len(t, corners, 1)

	c := corners[0]
	require.NotNil(t, c.BrakePointM)
	assert.InDelta(t, 100, *c.BrakePointM, 10,
		"larger means earlier: braking began 100 m before the apex")
	require.NotNil(t, c.MaxBrakeG)
	assert.InDelta(t, 0.8, *c.MaxBrakeG, 0.01)

	require.NotNil(t, c.ExitAccelTimeMS)
	assert.Greater(t, *c.ExitAccelTimeMS, 0,
		"the driver was on the power from the apex to the end of the window")
}

// A flat-out kink has no brake point. Reporting zero would read as "braked at
// the apex", which is a different and wrong claim.
func TestComputeLapCorners_NoBrakingLeavesBrakePointNull(t *testing.T) {
	geom, mapper := cornerGeometry(t, 400)
	plan := service.DeriveCornerPlan(geom, mapper, service.DefaultCornerComputerParams())
	require.NotNil(t, plan)

	samples := cornerLapSamples(1, 900,
		func(float64) float64 { return 120 },
		func(float64) float64 { return 0 })

	corners := service.ComputeLapCorners(uuid.New(), cleanLap(1, 90000), samples, plan,
		service.DefaultCornerComputerParams())
	require.Len(t, corners, 1)
	assert.Nil(t, corners[0].BrakePointM)
}

func TestComputeLapCorners_OmitsCornersTheLapNeverReached(t *testing.T) {
	geom, mapper := cornerGeometry(t, 200, 700)
	plan := service.DeriveCornerPlan(geom, mapper, service.DefaultCornerComputerParams())
	require.NotNil(t, plan)

	// The lap was abandoned halfway round; it has nothing to report about the
	// second corner and must not be zero-filled with one.
	samples := cornerLapSamples(1, 400,
		func(float64) float64 { return 80 },
		func(float64) float64 { return 0 })

	corners := service.ComputeLapCorners(uuid.New(), cleanLap(1, 90000), samples, plan,
		service.DefaultCornerComputerParams())
	require.Len(t, corners, 1)
	assert.Equal(t, 0, corners[0].CornerIndex)
}

// ── RankCorners ───────────────────────────────────────────────────────────────

func TestRankCorners_OrdersByApexSpeedLeftOnTheTable(t *testing.T) {
	sessionID := uuid.New()
	laps := []model.Lap{cleanLap(1, 90000), cleanLap(2, 90000), cleanLap(3, 90000), cleanLap(4, 90000)}

	// Corner 0: the driver carries 60 mph on their best lap and 50 usually —
	// ten mph left on the table. Corner 1: consistent, nothing available.
	speeds := map[int][]float64{
		0: {60, 50, 50, 50},
		1: {40, 40, 40, 40},
	}
	var corners []model.LapCorner
	for index, perLap := range speeds {
		for i, speed := range perLap {
			s := speed
			corners = append(corners, model.LapCorner{
				ID: uuid.New(), LapID: laps[i].ID, SessionID: sessionID,
				CornerIndex: index, MinSpeedMPH: &s, LapNumber: laps[i].LapNumber,
			})
		}
	}

	summaries := service.RankCorners(corners, laps, service.DefaultCornerComputerParams())
	require.Len(t, summaries, 2)

	assert.Equal(t, 0, summaries[0].CornerIndex, "the corner with speed available comes first")
	assert.InDelta(t, 60, summaries[0].BestMinSpeedMPH, 0.01)
	assert.InDelta(t, 50, summaries[0].MedianMinSpeedMPH, 0.01)
	assert.InDelta(t, 10, summaries[0].DeficitMPH, 0.01)
	assert.Equal(t, laps[0].ID, summaries[0].BestLapID)
	assert.Equal(t, 4, summaries[0].LapCount)

	assert.InDelta(t, 0, summaries[1].DeficitMPH, 0.01)
}

func TestRankCorners_IgnoresLapsThatAreNotClean(t *testing.T) {
	sessionID := uuid.New()
	laps := []model.Lap{cleanLap(1, 90000), cleanLap(2, 90000), cleanLap(3, 90000)}
	// A fourth lap where the driver went off and crawled through the corner.
	incident := cleanLap(4, 130000)
	incident.Quality = model.LapQualityIncident
	laps = append(laps, incident)

	var corners []model.LapCorner
	for i, speed := range []float64{60, 58, 59, 5} {
		s := speed
		corners = append(corners, model.LapCorner{
			ID: uuid.New(), LapID: laps[i].ID, SessionID: sessionID,
			CornerIndex: 0, MinSpeedMPH: &s, LapNumber: laps[i].LapNumber,
		})
	}

	summaries := service.RankCorners(corners, laps, service.DefaultCornerComputerParams())
	require.Len(t, summaries, 1)
	assert.Equal(t, 3, summaries[0].LapCount)
	assert.InDelta(t, 59, summaries[0].MedianMinSpeedMPH, 0.01,
		"the spin must not drag the driver's typical apex speed down")
}

func TestRankCorners_TooFewCleanLapsRanksNothing(t *testing.T) {
	sessionID := uuid.New()
	laps := []model.Lap{cleanLap(1, 90000), cleanLap(2, 90000)}

	var corners []model.LapCorner
	for i, speed := range []float64{60, 50} {
		s := speed
		corners = append(corners, model.LapCorner{
			ID: uuid.New(), LapID: laps[i].ID, SessionID: sessionID,
			CornerIndex: 0, MinSpeedMPH: &s,
		})
	}

	assert.Nil(t, service.RankCorners(corners, laps, service.DefaultCornerComputerParams()),
		"a median over two laps is an average of the only two laps driven")
}

func clampFraction(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
