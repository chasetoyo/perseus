package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// driver is a signed-up account with a profile, and a shorthand for its calls.
type driver struct {
	t    *testing.T
	env  *testEnv
	user *firebaseAndDBUser
	name string
}

func newDriver(t *testing.T, env *testEnv, admin *firebaseTestUser, name string) *driver {
	t.Helper()
	d := &driver{t: t, env: env, user: createFirebaseAndDBUser(t, env, admin)}
	d.name = fmt.Sprintf("%s_%d", name, randomInt())[:min(30, len(name)+20)]
	createProfile(t, env, d.user.IDToken, model.CreateProfileInput{
		FirstName: "Alex", LastName: "Rivera", Username: d.name,
	})
	return d
}

func (d *driver) id() string { return d.user.InternalID.String() }

func (d *driver) do(method, path string, body any) *httptest.ResponseRecorder {
	d.t.Helper()
	raw := []byte{}
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+d.user.IDToken)
	req.Header.Set("Content-Type", "application/json")
	d.env.router.ServeHTTP(w, req)
	return w
}

// want makes a call, requires its status, and decodes the answer into out.
func (d *driver) want(status int, method, path string, body, out any) {
	d.t.Helper()
	w := d.do(method, path, body)
	require.Equal(d.t, status, w.Code, "%s %s: %s", method, path, w.Body.String())
	if out != nil {
		require.NoError(d.t, json.Unmarshal(w.Body.Bytes(), out))
	}
}

func (d *driver) setProfile(visibility string) {
	d.t.Helper()
	d.want(http.StatusOK, http.MethodPut, "/profile", map[string]string{"visibility": visibility}, nil)
}

// record uploads a drive that leaves from Laguna Seca's gate and heads north at
// 30 m/s, one fix a second.
func (d *driver) record(kind model.SessionType, seconds int) model.Session {
	d.t.Helper()
	start := time.Now().Add(-time.Duration(seconds) * time.Second)
	in := model.BackfillSessionInput{SessionType: kind, StartedAt: start, EndedAt: time.Now()}
	for i := range seconds {
		in.Samples = append(in.Samples, model.IngestSampleInput{
			ElapsedS: float64(i), LapNumber: 1, GPSUpdate: true, AccuracyM: 3,
			Lat: 36.5841 + float64(i)*30/111_195, Lng: -121.7534, SpeedMPH: 67,
			RecordedAt: start.Add(time.Duration(i) * time.Second),
		})
	}
	var s model.Session
	d.want(http.StatusCreated, http.MethodPost, "/sessions/backfill", in, &s)
	d.t.Cleanup(func() {
		_, _ = d.env.firebaseDB.ExecContext(context.Background(), "DELETE FROM sessions WHERE id = $1", s.ID)
	})
	return s
}

// sharedReads is every route that reads another driver's session.
func sharedReads(session uuid.UUID) []string {
	base := "/shared/sessions/" + session.String()
	return []string{
		base, base + "/summary", base + "/laps", base + "/samples", base + "/segments",
		base + "/opportunities", base + "/corners", base + "/analysis/gg", base + "/analysis/trace",
		base + "/analysis/trace?channels=speed", base + "/delta",
	}
}

// canOpen requires every one of those routes to agree on whether d can open
// the session, so one that forgot the check fails here.
func (d *driver) canOpen(session uuid.UUID, want bool, why string) {
	d.t.Helper()
	for _, path := range sharedReads(session) {
		w := d.do(http.MethodGet, path, nil)
		if !want {
			assert.Equal(d.t, http.StatusNotFound, w.Code, "%s: %s", why, path)
			continue
		}
		if strings.HasSuffix(path, "/delta") {
			continue // One lap has nothing to be compared with.
		}
		assert.Less(d.t, w.Code, 300, "%s: %s: %s", why, path, w.Body.String())
	}
}

func TestSharing_PrivateProfileNeedsAnAcceptedFollow(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, fan, stranger := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "fan"), newDriver(t, env, admin, "other")
	s := owner.record(model.SessionTypeCircuit, 20)
	assert.Equal(t, model.SessionVisibleToProfile, s.Visibility)

	fan.canOpen(s.ID, false, "a new profile is private")

	var card model.DriverCard
	fan.want(200, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, &card)
	assert.Equal(t, model.FollowRequested, card.Following)
	assert.False(t, card.CanView)
	fan.canOpen(s.ID, false, "asking is not enough")

	var requests model.DriverListResponse
	owner.want(200, http.MethodGet, "/me/follow-requests", nil, &requests)
	require.Len(t, requests.Drivers, 1)
	assert.Equal(t, fan.name, requests.Drivers[0].Username)
	assert.Equal(t, model.FollowRequested, requests.Drivers[0].FollowsYou)

	// Only the driver who was asked can answer.
	stranger.want(404, http.MethodPut, "/me/follow-requests/"+fan.id(), nil, nil)
	fan.want(404, http.MethodPut, "/me/follow-requests/"+owner.id(), nil, nil)
	fan.canOpen(s.ID, false, "nobody else can accept it")

	owner.want(200, http.MethodPut, "/me/follow-requests/"+fan.id(), nil, nil)
	fan.canOpen(s.ID, true, "accepted")
	stranger.canOpen(s.ID, false, "someone else was accepted")
	// It runs one way.
	theirs := fan.record(model.SessionTypeCircuit, 20)
	owner.canOpen(theirs.ID, false, "being followed is not following")

	var feed model.SharedSessionListResponse
	fan.want(200, http.MethodGet, "/shared/sessions", nil, &feed)
	require.Len(t, feed.Sessions, 1)
	assert.Equal(t, s.ID, feed.Sessions[0].ID)
	assert.Equal(t, owner.name, feed.Sessions[0].Driver.Username)
	stranger.want(200, http.MethodGet, "/shared/sessions", nil, &feed)
	assert.Empty(t, feed.Sessions)

	owner.want(204, http.MethodDelete, "/me/followers/"+fan.id(), nil, nil)
	fan.canOpen(s.ID, false, "removed")
}

func TestSharing_PublicProfile(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, waiting, visitor := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "wait"), newDriver(t, env, admin, "visit")
	s := owner.record(model.SessionTypeCircuit, 20)
	waiting.want(200, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, nil)

	owner.setProfile("public")
	visitor.canOpen(s.ID, true, "public")
	var counts model.SocialCounts
	owner.want(200, http.MethodGet, "/me/social", nil, &counts)
	assert.Equal(t, model.SocialCounts{Followers: 1}, counts, "turning public accepts who was waiting")

	var card model.DriverCard
	visitor.want(200, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, &card)
	assert.Equal(t, model.FollowAccepted, card.Following)

	// Private again: followers stay, visitors don't.
	visitor.want(200, http.MethodDelete, "/drivers/"+owner.id()+"/follow", nil, nil)
	owner.setProfile("private")
	visitor.canOpen(s.ID, false, "private again")
	waiting.canOpen(s.ID, true, "still a follower")
	owner.want(400, http.MethodPut, "/profile", map[string]string{"visibility": "everyone"}, nil)
}

func TestSharing_PrivateSessionAndSharingByName(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, fan, friend := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "fan"), newDriver(t, env, admin, "friend")
	owner.setProfile("public")
	fan.want(200, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, nil)
	s := owner.record(model.SessionTypeCircuit, 20)
	path := "/sessions/" + s.ID.String()

	var updated model.Session
	owner.want(200, http.MethodPut, path+"/visibility", model.SetSessionVisibilityInput{Visibility: "private"}, &updated)
	assert.Equal(t, model.SessionPrivate, updated.Visibility)
	assert.True(t, updated.UpdatedAt.After(s.UpdatedAt), "the driver's other phones have to hear of it")
	fan.canOpen(s.ID, false, "private session on a public profile")
	var profile model.DriverProfile
	fan.want(200, http.MethodGet, "/drivers/"+owner.id(), nil, &profile)
	assert.Zero(t, profile.Stats.Sessions, "a total must not count what can't be opened")

	var shares model.SessionSharesResponse
	owner.want(200, http.MethodPut, path+"/shares/"+friend.id(), nil, &shares)
	require.Len(t, shares.Drivers, 1)
	friend.canOpen(s.ID, true, "shared by name")
	fan.canOpen(s.ID, false, "shared with someone else")
	var opened model.SharedSessionResponse
	friend.want(200, http.MethodGet, "/shared/sessions/"+s.ID.String(), nil, &opened)
	assert.True(t, opened.Session.SharedWithYou)

	owner.want(200, http.MethodDelete, path+"/shares/"+friend.id(), nil, &shares)
	assert.Empty(t, shares.Drivers)
	friend.canOpen(s.ID, false, "no longer shared")

	// The other side can end it too, and only for themselves.
	owner.want(200, http.MethodPut, path+"/shares/"+friend.id(), nil, nil)
	fan.want(204, http.MethodDelete, "/shared/sessions/"+s.ID.String(), nil, nil)
	friend.canOpen(s.ID, true, "someone else left")
	friend.want(204, http.MethodDelete, "/shared/sessions/"+s.ID.String(), nil, nil)
	friend.canOpen(s.ID, false, "left")
	owner.want(200, http.MethodGet, path, nil, nil)
}

// A viewer can't change, delete or pass on a session, through any route.
func TestSharing_ViewersCannotChangeAnything(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, viewer, third := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "viewer"), newDriver(t, env, admin, "third")
	owner.setProfile("public")
	s := owner.record(model.SessionTypeCircuit, 20)
	owner.want(200, http.MethodPut, "/sessions/"+s.ID.String()+"/shares/"+viewer.id(), nil, nil)
	path := "/sessions/" + s.ID.String()

	viewer.canOpen(s.ID, true, "shared")
	for _, call := range []struct {
		method, path string
		body         any
	}{
		{http.MethodDelete, path, nil},
		{http.MethodGet, path, nil},
		{http.MethodGet, path + "/samples", nil},
		{http.MethodGet, path + "/laps", nil},
		{http.MethodGet, path + "/summary", nil},
		{http.MethodPost, path + "/summary/retry", nil},
		{http.MethodPut, path + "/visibility", model.SetSessionVisibilityInput{Visibility: "private"}},
		{http.MethodGet, path + "/shares", nil},
		{http.MethodPut, path + "/shares/" + third.id(), nil},
		{http.MethodDelete, path + "/shares/" + viewer.id(), nil},
		// The full profile record is the driver's alone, public or not.
		{http.MethodGet, "/profiles/" + owner.id(), nil},
	} {
		assert.Equal(t, http.StatusNotFound, viewer.do(call.method, call.path, call.body).Code, "%s %s", call.method, call.path)
	}
	assert.Equal(t, http.StatusForbidden, viewer.do(http.MethodDelete, "/users/"+owner.id(), nil).Code)
	// Nothing under /shared changes a session, whoever asks. These two change
	// what is on the caller's own list.
	lists := []string{"DELETE /shared/sessions/:id", "POST /shared/links/:token"}
	for _, r := range env.router.Routes() {
		if strings.HasPrefix(r.Path, "/shared/") && r.Method != http.MethodGet {
			assert.Contains(t, lists, r.Method+" "+r.Path)
		}
	}
	var after model.Session
	owner.want(200, http.MethodGet, path, nil, &after)
	assert.Equal(t, model.SessionVisibleToProfile, after.Visibility)
}

// What is sent about another driver is a fixed list, so a field added to a
// model later can't leak through here unnoticed.
func TestSharing_SendsNothingExtra(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, viewer := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "viewer")
	s := owner.record(model.SessionTypeCircuit, 20)
	w := photoRequest(env, http.MethodPut, "/profile/photo", owner.user.IDToken, testPNG(t, color.White))
	require.Equal(t, 200, w.Code)

	var limited map[string]any
	viewer.want(200, http.MethodGet, "/drivers/"+owner.id(), nil, &limited)
	assert.Equal(t, map[string]any{
		"id": owner.id(), "username": owner.name, "display_name": "Alex R.",
		"is_private": true, "can_view": false, "following": "none", "follows_you": "none",
	}, limited)
	viewer.want(404, http.MethodGet, "/drivers/"+owner.id()+"/photo", nil, nil)
	assert.Equal(t, 404, photoRequest(env, http.MethodGet, "/profiles/"+owner.id()+"/photo", viewer.user.IDToken, nil).Code)

	owner.setProfile("public")
	var full map[string]any
	viewer.want(200, http.MethodGet, "/drivers/"+owner.id(), nil, &full)
	assert.Equal(t, "Alex Rivera", full["display_name"])
	assert.ElementsMatch(t, []string{"id", "username", "display_name", "photo_url", "is_private",
		"can_view", "following", "follows_you", "stats"}, keys(full))
	assert.Equal(t, 200, photoRequest(env, http.MethodGet, full["photo_url"].(string)[len("/api/v1"):], viewer.user.IDToken, nil).Code)

	var opened struct {
		Session map[string]any `json:"session"`
	}
	viewer.want(200, http.MethodGet, "/shared/sessions/"+s.ID.String(), nil, &opened)
	delete(opened.Session, "summary") // Only once it is analysed.
	assert.ElementsMatch(t, []string{"id", "driver", "session_type", "status", "started_at", "ended_at",
		"summary_status", "shared_with_you"}, keys(opened.Session))

	_, err := env.firebaseDB.Exec(`INSERT INTO session_summaries (session_id, best_lap_ms, pace_reference_ms, pace_reference_source)
		VALUES ($1, 90000, 88000, 'personal_best_vehicle')
		ON CONFLICT (session_id) DO UPDATE SET best_lap_ms = 90000, pace_reference_ms = 88000, pace_reference_source = 'personal_best_vehicle'`, s.ID)
	require.NoError(t, err)
	var summary map[string]any
	viewer.want(200, http.MethodGet, "/shared/sessions/"+s.ID.String()+"/summary", nil, &summary)
	assert.NotNil(t, summary["best_lap_ms"])
	assert.NotContains(t, summary, "pace_reference_ms")
	assert.NotContains(t, summary, "pace_reference_source")
	viewer.want(400, http.MethodGet, "/shared/sessions/"+s.ID.String()+"/delta?reference=personal_best", nil, nil)
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSharing_FreeDriveStartsPrivateAndHidesItsEnds(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, viewer := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "viewer")
	owner.setProfile("public")
	// 200 seconds at 30 m/s: six kilometers.
	s := owner.record(model.SessionTypeFreeDrive, 200)
	assert.Equal(t, model.SessionPrivate, s.Visibility)
	viewer.canOpen(s.ID, false, "a free drive starts private")

	owner.want(200, http.MethodPut, "/sessions/"+s.ID.String()+"/visibility", model.SetSessionVisibilityInput{Visibility: "profile"}, nil)
	viewer.canOpen(s.ID, true, "the driver chose to share it")

	const from, to = 36.5841, 36.5841 + 199*30.0/111_195
	check := func(what string, lats []float64) {
		require.NotEmpty(t, lats, what)
		for _, lat := range lats {
			assert.Greater(t, math.Abs(lat-from)*111_195, 450.0, what)
			assert.Greater(t, math.Abs(lat-to)*111_195, 450.0, what)
		}
	}
	base := "/shared/sessions/" + s.ID.String()
	var columns model.SampleColumnsResponse
	viewer.want(200, http.MethodGet, base+"/samples", nil, &columns)
	check("samples", columns.Lat)
	assert.Len(t, columns.SpeedMPH, len(columns.Lat))
	var trace model.TraceResponse
	viewer.want(200, http.MethodGet, base+"/analysis/trace?points=300", nil, &trace)
	var multi model.MultiTraceResponse
	viewer.want(200, http.MethodGet, base+"/analysis/trace?channels=speed", nil, &multi)
	var a, b []float64
	for _, p := range trace.Points {
		a = append(a, p.Lat)
	}
	for _, p := range multi.Points {
		b = append(b, p.Lat)
	}
	check("trace", a)
	check("multi trace", b)

	// The driver still has all of it, cached answers included.
	owner.want(200, http.MethodGet, "/sessions/"+s.ID.String()+"/analysis/trace?points=300", nil, &trace)
	assert.InDelta(t, from, trace.Points[0].Lat, 1e-6)
}

func TestSharing_Search(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	me, open, closed := newDriver(t, env, admin, "me"), newDriver(t, env, admin, "zz_open"), newDriver(t, env, admin, "zz_shut")
	open.setProfile("public")
	find := func(d *driver, q string) []string {
		var out model.DriverListResponse
		d.want(200, http.MethodGet, "/drivers?username="+q, nil, &out)
		var names []string
		for _, c := range out.Drivers {
			names = append(names, c.Username)
		}
		return names
	}
	assert.Contains(t, find(me, "zz_open"), open.name, "public, by its start")
	assert.NotContains(t, find(me, "zz_shut"), closed.name, "private, by its start")
	assert.Equal(t, []string{closed.name}, find(me, "@"+strings.ToUpper(closed.name)), "private, by all of it")
	assert.Empty(t, find(me, me.name), "not yourself")
	assert.Empty(t, find(me, "zz"), "too short")
	assert.Empty(t, find(me, "zz%25"), "a wildcard is only a character")

	me.want(204, http.MethodPut, "/drivers/"+open.id()+"/block", nil, nil)
	assert.NotContains(t, find(me, open.name), open.name, "blocked by me")
	assert.Empty(t, find(open, me.name), "blocked me")
}

func TestSharing_Block(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, pest := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "pest")
	owner.setProfile("public")
	s := owner.record(model.SessionTypeCircuit, 20)
	pest.want(200, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, nil)
	owner.want(200, http.MethodPut, "/sessions/"+s.ID.String()+"/shares/"+pest.id(), nil, nil)
	pest.canOpen(s.ID, true, "before")

	owner.want(204, http.MethodPut, "/drivers/"+pest.id()+"/block", nil, nil)
	pest.canOpen(s.ID, false, "blocked, though the profile is public")
	pest.want(404, http.MethodGet, "/drivers/"+owner.id(), nil, nil)
	pest.want(404, http.MethodGet, "/drivers/"+owner.id()+"/sessions", nil, nil)
	pest.want(404, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, nil)
	owner.want(404, http.MethodPut, "/sessions/"+s.ID.String()+"/shares/"+pest.id(), nil, nil)
	var blocked model.DriverListResponse
	owner.want(200, http.MethodGet, "/me/blocks", nil, &blocked)
	require.Len(t, blocked.Drivers, 1)
	assert.Equal(t, pest.name, blocked.Drivers[0].Username)
	// The blocked driver can block back, and is told nothing by it.
	pest.want(204, http.MethodPut, "/drivers/"+owner.id()+"/block", nil, nil)
	pest.want(204, http.MethodDelete, "/drivers/"+owner.id()+"/block", nil, nil)

	owner.want(204, http.MethodDelete, "/drivers/"+pest.id()+"/block", nil, nil)
	var card model.DriverCard
	pest.want(200, http.MethodGet, "/drivers/"+owner.id(), nil, &card)
	assert.Equal(t, model.FollowNone, card.Following, "unblocking brings nothing back")
}

func TestSharing_EndsWithTheSessionAndTheAccount(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, viewer := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "viewer")
	owner.setProfile("public")
	first, second := owner.record(model.SessionTypeCircuit, 20), owner.record(model.SessionTypeCircuit, 30)
	viewer.want(200, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, nil)
	owner.want(200, http.MethodPut, "/sessions/"+second.ID.String()+"/shares/"+viewer.id(), nil, nil)

	owner.want(204, http.MethodDelete, "/sessions/"+first.ID.String(), nil, nil)
	viewer.canOpen(first.ID, false, "deleted session")
	viewer.canOpen(second.ID, true, "the other one")

	owner.want(204, http.MethodDelete, "/users/"+owner.id(), nil, nil)
	viewer.canOpen(second.ID, false, "deleted account")
	viewer.want(404, http.MethodGet, "/drivers/"+owner.id(), nil, nil)
	var following model.DriverListResponse
	viewer.want(200, http.MethodGet, "/me/following", nil, &following)
	assert.Empty(t, following.Drivers)
	var left int
	require.NoError(t, env.firebaseDB.Get(&left, `SELECT (SELECT count(*) FROM follows WHERE followee_id = $1)
		+ (SELECT count(*) FROM session_shares WHERE session_id = $2)`, owner.user.InternalID, second.ID))
	assert.Zero(t, left)

	// The same goes for a viewer whose token outlives their account.
	other, gone := newDriver(t, env, admin, "stays"), newDriver(t, env, admin, "gone")
	other.setProfile("public")
	s := other.record(model.SessionTypeCircuit, 20)
	gone.canOpen(s.ID, true, "before")
	gone.want(204, http.MethodDelete, "/users/"+gone.id(), nil, nil)
	_, err := env.firebaseDB.Exec(`UPDATE users SET deleted = true WHERE id = $1`, gone.user.InternalID)
	require.NoError(t, err)
	for _, path := range sharedReads(s.ID) {
		assert.GreaterOrEqual(t, gone.do(http.MethodGet, path, nil).Code, 400, path)
	}
}

func TestSharing_UnfinishedSessionsAreNotShown(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, viewer := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "viewer")
	owner.setProfile("public")
	s := owner.record(model.SessionTypeCircuit, 20)
	_, err := env.firebaseDB.Exec(`UPDATE sessions SET status = 'active' WHERE id = $1`, s.ID)
	require.NoError(t, err)
	viewer.canOpen(s.ID, false, "where a driver is right now is nobody's business")
}

func TestSharing_UsernamesDifferByMoreThanCase(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, other := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "other")
	other.want(409, http.MethodPut, "/profile", map[string]string{"username": strings.ToUpper(owner.name)}, nil)
	owner.want(200, http.MethodPut, "/profile", map[string]string{"username": strings.ToUpper(owner.name)}, nil)
}

func TestSharing_NeedsAProfileAndSignIn(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner := newDriver(t, env, admin, "owner")
	nameless := &driver{t: t, env: env, user: createFirebaseAndDBUser(t, env, admin)}
	nameless.want(400, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, nil)
	owner.want(404, http.MethodPut, "/drivers/"+owner.id()+"/follow", nil, nil)
	owner.want(400, http.MethodGet, "/drivers/not-an-id", nil, nil)

	for _, path := range append(sharedReads(uuid.New()), "/drivers?username=abc", "/drivers/"+owner.id(), "/me/social", "/me/followers") {
		w := httptest.NewRecorder()
		env.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusUnauthorized, w.Code, path)
	}
}
