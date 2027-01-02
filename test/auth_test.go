package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	firebase "firebase.google.com/go/v4"
	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/joho/godotenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/api/option"

	"perseus/internal/config"
	"perseus/internal/db"
	"perseus/internal/handler"
	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// testEnv holds all dependencies for integration tests.
type testEnv struct {
	router     *gin.Engine
	firebaseDB *sqlx.DB
	authClient *firebaseauth.Client
	apiKey     string
	redisURL   string
}

// setupTestEnv creates a real Gin router wired to a real Firebase client and PostgreSQL DB.
// The test binary must be run with DATABASE_URL and FIREBASE_SERVICE_ACCOUNT set (loaded from .env).
func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()

	// Load .env from project root (one level above test/).
	_ = godotenv.Load("../.env")

	cfg, err := config.Load()
	require.NoError(t, err, "failed to load config")

	apiKey := os.Getenv("FIREBASE_API_KEY")
	require.NotEmpty(t, apiKey, "FIREBASE_API_KEY must be set in .env")

	log := zap.NewNop()

	database := db.New(*cfg, log)
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	opt := option.WithCredentialsFile(cfg.FirebaseServiceAccount)
	app, err := firebase.NewApp(ctx, nil, opt)
	require.NoError(t, err, "failed to create firebase app")

	authClient, err := app.Auth(ctx)
	require.NoError(t, err, "failed to create firebase auth client")

	userRepo := repository.NewUserRepository(database, log)
	trackRepo := repository.NewTrackRepository(database, log)

	userService := service.NewUserService(userRepo, authClient, log)
	trackService := service.NewTrackService(trackRepo, log)

	authenticator := middleware.NewAuthenticator(authClient, log)
	authMiddleware := authenticator.Middleware()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())

	adminMiddleware := middleware.RequireAdmin(log)
	userUUIDMiddleware := middleware.UserUUIDMiddleware(userRepo, log)

	userHandler := handler.NewUserHandler(userService, log)
	trackHandler := handler.NewTrackHandler(trackService, log)

	profileRepo := repository.NewProfileRepository(database, log)
	profileService := service.NewProfileService(profileRepo, log)
	profileHandler := handler.NewProfileHandler(profileService, log)

	deviceRepo := repository.NewDeviceRepository(database, log)
	deviceService := service.NewDeviceService(deviceRepo, log)
	deviceHandler := handler.NewDeviceHandler(deviceService, log)

	vehicleRepo := repository.NewVehicleRepository(database, log)
	vehicleService := service.NewVehicleService(vehicleRepo, log)
	vehicleHandler := handler.NewVehicleHandler(vehicleService, log)

	userHandler.RegisterRoutes(router.Group(""), authMiddleware, adminMiddleware)
	trackHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)
	profileHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)
	deviceHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)
	vehicleHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)

	telemetryRepo := repository.NewTelemetryRepository(database, log)
	segmentRepo := repository.NewSegmentRepository(database, log)
	cornerRepo := repository.NewCornerRepository(database, log)
	progressRepo := repository.NewProgressRepository(database, log)
	progressService := service.NewProgressService(progressRepo, vehicleService, log)
	summaryComputer := service.NewSummaryComputer(
		telemetryRepo, segmentRepo, cornerRepo, progressService, log)
	// Analysis is a job in Postgres, processed by a runner; without one the
	// summary endpoint would answer 202 forever.
	doorbell := &testDoorbell{}
	jobRunner := service.NewAnalysisJobRunner(service.AnalysisJobRunnerDeps{
		Jobs:       repository.NewJobRepository(database, log),
		Rollups:    repository.NewRollupRepository(database, log),
		Stats:      repository.NewDriverStatsRepository(database),
		Sessions:   telemetryRepo,
		Computer:   summaryComputer,
		Progress:   progressService,
		Dispatcher: doorbell,
		Log:        log,
	})
	doorbell.runner = jobRunner
	jobsCtx, stopJobs := context.WithCancel(context.Background())
	doorbell.ctx = jobsCtx
	t.Cleanup(stopJobs)
	telemetryService := service.NewTelemetryService(service.TelemetryServiceDeps{
		Repo:     telemetryRepo,
		Segments: segmentRepo,
		Corners:  cornerRepo,
		Computer: summaryComputer,
		Vehicles: vehicleService,
		Progress: progressService,
		Queue:    jobRunner,
		Log:      log,
	})
	telemetryHandler := handler.NewTelemetryHandler(handler.TelemetryHandlerDeps{
		Service:  telemetryService,
		Delta:    service.NewDeltaService(telemetryRepo, progressRepo, log),
		Analysis: service.NewAnalysisService(telemetryRepo, log),
		Queue:    jobRunner,
		Log:      log,
	})
	telemetryHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)

	sharingRepo := repository.NewSharingRepository(database)
	sharingService := service.NewSharingService(sharingRepo, profileRepo)
	handler.NewSharingHandler(sharingService, log).
		RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)
	handler.NewSharedSessionHandler(service.NewSharedSessionService(service.SharedSessionServiceDeps{
		Sharing:  sharingRepo,
		Briefs:   telemetryRepo,
		Reads:    telemetryService,
		Delta:    service.NewDeltaService(telemetryRepo, progressRepo, log),
		Analysis: service.NewAnalysisService(telemetryRepo, log),
	}), sharingService, log).
		RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)

	linkService := service.NewSessionLinkService(repository.NewSessionLinkRepository(database), profileRepo, testLinkBase)
	handler.NewLinkPageHandler(linkService, log).RegisterRoutes(router)
	handler.NewSessionLinkHandler(linkService, log).
		RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)

	progressHandler := handler.NewProgressHandler(progressService, log)
	progressHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)

	return &testEnv{
		router:     router,
		firebaseDB: database,
		authClient: authClient,
		apiKey:     apiKey,
		redisURL:   cfg.RedisURL,
	}
}

// firebaseTestUser holds a created Firebase user and its ID token.
type firebaseTestUser struct {
	UID     string
	IDToken string
	// InternalID is the users row id. Zero for a Firebase-only identity
	// (createFirebaseUser); set for admins, which are registered like any
	// other account.
	InternalID uuid.UUID
}

// createFirebaseUser creates a Firebase user via the Admin SDK with no users row
// and returns its UID and a fresh ID token.
// The Firebase user is deleted at the end of the test.
func createFirebaseUser(t *testing.T, env *testEnv) *firebaseTestUser {
	t.Helper()

	ctx := context.Background()

	params := (&firebaseauth.UserToCreate{}).
		Email(fmt.Sprintf("test+%d@integration.example.com", randomInt())).
		Password("TestPass123!")

	record, err := env.authClient.CreateUser(ctx, params)
	require.NoError(t, err, "failed to create firebase test user via admin SDK")

	t.Cleanup(func() {
		if err := env.authClient.DeleteUser(context.Background(), record.UID); err != nil {
			t.Logf("warning: failed to delete test firebase user %s: %v", record.UID, err)
		}
	})

	customToken, err := env.authClient.CustomToken(ctx, record.UID)
	require.NoError(t, err, "failed to mint custom token")

	idToken, err := exchangeCustomToken(env.apiKey, customToken)
	require.NoError(t, err, "failed to exchange custom token for ID token")

	return &firebaseTestUser{UID: record.UID, IDToken: idToken}
}

// createAdminFirebaseUser creates a Firebase user with the admin:true custom claim
// and registers them in the database, the same as any other user: in production
// every account is created through the registration flow, and the admin claim only
// widens what that account may do. The DB row matters because the track routes run
// UserUUIDMiddleware, which rejects a Firebase identity with no user row — an admin
// token alone is not an identity the API can attribute a track to.
// The returned IDToken carries the admin claim and can be used for admin-protected endpoints.
func createAdminFirebaseUser(t *testing.T, env *testEnv) *firebaseTestUser {
	t.Helper()

	ctx := context.Background()

	params := (&firebaseauth.UserToCreate{}).
		Email(fmt.Sprintf("admin+%d@integration.example.com", randomInt())).
		Password("TestPass123!")

	record, err := env.authClient.CreateUser(ctx, params)
	require.NoError(t, err, "failed to create admin firebase user")

	t.Cleanup(func() {
		if err := env.authClient.DeleteUser(context.Background(), record.UID); err != nil {
			t.Logf("warning: failed to delete admin firebase user %s: %v", record.UID, err)
		}
	})

	err = env.authClient.SetCustomUserClaims(ctx, record.UID, map[string]any{"admin": true})
	require.NoError(t, err, "failed to set admin custom claim")

	// Mint custom token AFTER setting claims so the exchanged ID token carries them.
	customToken, err := env.authClient.CustomToken(ctx, record.UID)
	require.NoError(t, err, "failed to mint admin custom token")

	idToken, err := exchangeCustomToken(env.apiKey, customToken)
	require.NoError(t, err, "failed to exchange admin custom token for ID token")

	// Self-register: POST /users is admin-gated, and this token already carries
	// the claim, so the admin can create its own row without a bootstrap admin.
	internalID := registerDBUser(t, env, record.UID, idToken)

	return &firebaseTestUser{UID: record.UID, IDToken: idToken, InternalID: internalID}
}

// registerDBUser creates the users row for firebaseUID by calling POST /users with
// adminToken, and registers cleanup. Shared by the admin and ordinary-user helpers.
func registerDBUser(t *testing.T, env *testEnv, firebaseUID, adminToken string) uuid.UUID {
	t.Helper()

	payload := model.CreateUserInput{FirebaseAuthID: firebaseUID}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "create db user: %s", w.Body.String())

	var created model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))

	t.Cleanup(func() {
		// Hard-delete cascades to profiles and sessions (ON DELETE CASCADE).
		// Tracks use ON DELETE SET NULL, so no orphan constraint issues.
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM users WHERE id = $1", created.ID)
	})

	return created.ID
}

func getFirebaseUserByEmail(env *testEnv, email string) (*firebaseauth.UserRecord, error) {
	ctx := context.Background()
	return env.authClient.GetUserByEmail(ctx, email)
}

// exchangeCustomToken exchanges a Firebase custom token for an ID token using the REST API.
func exchangeCustomToken(apiKey, customToken string) (string, error) {
	urlBase := os.Getenv("GOOGLE_IDENTITY_TOOLKIT_API")
	url := fmt.Sprintf(
		"%s/v1/accounts:signInWithCustomToken?key=%s",
		urlBase,
		apiKey,
	)

	body, _ := json.Marshal(map[string]any{
		"token":             customToken,
		"returnSecureToken": true,
	})

	resp, err := http.Post(url, "application/json", bytes.NewReader(body)) //nolint:noctx
	if err != nil {
		return "", fmt.Errorf("REST call failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("token exchange returned %d: %s", resp.StatusCode, string(raw))
	}

	var result struct {
		IDToken string `json:"idToken"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode token exchange response: %w", err)
	}
	if result.IDToken == "" {
		return "", fmt.Errorf("empty idToken in response")
	}

	return result.IDToken, nil
}

func randomInt() int64 {
	return time.Now().UnixNano()
}

// firebaseAndDBUser holds a Firebase user with a corresponding DB user row.
type firebaseAndDBUser struct {
	UID        string
	IDToken    string
	InternalID uuid.UUID
}

// createFirebaseAndDBUser creates a Firebase user via the Admin SDK (bypassing cloud function
// triggers), then registers them in the database by calling POST /users with the admin token.
// This simulates the GCF-driven registration flow in a controlled test environment.
func createFirebaseAndDBUser(t *testing.T, env *testEnv, adminUser *firebaseTestUser) *firebaseAndDBUser {
	t.Helper()
	fbUser := createFirebaseUser(t, env)
	internalID := registerDBUser(t, env, fbUser.UID, adminUser.IDToken)

	return &firebaseAndDBUser{
		UID:        fbUser.UID,
		IDToken:    fbUser.IDToken,
		InternalID: internalID,
	}
}

// --- Tests ---

func TestAuth_MissingToken(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", nil)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestAuth_InvalidToken(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", nil)
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestCreateUser_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{
		FirebaseAuthID: fbUser.UID,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, fbUser.UID, created.FirebaseAuthID)
	assert.False(t, created.Deleted)

	var dbUser model.User
	err := env.firebaseDB.GetContext(context.Background(), &dbUser,
		"SELECT id, firebase_auth_id, deleted FROM users WHERE firebase_auth_id = $1",
		fbUser.UID,
	)
	require.NoError(t, err, "user should be persisted in PostgreSQL")
	assert.Equal(t, fbUser.UID, dbUser.FirebaseAuthID)
}

func TestCreateUser_Conflict(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: fbUser.UID}
	body, _ := json.Marshal(payload)

	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req1.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusCreated, w1.Code)

	body2, _ := json.Marshal(payload)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusConflict, w2.Code)
}

func TestCreateUser_NonAdminForbidden(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: fbUser.UID}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestGetCurrentUser_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/me", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var user model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&user))
	assert.Equal(t, dbUser.UID, user.FirebaseAuthID)
	assert.Equal(t, dbUser.InternalID, user.ID)
	assert.False(t, user.Deleted)
}

func TestGetCurrentUser_Unauthenticated(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/me", nil)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGetCurrentUser_CreatesAccountOnFirstRequest(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM users WHERE firebase_auth_id = $1", fbUser.UID)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/me", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var user model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&user))
	assert.Equal(t, fbUser.UID, user.FirebaseAuthID)
}

func TestListTracks_RequiresAuth(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks", nil)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestListTracks_WithAuth(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestCreateTrack_RequiresAuth(t *testing.T) {
	env := setupTestEnv(t)

	payload := model.CreateTrackInput{Name: "Suzuka Circuit"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestCreateTrack_WithValidAuth(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	trackName := fmt.Sprintf("Test Track %d", randomInt())
	payload := model.CreateTrackInput{Name: trackName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, trackName, created.Name)
	assert.NotEmpty(t, created.ID)

	// Cleanup the track.
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM tracks WHERE id = $1", created.ID)
	})
}

// testDoorbell stands in for Cloud Tasks: when a job is enqueued it runs the
// job endpoint's work in the background, as the task's request would.
type testDoorbell struct {
	runner service.AnalysisJobRunner
	ctx    context.Context
}

func (d *testDoorbell) Dispatch(_ context.Context, delay time.Duration) error {
	run := func() { _, _ = d.runner.RunFor(d.ctx, 20*time.Second) }
	if delay > 0 {
		time.AfterFunc(delay, run)
		return nil
	}
	go run()
	return nil
}
