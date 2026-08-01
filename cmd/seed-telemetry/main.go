// Command seed-telemetry uploads synthetic sessions to a Perseus instance so
// there is something to look at in the app and something for
// cmd/derive-geometry to chew on.
//
// It signs in with an email and password through Firebase, exactly as the app
// does, and then posts to the same public /api/v1/sessions/backfill endpoint —
// no database access and no special privileges, so what it produces is
// reachable by every code path a real upload is.
//
//	export FIREBASE_API_KEY=…            # the Firebase *Web* API key
//	go run ./cmd/seed-telemetry \
//	  --api https://perseus.example.com \
//	  --email me@example.com --password '…' \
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
)

func main() {
	var (
		apiURL   = flag.String("api", "", "Perseus base URL, e.g. https://perseus.example.com")
		email    = flag.String("email", "", "account email")
		password = flag.String("password", "", "account password (or set SEED_PASSWORD)")
		configID = flag.String("config", "", "track config UUID; default picks the first track with geometry")
		sessions = flag.Int("sessions", 1, "how many sessions to upload")
		laps     = flag.Int("laps", 6, "racing laps per session, plus an out-lap")
		withOBD  = flag.Bool("obd", true, "include engine channels on the samples")
		dryRun   = flag.Bool("dry-run", false, "build everything and print, but upload nothing")
		apiKey   = flag.String("firebase-key", os.Getenv("FIREBASE_API_KEY"), "Firebase Web API key")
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
	if *apiKey == "" && !*dryRun {
		fmt.Fprintln(os.Stderr, "FIREBASE_API_KEY (the Web API key) is required to sign in")
		os.Exit(2)
	}
	*apiURL = strings.TrimRight(*apiURL, "/")

	// Loud, because the one mistake worth preventing here is running it
	// against real data.
	fmt.Printf("target   %s\naccount  %s\nplan     %d session(s) x %d laps, synthetic\n\n",
		*apiURL, *email, *sessions, *laps)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	client := &http.Client{Timeout: 2 * time.Minute}

	var token string
	if !*dryRun {
		var err error
		token, err = signIn(ctx, client, *apiKey, *email, *password)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sign-in failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("signed in")
	}

	shape, err := chooseShape(ctx, client, *apiURL, token, *configID, *dryRun)
	if err != nil {
		fmt.Fprintf(os.Stderr, "could not choose a track: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("track    %s (%d reference points, %.0fm)\n\n", shape.label, len(shape.points), shape.lengthM)

	rng := rand.New(rand.NewSource(time.Now().UnixNano())) //nolint:gosec // fake data, not crypto

	for s := 0; s < *sessions; s++ {
		// Backdated so several seeded sessions do not all land on the same
		// minute, which would make the sessions list read oddly.
		start := time.Now().Add(-time.Duration(s+1) * 26 * time.Hour).Truncate(time.Second)
		payload := buildSession(shape, start, *laps, *withOBD, rng)

		fmt.Printf("session %d  %s  %d samples across %d laps\n",
			s+1, start.Format("2006-01-02 15:04"), len(payload), *laps+1)

		if *dryRun {
			continue
		}
		if err := upload(ctx, client, *apiURL, token, shape.configID, start, payload); err != nil {
			fmt.Fprintf(os.Stderr, "  upload failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("  uploaded")
	}

	if *dryRun {
		fmt.Println("\ndry run — nothing was sent")
	}
}

// ── Firebase ────────────────────────────────────────────────────────────────

// signIn exchanges an email and password for an ID token, the same grant the
// app uses. The password is never logged, and the token is only ever put in an
// Authorization header.
func signIn(ctx context.Context, client *http.Client, apiKey, email, password string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"email":             email,
		"password":          password,
		"returnSecureToken": true,
	})
	url := "https://identitytoolkit.googleapis.com/v1/accounts:signInWithPassword?key=" + apiKey

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close() //nolint:errcheck

	var parsed struct {
		IDToken string `json:"idToken"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(res.Body)
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("unreadable response (%d)", res.StatusCode)
	}
	if parsed.IDToken == "" {
		// Firebase's own message ("INVALID_LOGIN_CREDENTIALS", "USER_DISABLED")
		// is more useful than anything this could invent.
		return "", fmt.Errorf("%s", firstNonEmpty(parsed.Error.Message, fmt.Sprintf("status %d", res.StatusCode)))
	}
	return parsed.IDToken, nil
}

// ── Track selection ─────────────────────────────────────────────────────────

type trackShape struct {
	configID uuid.UUID
	label    string
	points   []model.GeoPoint
	lengthM  float64
}

// chooseShape finds a real config to attach the session to and a closed path
// to drive round.
//
// Preference order is driving line, then corners, then a synthetic oval at the
// track's centre. That order matters for what the data is *for*: a config that
// already has a driving line is the one where laps should follow it, and a
// config that has neither is exactly the case cmd/derive-geometry exists to
// fix — so the oval has to be plausible enough to derive from.
func chooseShape(ctx context.Context, client *http.Client, apiURL, token, configID string, dryRun bool) (*trackShape, error) {
	if dryRun && token == "" {
		// Nothing to query with. A synthetic circuit still exercises every
		// line of generation below.
		return &trackShape{
			configID: uuid.MustParse("00000000-0000-0000-0000-000000000000"),
			label:    "(dry run, synthetic oval)",
			points:   oval(model.GeoPoint{Lat: 39.235, Lng: -77.972}, 400, 80),
			lengthM:  2*400 + 2*math.Pi*80,
		}, nil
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

	for _, track := range listed.Tracks {
		for _, config := range track.Configs {
			if configID != "" && config.ID.String() != configID {
				continue
			}

			label := track.Name + " / " + config.Name
			if points := parseDrivingLine(config.SampleDrivingLine); len(points) > 8 {
				return &trackShape{config.ID, label, points, pathLength(points)}, nil
			}
			if points := parsePoints(config.Corners); len(points) > 4 {
				// Corners are apexes, not a path — a handful of widely spaced
				// points that nonetheless trace the circuit's shape. Rounding
				// them into a loop is enough to drive.
				return &trackShape{config.ID, label, points, pathLength(points)}, nil
			}
			if track.CenterLat != nil && track.CenterLng != nil {
				points := oval(model.GeoPoint{Lat: *track.CenterLat, Lng: *track.CenterLng}, 400, 80)
				return &trackShape{config.ID, label + " (synthetic shape)", points, pathLength(points)}, nil
			}
			if configID != "" {
				return nil, fmt.Errorf("config %s has no geometry and its track has no centre", configID)
			}
		}
	}
	return nil, fmt.Errorf("no usable track config found")
}

// ── Session generation ──────────────────────────────────────────────────────

// buildSession drives the shape round once per lap, plus an out-lap.
func buildSession(shape *trackShape, start time.Time, laps int, withOBD bool, rng *rand.Rand) []model.IngestSampleInput {
	// A dense, evenly spaced version of the shape so a position can be looked
	// up at any distance around the lap.
	path := resample(shape.points, 2000)
	total := pathLength(path)
	out := make([]model.IngestSampleInput, 0, (laps+1)*1200)

	elapsed := 0.0
	// Lap zero is the out-lap: the same path driven slowly. The server treats
	// lap_number 0 as not a timed effort, and a session without one does not
	// look like a real session.
	for lap := 0; lap <= laps; lap++ {
		pace := 1.45
		if lap > 0 {
			// A little slower or faster each lap, so the analysis has
			// something to compare. Around 4% either way is a plausible
			// spread for one driver.
			pace = 1 + (rng.Float64()-0.5)*0.08
		}
		out = append(out, buildLap(path, total, lap, pace, start, &elapsed, withOBD, rng)...)
	}
	return out
}

// buildLap walks one lap **in time**, not in path points.
//
// That distinction is the whole realism of this file. A recorder samples at a
// fixed rate, so a slow corner receives far more samples per metre than a fast
// straight — which is exactly the bias service.ResampleByDistance exists to
// undo. Emitting one sample per path point instead would produce evenly spaced
// data that makes the derivation job look correct without ever testing it.
func buildLap(
	path []model.GeoPoint,
	totalM float64,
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

	for travelled := 0.0; travelled < totalM; {
		here := pointAt(path, travelled)
		// The stencil spans a few metres so curvature reflects the corner
		// rather than the gap between two adjacent path points.
		ahead := pointAt(path, math.Mod(travelled+12, totalM))
		behind := pointAt(path, math.Mod(travelled-12+totalM, totalM))

		// Speed from curvature: quick where the line is straight, slow through
		// a bend. Crude, but it produces the trace shape the coaching screen
		// reads — brake, minimum, accelerate.
		speedMPH := 130.0
		curvature := curvatureAt(behind, here, ahead)
		if curvature > 0 {
			radius := 1 / curvature
			speedMPH = math.Min(130, 18+math.Sqrt(math.Max(radius, 1))*4.2)
		}
		speedMPH /= pace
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
	start time.Time,
	samples []model.IngestSampleInput,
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
			TrackConfigID: &configID,
			StartedAt:     start,
			EndedAt:       ended,
			UploadID:      &uploadID,
			ChunkIndex:    &index,
			Final:         &final,
			Samples:       samples[offset:end],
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
