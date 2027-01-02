package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

const testLinkBase = "https://links.example.com"

func linkPicture(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	return out.Bytes()
}

// saveLink asks for a link to a session.
func (d *driver) saveLink(session uuid.UUID, picture []byte) *httptest.ResponseRecorder {
	d.t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/sessions/"+session.String()+"/link", bytes.NewReader(picture))
	req.Header.Set("Authorization", "Bearer "+d.user.IDToken)
	d.env.router.ServeHTTP(w, req)
	return w
}

// makeLink makes a link and returns it with its token.
func (d *driver) makeLink(session uuid.UUID) (model.SessionLink, string) {
	d.t.Helper()
	w := d.saveLink(session, linkPicture(d.t))
	require.Equal(d.t, http.StatusOK, w.Code, w.Body.String())
	var link model.SessionLink
	require.NoError(d.t, json.Unmarshal(w.Body.Bytes(), &link))
	token, ok := strings.CutPrefix(link.URL, testLinkBase+"/s/")
	require.True(d.t, ok, link.URL)
	return link, token
}

// visit loads an address the way a browser with no account does.
func visit(env *testEnv, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestSessionLink_OpensAPrivateSessionUntilStopped(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, viewer, named := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "viewer"), newDriver(t, env, admin, "named")
	s := owner.record(model.SessionTypeCircuit, 20)
	other := owner.record(model.SessionTypeCircuit, 30)
	base := "/sessions/" + s.ID.String()
	owner.want(200, http.MethodPut, base+"/visibility", map[string]string{"visibility": "private"}, nil)
	owner.want(404, http.MethodGet, base+"/link", nil, nil)

	link, token := owner.makeLink(s.ID)
	assert.Zero(t, link.OpenedBy)
	again, _ := owner.makeLink(s.ID)
	assert.Equal(t, link.URL, again.URL, "asking again keeps the link already sent")

	viewer.canOpen(s.ID, false, "having a link is not enough until it is opened")
	var opened map[string]any
	viewer.want(200, http.MethodPost, "/shared/links/"+token, nil, &opened)
	assert.Equal(t, map[string]any{"session_id": s.ID.String(), "is_own": false}, opened)
	viewer.want(200, http.MethodPost, "/shared/links/"+token, nil, nil)
	viewer.canOpen(s.ID, true, "opened the link")
	viewer.canOpen(other.ID, false, "a link opens one session")
	viewer.want(404, http.MethodDelete, base, nil, nil)
	viewer.want(404, http.MethodGet, base+"/link", nil, nil)
	assert.Equal(t, 404, viewer.saveLink(s.ID, linkPicture(t)).Code, "only its driver makes a link")

	// The driver sees how many, and the list of names stays names they chose.
	owner.want(200, http.MethodGet, base+"/link", nil, &link)
	assert.Equal(t, 1, link.OpenedBy)
	var shares model.DriverListResponse
	owner.want(200, http.MethodGet, base+"/shares", nil, &shares)
	assert.Empty(t, shares.Drivers)

	owner.want(200, http.MethodPost, "/shared/links/"+token, nil, &opened)
	assert.Equal(t, true, opened["is_own"])

	// Shared by name after opening the link: that outlives it.
	named.want(200, http.MethodPost, "/shared/links/"+token, nil, nil)
	owner.want(200, http.MethodPut, base+"/shares/"+named.id(), nil, nil)

	viewer.want(204, http.MethodDelete, base+"/link", nil, nil)
	viewer.canOpen(s.ID, true, "a viewer cannot stop it")
	owner.want(204, http.MethodDelete, base+"/link", nil, nil)
	owner.want(204, http.MethodDelete, base+"/link", nil, nil)
	viewer.canOpen(s.ID, false, "the link was stopped")
	named.canOpen(s.ID, true, "shared by name")
	viewer.want(404, http.MethodPost, "/shared/links/"+token, nil, nil)
	assert.Equal(t, 404, visit(env, "/s/"+token).Code)
	assert.Equal(t, 404, visit(env, "/s/"+token+"/picture.jpg").Code)

	_, fresh := owner.makeLink(s.ID)
	assert.NotEqual(t, token, fresh, "a stopped link never comes back")
}

func TestSessionLink_Page(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner := newDriver(t, env, admin, "owner")
	s := owner.record(model.SessionTypeCircuit, 20)
	_, token := owner.makeLink(s.ID)

	// A track's name is a driver's own words.
	var layout uuid.UUID
	require.NoError(t, env.firebaseDB.Get(&layout, `
		WITH t AS (INSERT INTO tracks (name, user_id) VALUES ('<script>x</script> "Ring"', $1) RETURNING id)
		INSERT INTO track_configs (track_id, name, created_by) SELECT id, 'Main', $1 FROM t RETURNING id`, owner.user.InternalID))
	_, err := env.firebaseDB.Exec(`UPDATE sessions SET track_config_id = $2 WHERE id = $1`, s.ID, layout)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(), `UPDATE sessions SET track_config_id = NULL WHERE id = $1`, s.ID)
		_, _ = env.firebaseDB.ExecContext(context.Background(), `DELETE FROM track_configs WHERE id = $1`, layout)
	})

	w := visit(env, "/s/"+token)
	page := w.Body.String()
	require.Equal(t, 200, w.Code)
	assert.Contains(t, page, `<meta property="og:image" content="`+testLinkBase+"/s/"+token+"/picture.jpg?v=")
	assert.Contains(t, page, `href="com.chasetoyo.orion://s/`+token+`"`)
	assert.Contains(t, page, "&lt;script&gt;")
	assert.NotContains(t, page, "<script")
	assert.NotContains(t, page, "ZgotmplZ", "the template refused a value")
	for _, private := range []string{owner.name, "Rivera", owner.id(), s.ID.String()} {
		assert.NotContains(t, page, private)
	}
	assert.Contains(t, w.Header().Get("Content-Security-Policy"), "default-src 'none'")
	assert.Equal(t, "noindex", w.Header().Get("X-Robots-Tag"))
	assert.Empty(t, w.Header().Get("Set-Cookie"))

	w = visit(env, "/s/"+token+"/picture.jpg")
	require.Equal(t, 200, w.Code)
	_, format, err := image.DecodeConfig(w.Body)
	require.NoError(t, err)
	assert.Equal(t, "jpeg", format, "encoded again, so nothing hidden in the upload is passed on")

	for _, path := range []string{"/s/nope", "/s/AAAAAAAAAAAAAAAAAAAAAA", "/s/AAAAAAAAAAAAAAAAAAAAAA/picture.jpg"} {
		w = visit(env, path)
		assert.Equal(t, 404, w.Code, path)
		assert.Contains(t, w.Body.String(), "available", path)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"), path)
	}
}

func TestSessionLink_Refusals(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner, viewer := newDriver(t, env, admin, "owner"), newDriver(t, env, admin, "viewer")
	s := owner.record(model.SessionTypeCircuit, 20)

	assert.Equal(t, 400, owner.saveLink(s.ID, []byte("<html>")).Code)
	assert.Equal(t, 404, owner.saveLink(uuid.New(), linkPicture(t)).Code)
	assert.Equal(t, 401, visit(env, "/sessions/"+s.ID.String()+"/link").Code)
	viewer.want(404, http.MethodPost, "/shared/links/nope", nil, nil)

	_, token := owner.makeLink(s.ID)
	viewer.want(200, http.MethodPost, "/shared/links/"+token, nil, nil)
	owner.want(204, http.MethodPut, "/drivers/"+viewer.id()+"/block", nil, nil)
	viewer.canOpen(s.ID, false, "blocked")
	viewer.want(404, http.MethodPost, "/shared/links/"+token, nil, nil)

	_, err := env.firebaseDB.Exec(`UPDATE sessions SET status = 'active' WHERE id = $1`, s.ID)
	require.NoError(t, err)
	assert.Equal(t, 404, visit(env, "/s/"+token).Code, "a session under way")
	assert.Equal(t, 404, owner.saveLink(s.ID, linkPicture(t)).Code)
}

func TestSessionLink_EndsWithTheSessionAndTheAccount(t *testing.T) {
	env := setupTestEnv(t)
	admin := createAdminFirebaseUser(t, env)
	owner := newDriver(t, env, admin, "owner")
	first, second := owner.record(model.SessionTypeCircuit, 20), owner.record(model.SessionTypeFreeDrive, 90)
	_, one := owner.makeLink(first.ID)
	_, two := owner.makeLink(second.ID)
	assert.Contains(t, visit(env, "/s/"+two).Body.String(), "A drive on Orion")

	owner.want(204, http.MethodDelete, "/sessions/"+first.ID.String(), nil, nil)
	assert.Equal(t, 404, visit(env, "/s/"+one).Code)
	assert.Equal(t, 200, visit(env, "/s/"+two).Code)
	owner.want(204, http.MethodDelete, "/users/"+owner.id(), nil, nil)
	assert.Equal(t, 404, visit(env, "/s/"+two).Code)

	var left int
	require.NoError(t, env.firebaseDB.Get(&left,
		`SELECT count(*) FROM session_links WHERE session_id IN ($1, $2)`, first.ID, second.ID))
	assert.Zero(t, left, "the pictures go at once")
}
