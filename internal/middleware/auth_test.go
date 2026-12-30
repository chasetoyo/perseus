package middleware_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	firebase "firebase.google.com/go/v4"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/api/option"

	"perseus/internal/middleware"
)

const testProject = "demo-perseus"

// answerTo sends token through the real Firebase verifier.
func answerTo(t *testing.T, projectID, token string) int {
	t.Helper()
	// The emulator skips the checks these tests are about.
	t.Setenv("FIREBASE_AUTH_EMULATOR_HOST", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("GCLOUD_PROJECT", "")
	t.Setenv("FIREBASE_CONFIG", "")

	app, err := firebase.NewApp(context.Background(),
		&firebase.Config{ProjectID: projectID, ServiceAccountID: "test@example.com"},
		option.WithoutAuthentication())
	require.NoError(t, err)
	client, err := app.Auth(context.Background())
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.NewAuthenticator(client, zap.NewNop()).Middleware())
	r.GET("/", func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

// unsignedToken has everything a real ID token has except a real signature.
func unsignedToken(t *testing.T, expires time.Time) string {
	t.Helper()
	encode := func(v any) string {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	return encode(map[string]any{"alg": "RS256", "kid": "k"}) + "." +
		encode(map[string]any{
			"iss": "https://securetoken.google.com/" + testProject,
			"aud": testProject,
			"sub": "uid-1",
			"iat": expires.Add(-time.Hour).Unix(),
			"exp": expires.Unix(),
		}) + ".c2ln"
}

func TestAuthenticator_BadToken_Returns401(t *testing.T) {
	assert.Equal(t, http.StatusUnauthorized, answerTo(t, testProject, "not-a-token"))
	assert.Equal(t, http.StatusUnauthorized,
		answerTo(t, testProject, unsignedToken(t, time.Now().Add(-time.Hour))), "expired")
}

func TestAuthenticator_NoProjectID_Returns503(t *testing.T) {
	assert.Equal(t, http.StatusServiceUnavailable,
		answerTo(t, "", unsignedToken(t, time.Now().Add(time.Hour))))
}

func TestAuthenticator_KeysOutOfReach_Returns503(t *testing.T) {
	// The Firebase client copies this transport when it is created.
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("no route to host")
		},
	}

	assert.Equal(t, http.StatusServiceUnavailable,
		answerTo(t, testProject, unsignedToken(t, time.Now().Add(time.Hour))))
}
