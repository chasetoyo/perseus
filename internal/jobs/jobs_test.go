package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/api/idtoken"
	"google.golang.org/api/option"
)

func TestCloudTasks_CreatesAnAuthenticatedTask(t *testing.T) {
	var path string
	var body map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(raw, &body))
		_, _ = w.Write([]byte(`{"name":"projects/p/locations/l/queues/q/tasks/1"}`))
	}))
	defer api.Close()

	d, err := NewCloudTasks(context.Background(), CloudTasksConfig{
		Queue:          "projects/p/locations/l/queues/q",
		URL:            "https://perseus.example.run.app/internal/jobs/run",
		ServiceAccount: "jobs@p.iam.gserviceaccount.com",
		Audience:       "https://perseus.example.run.app",
		Deadline:       5 * time.Minute,
	}, option.WithEndpoint(api.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	require.NoError(t, d.Dispatch(context.Background(), 0))

	assert.Equal(t, "/v2/projects/p/locations/l/queues/q/tasks", path)
	task := body["task"].(map[string]any)
	req := task["httpRequest"].(map[string]any)
	assert.Equal(t, "POST", req["httpMethod"])
	assert.Equal(t, "https://perseus.example.run.app/internal/jobs/run", req["url"])
	oidc := req["oidcToken"].(map[string]any)
	assert.Equal(t, "jobs@p.iam.gserviceaccount.com", oidc["serviceAccountEmail"])
	assert.Equal(t, "https://perseus.example.run.app", oidc["audience"])
	assert.Equal(t, "300s", task["dispatchDeadline"])
	assert.Nil(t, task["scheduleTime"], "no delay means due now")
}

func TestCloudTasks_ADelayBecomesAScheduleTime(t *testing.T) {
	var body map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer api.Close()
	d, err := NewCloudTasks(context.Background(), CloudTasksConfig{
		Queue: "projects/p/locations/l/queues/q", URL: "https://x/internal/jobs/run",
		ServiceAccount: "a@b", Audience: "https://x", Deadline: time.Minute,
	}, option.WithEndpoint(api.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	require.NoError(t, d.Dispatch(context.Background(), 45*time.Second))

	at, err := time.Parse(time.RFC3339, body["task"].(map[string]any)["scheduleTime"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(45*time.Second), at, 5*time.Second)
}

func TestCloudTasks_AnAPIErrorIsReturned(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"code":403,"message":"denied"}}`, http.StatusForbidden)
	}))
	defer api.Close()
	d, err := NewCloudTasks(context.Background(), CloudTasksConfig{
		Queue: "projects/p/locations/l/queues/q", URL: "https://x", ServiceAccount: "a@b", Deadline: time.Minute,
	}, option.WithEndpoint(api.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	assert.Error(t, d.Dispatch(context.Background(), 0))
}

func TestHTTP_CallsTheEndpointWithTheToken(t *testing.T) {
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Method + " " + r.Header.Get("Authorization"))
	}))
	defer srv.Close()

	require.NoError(t, NewHTTP(srv.URL, "s3cret").Dispatch(context.Background(), 0))

	assert.Eventually(t, func() bool { return got.Load() == "POST Bearer s3cret" }, 2*time.Second, 10*time.Millisecond)
}

func router(v Verifier) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/internal/jobs/run", Middleware(v, zap.NewNop()), func(c *gin.Context) { c.Status(http.StatusOK) })
	return r
}

func call(r http.Handler, auth string) int {
	req := httptest.NewRequest(http.MethodPost, "/internal/jobs/run", nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func TestToken_OnlyTheSharedSecretPasses(t *testing.T) {
	r := router(NewToken("s3cret"))

	assert.Equal(t, http.StatusOK, call(r, "Bearer s3cret"))
	assert.Equal(t, http.StatusNotFound, call(r, "Bearer wrong"))
	assert.Equal(t, http.StatusNotFound, call(r, "s3cret"))
	assert.Equal(t, http.StatusNotFound, call(r, ""))
}

func TestOIDC_OnlyTheAllowedAccountForThisServicePasses(t *testing.T) {
	v := NewOIDC("https://svc.run.app", "jobs@p.iam.gserviceaccount.com")
	v.validate = func(_ context.Context, token, audience string) (*idtoken.Payload, error) {
		assert.Equal(t, "https://svc.run.app", audience, "the audience is always this service's")
		switch token {
		case "good":
			return &idtoken.Payload{Claims: map[string]any{"email": "JOBS@p.iam.gserviceaccount.com", "email_verified": true}}, nil
		case "other-account":
			return &idtoken.Payload{Claims: map[string]any{"email": "someone@else.com", "email_verified": true}}, nil
		case "unverified":
			return &idtoken.Payload{Claims: map[string]any{"email": "jobs@p.iam.gserviceaccount.com"}}, nil
		}
		return nil, errors.New("bad signature")
	}
	r := router(v)

	assert.Equal(t, http.StatusOK, call(r, "Bearer good"))
	assert.Equal(t, http.StatusNotFound, call(r, "Bearer other-account"))
	assert.Equal(t, http.StatusNotFound, call(r, "Bearer unverified"))
	assert.Equal(t, http.StatusNotFound, call(r, "Bearer forged"))
	assert.Equal(t, http.StatusNotFound, call(r, ""))
}
