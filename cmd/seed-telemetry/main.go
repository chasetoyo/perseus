// Command seed-telemetry uploads synthetic sessions to a Perseus instance so
// there is something to look at in the app and something for
// cmd/derive-geometry to chew on.
//
// It signs in with an email and password through Firebase, exactly as the app
// does, and then posts to the same public /api/v1/sessions/backfill endpoint —
// no database access and no special privileges, so what it produces is
// reachable by every code path a real upload is.
//
//	go run ./cmd/seed-telemetry \
//	  --api https://perseus.example.com \
//	  --email me@example.com --password '…' \
//	  --dates 06-01-2026,06-15-2026 \
//	  --lap-time 1m32s --lap-variance 1.5s --min-lap-time 1m30s \
//	  --dry-run
//
// Everything it writes is fake. Point it at a development instance; if you
// point it at production you will be putting invented laps in a real driver's
// history, and nothing here can tell the difference.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"perseus/internal/model"
)

const (
	// sampleHz matches what the app records at, because the point of the
	// exercise is data shaped like the real thing.
	sampleHz = 10

	// samplesPerChunk keeps each request well inside any body limit. A ten-lap
	// session at 10Hz is roughly nine thousand samples.
	samplesPerChunk = 2000

	// gpsNoiseM is the scatter added to every fix. Real phone GPS on a clear
	// day sits around here, and geometry derived from noiseless laps would
	// prove nothing about the derivation job.
	gpsNoiseM = 2.0

	earthRadiusM = 6371008.8

	// sessionSpacing separates sessions that were not given an explicit date.
	// Slightly over a day, so consecutive sessions land on consecutive dates
	// at drifting times rather than stacking on one minute.
	sessionSpacing = 26 * time.Hour

	// outLapPace is how much slower than a racing lap the out-lap is driven.
	outLapPace = 1.45

	// inLapFraction is how far round the driver gets before peeling off into
	// the pits. Far enough to record a real stretch of driving, nowhere near
	// far enough to be mistaken for a complete lap.
	inLapFraction = 0.45

	// defaultSpreadFraction is the lap-to-lap scatter used when --lap-variance
	// says nothing: one standard deviation at 2% of the lap time, which is
	// about what one driver's consistency looks like over a session.
	defaultSpreadFraction = 0.02
)

// dateFormats are the month-day-year spellings --dates accepts. A bare date
// gets a plausible track-day start time; a date with a clock is taken at its
// word.
var dateFormats = []struct {
	layout   string
	hasClock bool
}{
	{"01-02-2006", false},
	{"01/02/2006", false},
	{"1-2-2006", false},
	{"1/2/2006", false},
	{"01-02-2006 15:04", true},
	{"01/02/2006 15:04", true},
	{"1-2-2006 15:04", true},
	{"1/2/2006 15:04", true},
	{"01-02-2006 15:04:05", true},
	{"01/02/2006 15:04:05", true},
	{"1-2-2006 15:04:05", true},
	{"1/2/2006 15:04:05", true},
}

func main() {
	var (
		apiURL   = flag.String("api", "", "Perseus base URL, e.g. https://perseus.example.com")
		email    = flag.String("email", "", "account email")
		password = flag.String("password", "", "account password (or set SEED_PASSWORD)")
		configID = flag.String("config", "", "track config UUID; default picks a random track config with geometry")
		dates    = flag.String("dates", "", "comma-separated session dates as MM-DD-YYYY (optionally 'MM-DD-YYYY HH:MM'); default backdates from now")
		sessions = flag.Int("sessions", 1, "how many sessions to upload; defaults to the number of --dates given")
		laps     = flag.Int("laps", 6, "racing laps per session, plus an out-lap")
		sessType = flag.String("session-type", string(model.SessionTypeCircuit), "session type: circuit, hill_climb, free_drive or drag")
		withOBD  = flag.Bool("obd", true, "include engine channels on the samples")
		inLap    = flag.Bool("in-lap", false, "end each session with an unfinished lap back to the pits")
		seed     = flag.Int64("seed", 0, "random seed; 0 picks one from the clock")
		dryRun   = flag.Bool("dry-run", false, "build everything and print, but upload nothing")

		lapTime     = flag.Duration("lap-time", 0, "average racing lap time, e.g. 1m32s; default is whatever the track's shape produces")
		lapVariance = flag.Duration("lap-variance", 0, "one standard deviation of lap-to-lap scatter, e.g. 1500ms; default is 2% of the lap time")
		minLapTime  = flag.Duration("min-lap-time", 0, "no lap quicker than this; 0 for no floor")
		maxLapTime  = flag.Duration("max-lap-time", 0, "no lap slower than this; 0 for no ceiling")
	)
	flag.Parse()

	if *password == "" {
		*password = os.Getenv("SEED_PASSWORD")
	}
	if *apiURL == "" || *email == "" || (*password == "" && !*dryRun) {
		fmt.Fprintln(os.Stderr, "--api, --email and a password are required")
		flag.Usage()
		os.Exit(2)
	}
	*apiURL = strings.TrimRight(*apiURL, "/")

	// The backfill endpoint requires a session type and will not infer one
	// from --config, so reject a bad value here rather than at the far end of
	// a sign-in and a few thousand generated samples.
	sessionType := model.SessionType(*sessType)
	if !sessionType.IsValid() {
		fmt.Fprintf(os.Stderr, "--session-type: %q is not one of circuit, hill_climb, free_drive, drag\n", *sessType)
		os.Exit(2)
	}

	plan := lapPlan{target: *lapTime, spread: *lapVariance, min: *minLapTime, max: *maxLapTime}
	if err := plan.validate(); err != nil {
		fmt.Fprintf(os.Stderr, "lap timing: %v\n", err)
		os.Exit(2)
	}

	if *seed == 0 {
		*seed = time.Now().UnixNano()
	}
	rng := rand.New(rand.NewSource(*seed)) //nolint:gosec // fake data, not crypto

	requested, err := parseDates(*dates, rng)
	if err != nil {
		fmt.Fprintf(os.Stderr, "--dates: %v\n", err)
		os.Exit(2)
	}
	// A list of dates is itself a session count, unless one was asked for.
	if len(requested) > 0 && !flagPassed("sessions") {
		*sessions = len(requested)
	}
	starts := sessionStarts(requested, *sessions)

	// Loud, because the one mistake worth preventing here is running it
	// against real data.
	fmt.Printf("target   %s\naccount  %s\nplan     %d session(s) x %d laps, synthetic (seed %d)\nlaps     %s\n\n",
		*apiURL, *email, *sessions, *laps, *seed, plan.describe())

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	client := &http.Client{Timeout: 2 * time.Minute}

	var token string
	if !*dryRun {
		token, err = signIn(ctx, client, *apiURL, *email, *password)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sign-in failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("signed in")
	}

	shapes, err := collectShapes(ctx, client, *apiURL, token, *configID, *dryRun)
	if err != nil {
		fmt.Fprintf(os.Stderr, "could not choose a track: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("tracks   %d config(s) available to draw from\n\n", len(shapes))

	for s, start := range starts {
		// A different circuit per session, so a seeded account looks like a
		// season rather than one car going round one track forever.
		shape := shapes[rng.Intn(len(shapes))]
		payload, lapTimings, lapTimes := buildSession(shape, start, *laps, plan, *withOBD, *inLap, rng)

		fmt.Printf("session %d  %s  %s (%d reference points, %.0fm)  %d samples across %d laps\n",
			s+1, start.Format("01-02-2006 15:04"), shape.label, len(shape.points), shape.lengthM,
			len(payload), len(lapTimings))
		fmt.Printf("           %s\n", summariseLaps(lapTimes))
		if *inLap {
			fmt.Printf("           lap %d is an in-lap: started, never closed\n", *laps+1)
		}

		if *dryRun {
			continue
		}
		if err := upload(ctx, client, *apiURL, token, shape.configID, sessionType, start, payload, lapTimings); err != nil {
			fmt.Fprintf(os.Stderr, "  upload failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("  uploaded")
	}

	if *dryRun {
		fmt.Println("\ndry run — nothing was sent")
	}
}

// ── Dates ───────────────────────────────────────────────────────────────────

// parseDates reads the comma-separated month-day-year list from --dates.
//
// Dates are interpreted in the machine's local zone, because that is the zone
// the person typing "06-01-2026" means; the server stores UTC either way. A
// date with no clock is given a random late-morning start, since a track day
// beginning at midnight would read as obviously fake.
func parseDates(list string, rng *rand.Rand) ([]time.Time, error) {
	if strings.TrimSpace(list) == "" {
		return nil, nil
	}

	out := make([]time.Time, 0, 4)
	for _, field := range strings.Split(list, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}

		parsed, ok := parseDate(field, rng)
		if !ok {
			return nil, fmt.Errorf("%q is not MM-DD-YYYY or 'MM-DD-YYYY HH:MM'", field)
		}
		out = append(out, parsed)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no dates found")
	}

	// Oldest first, so session numbering runs forwards through the history
	// however the list was typed.
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out, nil
}

func parseDate(field string, rng *rand.Rand) (time.Time, bool) {
	for _, format := range dateFormats {
		parsed, err := time.ParseInLocation(format.layout, field, time.Local)
		if err != nil {
			continue
		}
		if !format.hasClock {
			// Somewhere between 09:00 and 15:00, on the minute.
			parsed = parsed.Add(time.Duration(9*60+rng.Intn(6*60)) * time.Minute)
		}
		return parsed.Truncate(time.Second), true
	}
	return time.Time{}, false
}

// sessionStarts fixes when each session begins: the given dates first, then
// steps forward from the last one. With no dates at all it falls back to
// backdating from now, so the default behaviour is unchanged.
func sessionStarts(dates []time.Time, count int) []time.Time {
	starts := make([]time.Time, 0, count)
	for i := 0; i < count; i++ {
		switch {
		case i < len(dates):
			starts = append(starts, dates[i])
		case len(starts) > 0:
			starts = append(starts, starts[len(starts)-1].Add(sessionSpacing))
		default:
			starts = append(starts, time.Now().Add(-time.Duration(count-i)*sessionSpacing).Truncate(time.Second))
		}
	}
	return starts
}

func flagPassed(name string) bool {
	seen := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			seen = true
		}
	})
	return seen
}

// ── Firebase ────────────────────────────────────────────────────────────────

// signIn exchanges an email and password for an ID token, the same grant the
// app uses. The password is never logged, and the token is only ever put in an
// Authorization header.
func signIn(ctx context.Context, client *http.Client, apiURL, email, password string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"username": email,
		"password": password,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/api/v1/auth/login", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close() //nolint:errcheck

	raw, _ := io.ReadAll(res.Body)
	var tokenExchange model.CustomTokenExchangeResponse
	if err := json.Unmarshal(raw, &tokenExchange); err != nil {
		return "", fmt.Errorf("unreadable response (%d)", res.StatusCode)
	}
	if tokenExchange.AccessToken == "" {
		// Firebase's own message ("INVALID_LOGIN_CREDENTIALS", "USER_DISABLED")
		// is more useful than anything this could invent.
		return "", fmt.Errorf("%s", fmt.Sprintf("status %d", res.StatusCode))
	}
	return tokenExchange.AccessToken, nil
}

// ── Track selection ─────────────────────────────────────────────────────────

type trackShape struct {
	configID uuid.UUID
	label    string
	points   []model.GeoPoint
	lengthM  float64
}

// collectShapes gathers every real config a session could be attached to,
// each with a closed path to drive round. Sessions then draw from the set at
// random, so a seed run spreads across tracks and configs instead of hammering
// whichever one the API happened to list first.
//
// Per config the preference order is driving line, then corners, then a
// synthetic oval at the track's centre. That order matters for what the data
// is *for*: a config that already has a driving line is the one where laps
// should follow it, and a config that has neither is exactly the case
// cmd/derive-geometry exists to fix — so the oval has to be plausible enough
// to derive from.
func collectShapes(ctx context.Context, client *http.Client, apiURL, token, configID string, dryRun bool) ([]*trackShape, error) {
	if dryRun && token == "" {
		// Nothing to query with. A synthetic circuit still exercises every
		// line of generation below.
		return []*trackShape{{
			configID: uuid.MustParse("00000000-0000-0000-0000-000000000000"),
			label:    "(dry run, synthetic oval)",
			points:   oval(model.GeoPoint{Lat: 39.235, Lng: -77.972}, 400, 80),
			lengthM:  2*400 + 2*math.Pi*80,
		}}, nil
	}

	body, err := get(ctx, client, apiURL+"/api/v1/tracks?limit=200", token)
	if err != nil {
		return nil, err
	}

	var listed struct {
		Tracks []struct {
			ID      uuid.UUID `json:"id"`
			Name    string    `json:"name"`
			Configs []struct {
				ID                uuid.UUID       `json:"id"`
				Name              string          `json:"name"`
				StartLine         json.RawMessage `json:"start_line"`
				Corners           json.RawMessage `json:"corners"`
				SampleDrivingLine json.RawMessage `json:"sample_driving_line"`
			} `json:"configs"`
			CenterLat *float64 `json:"center_lat"`
			CenterLng *float64 `json:"center_lng"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return nil, fmt.Errorf("unexpected /tracks response: %w", err)
	}

	shapes := make([]*trackShape, 0, 64)
	for _, track := range listed.Tracks {
		for _, config := range track.Configs {
			if configID != "" && config.ID.String() != configID {
				continue
			}

			label := track.Name + " / " + config.Name
			switch {
			case len(parseDrivingLine(config.SampleDrivingLine)) > 8:
				points := parseDrivingLine(config.SampleDrivingLine)
				shapes = append(shapes, &trackShape{config.ID, label, points, pathLength(points)})
			case len(parsePoints(config.Corners)) > 4:
				// Corners are apexes, not a path — a handful of widely spaced
				// points that nonetheless trace the circuit's shape. Rounding
				// them into a loop is enough to drive.
				points := parsePoints(config.Corners)
				shapes = append(shapes, &trackShape{config.ID, label, points, pathLength(points)})
			case track.CenterLat != nil && track.CenterLng != nil:
				points := oval(model.GeoPoint{Lat: *track.CenterLat, Lng: *track.CenterLng}, 400, 80)
				shapes = append(shapes, &trackShape{config.ID, label + " (synthetic shape)", points, pathLength(points)})
			case configID != "":
				return nil, fmt.Errorf("config %s has no geometry and its track has no centre", configID)
			}
		}
	}
	if len(shapes) == 0 {
		if configID != "" {
			return nil, fmt.Errorf("config %s was not found", configID)
		}
		return nil, fmt.Errorf("no usable track config found")
	}
	return shapes, nil
}

// ── Lap timing ──────────────────────────────────────────────────────────────

// lapPlan is what the --lap-time family asked for, before any track is known.
// Zero in every field means "whatever the shape gives", which is what the
// seeder did before these flags existed.
type lapPlan struct {
	target time.Duration // average racing lap
	spread time.Duration // one standard deviation of lap-to-lap scatter
	min    time.Duration // hard floor, 0 for none
	max    time.Duration // hard ceiling, 0 for none
}

func (p lapPlan) validate() error {
	for name, d := range map[string]time.Duration{
		"--lap-time": p.target, "--lap-variance": p.spread,
		"--min-lap-time": p.min, "--max-lap-time": p.max,
	} {
		if d < 0 {
			return fmt.Errorf("%s cannot be negative", name)
		}
	}
	if p.min > 0 && p.max > 0 && p.min > p.max {
		return fmt.Errorf("--min-lap-time %s is slower than --max-lap-time %s", p.min, p.max)
	}
	if p.target > 0 && p.min > 0 && p.target < p.min {
		return fmt.Errorf("--lap-time %s is quicker than --min-lap-time %s", p.target, p.min)
	}
	if p.target > 0 && p.max > 0 && p.target > p.max {
		return fmt.Errorf("--lap-time %s is slower than --max-lap-time %s", p.target, p.max)
	}
	return nil
}

func (p lapPlan) describe() string {
	if p == (lapPlan{}) {
		return "paced by each track's own shape"
	}

	parts := make([]string, 0, 3)
	if p.target > 0 {
		parts = append(parts, fmt.Sprintf("%s average", formatLap(p.target)))
	} else {
		parts = append(parts, "track-paced average")
	}
	if p.spread > 0 {
		parts = append(parts, fmt.Sprintf("±%s scatter", formatLap(p.spread)))
	}
	switch {
	case p.min > 0 && p.max > 0:
		parts = append(parts, fmt.Sprintf("held between %s and %s", formatLap(p.min), formatLap(p.max)))
	case p.min > 0:
		parts = append(parts, fmt.Sprintf("no quicker than %s", formatLap(p.min)))
	case p.max > 0:
		parts = append(parts, fmt.Sprintf("no slower than %s", formatLap(p.max)))
	}
	return strings.Join(parts, ", ")
}

// lapTiming is a plan resolved against one particular circuit, in seconds:
// every open question answered, ready to draw from.
type lapTiming struct {
	mean  float64
	sigma float64
	min   float64
	max   float64
}

// resolve settles the plan against the lap time this track's shape produces at
// full pace. A bare pair of bounds implies the average between them, so
// --min-lap-time with --max-lap-time is useful on its own.
func (p lapPlan) resolve(naturalS float64) lapTiming {
	t := lapTiming{min: seconds(p.min), max: seconds(p.max)}
	if t.max <= 0 {
		t.max = math.Inf(1)
	}

	switch {
	case p.target > 0:
		t.mean = seconds(p.target)
	case p.min > 0 && p.max > 0:
		t.mean = (t.min + t.max) / 2
	default:
		t.mean = clamp(naturalS, t.min, t.max)
	}

	t.sigma = seconds(p.spread)
	if t.sigma <= 0 {
		t.sigma = t.mean * defaultSpreadFraction
	}

	// A normal draw is unbounded, so an unset floor still needs one: half the
	// average is far outside any real spread but keeps the pace positive.
	if t.min <= 0 {
		t.min = t.mean / 2
	}
	return t
}

func (t lapTiming) draw(rng *rand.Rand) float64 {
	return clamp(t.mean+rng.NormFloat64()*t.sigma, t.min, t.max)
}

func seconds(d time.Duration) float64 { return d.Seconds() }

func formatLap(d time.Duration) string {
	s := d.Seconds()
	if s < 60 {
		return fmt.Sprintf("%.3fs", s)
	}
	return fmt.Sprintf("%d:%06.3f", int(s)/60, math.Mod(s, 60))
}

// summariseLaps reports what was actually generated, which is the only honest
// check that the requested timing was met — the generator steps in fixed time
// slices, so it lands near a target rather than exactly on it.
func summariseLaps(laps []time.Duration) string {
	if len(laps) == 0 {
		return "no racing laps"
	}
	best, worst, total := laps[0], laps[0], time.Duration(0)
	for _, d := range laps {
		if d < best {
			best = d
		}
		if d > worst {
			worst = d
		}
		total += d
	}
	return fmt.Sprintf("laps  %s best, %s average, %s worst",
		formatLap(best), formatLap(total/time.Duration(len(laps))), formatLap(worst))
}

// ── Session generation ──────────────────────────────────────────────────────

// buildSession drives the shape round once per lap, plus an out-lap, and
// reports how long each racing lap took.
func buildSession(
	shape *trackShape,
	start time.Time,
	laps int,
	plan lapPlan,
	withOBD bool,
	inLap bool,
	rng *rand.Rand,
) ([]model.IngestSampleInput, []model.BackfillLapInput, []time.Duration) {
	// A dense, evenly spaced version of the shape so a position can be looked
	// up at any distance around the lap.
	path := resample(shape.points, 2000)
	total := pathLength(path)

	// What this circuit gives when driven flat out. Every requested lap time is
	// expressed against it, since pace scales the speed trace uniformly and so
	// scales the lap time with it.
	natural := naturalLapSeconds(path, total)
	timing := plan.resolve(natural)

	out := make([]model.IngestSampleInput, 0, (laps+2)*1200)
	lapTimes := make([]time.Duration, 0, laps)
	timings := make([]model.BackfillLapInput, 0, laps+2)

	// at converts a session-elapsed offset into the wall-clock stamp the samples
	// at that offset carry, so reported lap bounds and sample timestamps cannot
	// drift apart.
	at := func(elapsed float64) time.Time {
		return start.Add(time.Duration(elapsed * float64(time.Second)))
	}

	elapsed := 0.0
	// Lap zero is the out-lap: the same path driven slowly. The server treats
	// lap_number 0 as not a timed effort, and a session without one does not
	// look like a real session.
	for lap := 0; lap <= laps; lap++ {
		pace := outLapPace * timing.mean / natural
		if lap > 0 {
			// A different lap time each time round, so the analysis has
			// something to compare.
			pace = timing.draw(rng) / natural
		}

		began := elapsed
		out = append(out, buildLap(path, total, total, lap, pace, start, &elapsed, withOBD, rng)...)

		// The exact interval driven, not the span of the samples that recorded
		// it — which is the whole point of reporting laps separately. Deriving
		// it from the samples would lose the last sample interval of every lap.
		duration := time.Duration((elapsed - began) * float64(time.Second))
		ended, durationMS := at(elapsed), int(duration.Milliseconds())
		timings = append(timings, model.BackfillLapInput{
			LapNumber:  lap,
			StartedAt:  at(began),
			EndedAt:    &ended,
			DurationMS: &durationMS,
		})
		if lap > 0 {
			lapTimes = append(lapTimes, duration)
		}
	}

	// The in-lap: the driver peels off part-way round and never crosses the
	// line again, so it has a start and no end. Driven at out-lap pace, since
	// nobody is pushing on the way back to the pits.
	if inLap {
		began := elapsed
		pace := outLapPace * timing.mean / natural
		out = append(out, buildLap(path, total, total*inLapFraction, laps+1, pace, start, &elapsed, withOBD, rng)...)
		timings = append(timings, model.BackfillLapInput{
			LapNumber: laps + 1,
			StartedAt: at(began),
		})
	}

	return out, timings, lapTimes
}

// naturalLapSeconds walks the circuit at full pace to find the lap time its
// shape implies. It steps exactly as buildLap does, so the pace it calibrates
// lands on the requested lap time rather than near it.
func naturalLapSeconds(path []model.GeoPoint, totalM float64) float64 {
	const dt = 1.0 / sampleHz

	lap := 0.0
	for travelled := 0.0; travelled < totalM; lap += dt {
		mps := speedMPHAt(path, totalM, travelled) * 0.44704
		if mps <= 0 {
			break
		}
		travelled += mps * dt
	}
	return lap
}

// buildLap walks one lap **in time**, not in path points.
//
// That distinction is the whole realism of this file. A recorder samples at a
// fixed rate, so a slow corner receives far more samples per metre than a fast
// straight — which is exactly the bias service.ResampleByDistance exists to
// undo. Emitting one sample per path point instead would produce evenly spaced
// data that makes the derivation job look correct without ever testing it.
// driveM is how far around the circuit to go before stopping, which is totalM
// for every lap but an in-lap. totalM still governs the curvature lookups, so a
// partial lap is the first part of the real circuit rather than a shrunken
// version of the whole thing.
func buildLap(
	path []model.GeoPoint,
	totalM float64,
	driveM float64,
	lapNumber int,
	pace float64,
	start time.Time,
	elapsed *float64,
	withOBD bool,
	rng *rand.Rand,
) []model.IngestSampleInput {
	const dt = 1.0 / sampleHz

	samples := make([]model.IngestSampleInput, 0, 1200)
	previousMPS := 0.0

	for travelled := 0.0; travelled < driveM; {
		here := pointAt(path, travelled)
		// The stencil spans a few metres so curvature reflects the corner
		// rather than the gap between two adjacent path points.
		ahead := pointAt(path, math.Mod(travelled+12, totalM))
		behind := pointAt(path, math.Mod(travelled-12+totalM, totalM))

		curvature := curvatureAt(behind, here, ahead)
		speedMPH := speedFromCurvature(curvature) / pace
		mps := speedMPH * 0.44704

		// Longitudinal G from how the speed is changing, lateral from the
		// bend. Both are what the app derives on-device, so the shape of the
		// numbers matters more than their precision.
		accelX := 0.0
		if len(samples) > 0 {
			accelX = (mps - previousMPS) / dt / 9.81
		}
		accelY := curvature * mps * mps / 9.81

		sample := model.IngestSampleInput{
			ElapsedS:   *elapsed,
			LapNumber:  lapNumber,
			GPSUpdate:  true,
			AccuracyM:  2.5 + rng.Float64(),
			Lat:        here.Lat + metresToLat(rng.NormFloat64()*gpsNoiseM),
			Lng:        here.Lng + metresToLng(rng.NormFloat64()*gpsNoiseM, here.Lat),
			AltitudeM:  180 + rng.NormFloat64(),
			SpeedMPH:   speedMPH,
			Heading:    bearing(here, ahead),
			AccelX:     clamp(accelX, -1.4, 1.0),
			AccelY:     clamp(accelY, -1.6, 1.6),
			AccelZ:     1 + rng.NormFloat64()*0.05,
			RecordedAt: start.Add(time.Duration(*elapsed * float64(time.Second))),
		}

		// Engine channels land sparsely, only where a value changed, which is
		// how the recorder stores them and what the playback graph expects.
		if withOBD && len(samples)%5 == 0 {
			sample.OBDUpdate = true
			sample.OBD = map[string]float64{
				"Engine RPM":          1200 + speedMPH*48 + rng.NormFloat64()*60,
				"Throttle (%)":        clamp(accelX*70+35, 0, 100),
				"Coolant Temp (C)":    88 + rng.NormFloat64(),
				"Intake Air Temp (C)": 31 + rng.NormFloat64(),
			}
		}

		samples = append(samples, sample)
		previousMPS = mps
		*elapsed += dt
		travelled += mps * dt
	}
	return samples
}

// speedMPHAt is the full-pace speed the model asks for at a distance around
// the lap. buildLap works from a curvature it already has; the lap-time
// calibration has to look it up.
func speedMPHAt(path []model.GeoPoint, totalM, travelled float64) float64 {
	here := pointAt(path, travelled)
	ahead := pointAt(path, math.Mod(travelled+12, totalM))
	behind := pointAt(path, math.Mod(travelled-12+totalM, totalM))
	return speedFromCurvature(curvatureAt(behind, here, ahead))
}

// speedFromCurvature is the whole driver model: quick where the line is
// straight, slow through a bend. Crude, but it produces the trace shape the
// coaching screen reads — brake, minimum, accelerate.
func speedFromCurvature(curvature float64) float64 {
	if curvature <= 0 {
		return 130
	}
	radius := 1 / curvature
	return math.Min(130, 18+math.Sqrt(math.Max(radius, 1))*4.2)
}

// pointAt interpolates a position at a distance around the closed path.
func pointAt(path []model.GeoPoint, distance float64) model.GeoPoint {
	if len(path) == 0 {
		return model.GeoPoint{}
	}
	// The path is evenly spaced by construction, so the index is arithmetic
	// rather than a search — this runs once per sample per lap.
	spacing := pathLength(path) / float64(len(path))
	if spacing <= 0 {
		return path[0]
	}
	exact := distance / spacing
	i := int(exact) % len(path)
	f := exact - math.Floor(exact)
	next := path[(i+1)%len(path)]
	return model.GeoPoint{
		Lat: path[i].Lat + (next.Lat-path[i].Lat)*f,
		Lng: path[i].Lng + (next.Lng-path[i].Lng)*f,
	}
}

// ── Upload ──────────────────────────────────────────────────────────────────

// upload posts the session in chunks under one upload ID, which is what makes
// a retry safe: the server matches on the ID rather than creating a second
// session.
func upload(
	ctx context.Context,
	client *http.Client,
	apiURL, token string,
	configID uuid.UUID,
	sessionType model.SessionType,
	start time.Time,
	samples []model.IngestSampleInput,
	laps []model.BackfillLapInput,
) error {
	uploadID := uuid.NewString()
	ended := start.Add(time.Duration(samples[len(samples)-1].ElapsedS * float64(time.Second)))

	for offset, chunk := 0, 0; offset < len(samples); chunk++ {
		end := offset + samplesPerChunk
		if end > len(samples) {
			end = len(samples)
		}
		final := end == len(samples)
		index := chunk

		payload := model.BackfillSessionInput{
			SessionType:   sessionType,
			TrackConfigID: &configID,
			StartedAt:     start,
			EndedAt:       ended,
			UploadID:      &uploadID,
			ChunkIndex:    &index,
			Final:         &final,
			Samples:       samples[offset:end],
		}
		// Lap timing rides on the final chunk, which is the only one that
		// reads it — and the only one guaranteed to be sent after every lap
		// has been driven.
		if final {
			payload.Laps = laps
		}

		body, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/api/v1/sessions/backfill", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)

		res, err := client.Do(req)
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close() //nolint:errcheck
		if res.StatusCode >= 300 {
			return fmt.Errorf("chunk %d: %s: %s", chunk, res.Status, strings.TrimSpace(string(raw)))
		}

		fmt.Printf("  chunk %d  %d samples  %s\n", chunk, end-offset, res.Status)
		offset = end
	}
	return nil
}

func get(ctx context.Context, client *http.Client, url, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// ── Geometry helpers ────────────────────────────────────────────────────────

func parseDrivingLine(raw json.RawMessage) []model.GeoPoint {
	if len(raw) == 0 {
		return nil
	}
	var wrapper struct {
		Points []model.GeoPoint `json:"points"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil
	}
	return wrapper.Points
}

func parsePoints(raw json.RawMessage) []model.GeoPoint {
	if len(raw) == 0 {
		return nil
	}
	var pairs [][]float64
	if err := json.Unmarshal(raw, &pairs); err != nil {
		return nil
	}
	out := make([]model.GeoPoint, 0, len(pairs))
	for _, p := range pairs {
		if len(p) >= 2 {
			out = append(out, model.GeoPoint{Lat: p[0], Lng: p[1]})
		}
	}
	return out
}

// oval is a stadium centred on a point: two straights joined by two bends.
func oval(centre model.GeoPoint, straightM, radiusM float64) []model.GeoPoint {
	const perSide = 60
	points := make([]model.GeoPoint, 0, perSide*4)
	at := func(x, y float64) model.GeoPoint {
		return model.GeoPoint{
			Lat: centre.Lat + metresToLat(y),
			Lng: centre.Lng + metresToLng(x, centre.Lat),
		}
	}
	for i := 0; i < perSide; i++ {
		points = append(points, at(-straightM/2+straightM*float64(i)/perSide, -radiusM))
	}
	for i := 0; i < perSide; i++ {
		t := -math.Pi/2 + math.Pi*float64(i)/perSide
		points = append(points, at(straightM/2+radiusM*math.Cos(t), radiusM*math.Sin(t)))
	}
	for i := 0; i < perSide; i++ {
		points = append(points, at(straightM/2-straightM*float64(i)/perSide, radiusM))
	}
	for i := 0; i < perSide; i++ {
		t := math.Pi/2 + math.Pi*float64(i)/perSide
		points = append(points, at(-straightM/2+radiusM*math.Cos(t), radiusM*math.Sin(t)))
	}
	return points
}

// resample spreads n points evenly by distance around a closed path.
func resample(points []model.GeoPoint, n int) []model.GeoPoint {
	if len(points) < 3 {
		return points
	}
	loop := append(append([]model.GeoPoint(nil), points...), points[0])

	cumulative := make([]float64, len(loop))
	for i := 1; i < len(loop); i++ {
		cumulative[i] = cumulative[i-1] + haversine(loop[i-1], loop[i])
	}
	total := cumulative[len(cumulative)-1]
	if total <= 0 {
		return points
	}

	out := make([]model.GeoPoint, 0, n)
	for i := 0; i < n; i++ {
		target := total * float64(i) / float64(n)
		for j := 1; j < len(cumulative); j++ {
			if cumulative[j] < target {
				continue
			}
			span := cumulative[j] - cumulative[j-1]
			f := 0.0
			if span > 0 {
				f = (target - cumulative[j-1]) / span
			}
			out = append(out, model.GeoPoint{
				Lat: loop[j-1].Lat + (loop[j].Lat-loop[j-1].Lat)*f,
				Lng: loop[j-1].Lng + (loop[j].Lng-loop[j-1].Lng)*f,
			})
			break
		}
	}
	return out
}

func pathLength(points []model.GeoPoint) float64 {
	if len(points) < 2 {
		return 0
	}
	total := 0.0
	for i := 1; i < len(points); i++ {
		total += haversine(points[i-1], points[i])
	}
	return total + haversine(points[len(points)-1], points[0])
}

func haversine(a, b model.GeoPoint) float64 {
	lat1 := a.Lat * math.Pi / 180
	lat2 := b.Lat * math.Pi / 180
	dLat := (b.Lat - a.Lat) * math.Pi / 180
	dLng := (b.Lng - a.Lng) * math.Pi / 180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadiusM * math.Asin(math.Min(1, math.Sqrt(h)))
}

func curvatureAt(a, b, c model.GeoPoint) float64 {
	cosLat := math.Cos(b.Lat * math.Pi / 180)
	toXY := func(p model.GeoPoint) (float64, float64) {
		return earthRadiusM * (p.Lng - b.Lng) * math.Pi / 180 * cosLat,
			earthRadiusM * (p.Lat - b.Lat) * math.Pi / 180
	}
	ax, ay := toXY(a)
	bx, by := toXY(b)
	cx, cy := toXY(c)
	area2 := math.Abs((bx-ax)*(cy-ay) - (by-ay)*(cx-ax))
	denom := math.Hypot(bx-ax, by-ay) * math.Hypot(cx-bx, cy-by) * math.Hypot(ax-cx, ay-cy)
	if denom == 0 {
		return 0
	}
	return 2 * area2 / denom
}

func bearing(from, to model.GeoPoint) float64 {
	lat1 := from.Lat * math.Pi / 180
	lat2 := to.Lat * math.Pi / 180
	dLng := (to.Lng - from.Lng) * math.Pi / 180
	y := math.Sin(dLng) * math.Cos(lat2)
	x := math.Cos(lat1)*math.Sin(lat2) - math.Sin(lat1)*math.Cos(lat2)*math.Cos(dLng)
	return math.Mod(math.Atan2(y, x)*180/math.Pi+360, 360)
}

func metresToLat(m float64) float64 { return m / earthRadiusM * 180 / math.Pi }

func metresToLng(m, atLat float64) float64 {
	return m / (earthRadiusM * math.Cos(atLat*math.Pi/180)) * 180 / math.Pi
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
