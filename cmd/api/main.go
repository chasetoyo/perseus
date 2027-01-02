package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	firebase "firebase.google.com/go/v4"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	limiter "github.com/ulule/limiter/v3"
	redisstore "github.com/ulule/limiter/v3/drivers/store/redis"
	"go.uber.org/zap"
	"google.golang.org/api/option"

	_ "perseus/docs"
	"perseus/internal/config"
	"perseus/internal/db"
	"perseus/internal/handler"
	"perseus/internal/health"
	"perseus/internal/jobs"
	"perseus/internal/middleware"
	"perseus/internal/repository"
	"perseus/internal/service"

	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// @title           Perseus Track Manager API
// @version         0.1.0
// @description     APIs for managing race tracks, configurations, and user linking.
// @termsOfService  https://github.com/chasetoyo/perseus

// @contact.name   Perseus Engineering Team
// @contact.email  engineering@perseus.io

// @license.name   Apache 2.0
// @license.url    http://www.apache.org/licenses/LICENSE-2.0.html

// @host      localhost:8080
// @BasePath  /

// @schemes http https

// @securityDefinitions.oauth2.password OAuth2Password
// @tokenUrl /api/v1/auth/login
// @scope.openid openid

const (
	// healthTimeout covers Firebase's first call on a cold instance, which also
	// fetches an access token.
	healthTimeout = 3 * time.Second
	// healthTTL is shorter than any sensible probe interval, so a probe always
	// gets a fresh answer.
	healthTTL = 5 * time.Second
)

// linkPageRate limits the public pages of session links, per address.
var linkPageRate = limiter.Rate{Period: time.Minute, Limit: 1200}

type versionResponse struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
}

// Health godoc
// @Summary      Service health check
// @Description  Checks that the database, Firebase Auth and Redis are usable, and says which one is not. The answer is reused for a few seconds.
// @Tags         Diagnostics
// @Produce      json
// @Success      200  {object}  health.Report
// @Failure      503  {object}  health.Report
// @Router       /health [get]
func healthHandler(checker *health.Checker) gin.HandlerFunc {
	return func(c *gin.Context) {
		report := checker.Report()
		status := http.StatusOK
		if !report.Healthy() {
			status = http.StatusServiceUnavailable
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(status, report)
	}
}

// Version godoc
// @Summary      Service version
// @Description  Returns the service name, semantic version, and (when deployed) the commit SHA
// @Tags         Diagnostics
// @Produce      json
// @Success      200  {object}  versionResponse
// @Router       /version [get]
func versionHandler(serviceName, serviceVersion, commit string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, versionResponse{Service: serviceName, Version: serviceVersion, Commit: commit})
	}
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	logger, err := newLogger()
	if err != nil {
		panic(err)
	}
	defer logger.Sync()

	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	database := db.New(*cfg, logger)
	defer database.Close()

	database.SetMaxOpenConns(cfg.DBMaxConns)
	database.SetMaxIdleConns(cfg.DBMaxConns)
	database.SetConnMaxLifetime(time.Hour)

	ctx := context.Background()
	opt := option.WithCredentialsFile(cfg.FirebaseServiceAccount)
	app, err := firebase.NewApp(ctx, nil, opt)
	if err != nil {
		logger.Fatal("failed to create firebase app", zap.Error(err))
	}

	authClient, err := app.Auth(ctx)
	if err != nil {
		logger.Fatal("failed to create firebase auth client", zap.Error(err))
	}

	userRepo := repository.NewUserRepository(database, logger)
	trackRepo := repository.NewTrackRepository(database, logger)
	profileRepo := repository.NewProfileRepository(database, logger)
	deviceRepo := repository.NewDeviceRepository(database, logger)
	vehicleRepo := repository.NewVehicleRepository(database, logger)

	userService := service.NewUserService(userRepo, authClient, logger)
	trackService := service.NewTrackService(trackRepo, logger)
	profileService := service.NewProfileService(profileRepo, logger)
	deviceService := service.NewDeviceService(deviceRepo, logger)
	vehicleService := service.NewVehicleService(vehicleRepo, logger)

	// Redis client
	redisOpts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		logger.Fatal("invalid REDIS_URL", zap.Error(err))
	}
	redisClient := redis.NewClient(redisOpts)
	defer redisClient.Close()

	if err := redisClient.Ping(ctx).Err(); err != nil {
		logger.Warn("redis ping failed at startup; rate limiting will be unavailable", zap.Error(err))
	}

	rateLimitRate, err := limiter.NewRateFromFormatted(cfg.RateLimitRate)
	if err != nil {
		logger.Fatal("invalid RATE_LIMIT format", zap.String("rate", cfg.RateLimitRate), zap.Error(err))
	}
	rateLimitStore, err := redisstore.NewStore(redisClient)
	if err != nil {
		logger.Fatal("failed to create rate limit store", zap.Error(err))
	}
	rateLimiter := limiter.New(rateLimitStore, rateLimitRate)

	firebaseAuthService := service.NewFirebaseAuthService(cfg, logger)
	authenticator := middleware.NewAuthenticator(authClient, logger)
	authMiddleware := authenticator.Middleware()

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(middleware.Logger(logger))

	// Before the rate limiter, which needs Redis: with Redis down it would answer
	// 500 before the check could say so. The checker limits its own work instead.
	router.GET("/health", healthHandler(health.NewChecker(map[string]health.Check{
		"database": health.Database(database),
		"auth":     health.Auth(authClient),
		"redis":    health.Redis(redisClient),
	}, healthTimeout, healthTTL, logger)))

	// Also before it, with a limit of their own. Links are opened through Firebase
	// Hosting, so many people arrive from one address, and a busy link must not
	// use up the allowance the app's own requests share.
	linkService := service.NewSessionLinkService(repository.NewSessionLinkRepository(database), profileRepo, cfg.LinkBaseURL)
	linkLimitStore, err := redisstore.NewStoreWithOptions(redisClient, limiter.StoreOptions{Prefix: "links"})
	if err != nil {
		logger.Fatal("failed to create link rate limit store", zap.Error(err))
	}
	handler.NewLinkPageHandler(linkService, logger).RegisterRoutes(router,
		middleware.RateLimitBehindProxy(limiter.New(linkLimitStore, linkPageRate), cfg.TrustedProxyHops))

	router.Use(middleware.RateLimitBehindProxy(rateLimiter, cfg.TrustedProxyHops))

	// After rate limiting, so a flood is turned away before any body is read.
	router.Use(middleware.BodyLimit(middleware.DefaultMaxBodyBytes, middleware.RouteBodyLimits))
	router.Use(middleware.GunzipBody(middleware.GzipBodyRoutes))
	router.Use(middleware.RejectNUL())
	// Trace, g-g and list payloads compress 5-10x; Cloud Run does not do it for us.
	router.Use(gzip.Gzip(gzip.DefaultCompression))

	router.GET("/version", versionHandler(cfg.ServiceName, cfg.ServiceVersion, cfg.CommitSHA))
	// API docs are for local development only; production does not publish them.
	if cfg.Environment != "production" {
		router.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
		router.GET("/oauth2-redirect.html", func(c *gin.Context) {
			c.File("./docs/oauth2-redirect.html")
		})
	}

	adminMiddleware := middleware.RequireAdmin(logger)
	userUUIDMiddleware := middleware.UserUUIDMiddleware(userRepo, logger)

	userHandler := handler.NewUserHandler(userService, logger)
	trackHandler := handler.NewTrackHandler(trackService, logger)
	authHandler := handler.NewAuthHandler(userService, firebaseAuthService, logger)
	profileHandler := handler.NewProfileHandler(profileService, logger)
	deviceHandler := handler.NewDeviceHandler(deviceService, logger)
	vehicleHandler := handler.NewVehicleHandler(vehicleService, logger)

	v1 := router.Group("/api/v1")
	userHandler.RegisterRoutes(v1, authMiddleware, adminMiddleware)
	trackHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)
	authHandler.RegisterRoutes(v1)
	profileHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)
	deviceHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)
	vehicleHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	// Telemetry and analysis stack
	telemetryRepo := repository.NewTelemetryRepository(database, logger)
	segmentRepo := repository.NewSegmentRepository(database, logger)
	cornerRepo := repository.NewCornerRepository(database, logger)
	progressRepo := repository.NewProgressRepository(database, logger)

	progressService := service.NewProgressService(progressRepo, vehicleService, logger)
	summaryComputer := service.NewSummaryComputer(
		telemetryRepo, segmentRepo, cornerRepo, progressService, logger)

	// Analysis runs as durable jobs in Postgres. Nothing here loops in the
	// background: Cloud Run only gives an instance CPU while it serves a
	// request, so a job is run by a request to POST /internal/jobs/run, which
	// Cloud Tasks makes when one is enqueued and Cloud Scheduler makes on a
	// timer as a sweeper.
	jobDispatcher, jobVerifier, err := jobs.FromConfig(ctx, cfg)
	if err != nil {
		logger.Fatal("failed to set up the job dispatcher", zap.Error(err))
	}
	driverStatsRepo := repository.NewDriverStatsRepository(database)
	jobRunner := service.NewAnalysisJobRunner(service.AnalysisJobRunnerDeps{
		Jobs:       repository.NewJobRepository(database, logger),
		Rollups:    repository.NewRollupRepository(database, logger),
		Stats:      driverStatsRepo,
		Sessions:   telemetryRepo,
		Computer:   summaryComputer,
		Progress:   progressService,
		Dispatcher: jobDispatcher,
		Eraser:     service.NewErasureService(repository.NewErasureRepository(database), authClient, logger),
		Log:        logger,
	})
	deltaService := service.NewDeltaService(telemetryRepo, progressRepo, logger)
	analysisService := service.NewAnalysisService(telemetryRepo, logger)

	telemetryService := service.NewTelemetryService(service.TelemetryServiceDeps{
		Repo:     telemetryRepo,
		Segments: segmentRepo,
		Corners:  cornerRepo,
		Computer: summaryComputer,
		Queue:    jobRunner,
		Vehicles: vehicleService,
		Progress: progressService,
		Log:      logger,
	})

	telemetryHandler := handler.NewTelemetryHandler(handler.TelemetryHandlerDeps{
		Service:  telemetryService,
		Queue:    jobRunner,
		Delta:    deltaService,
		Analysis: analysisService,
		Log:      logger,
	})
	telemetryHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	sharingRepo := repository.NewSharingRepository(database)
	sharingService := service.NewSharingService(sharingRepo, profileRepo)
	handler.NewSharingHandler(sharingService, logger).
		RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)
	handler.NewSharedSessionHandler(service.NewSharedSessionService(service.SharedSessionServiceDeps{
		Sharing:  sharingRepo,
		Briefs:   telemetryRepo,
		Reads:    telemetryService,
		Delta:    deltaService,
		Analysis: analysisService,
	}), sharingService, logger).
		RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	handler.NewSessionLinkHandler(linkService, logger).
		RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	importService := service.NewImportService(service.ImportServiceDeps{
		Tracks:      trackRepo,
		TrackWriter: trackService,
		Sessions:    telemetryRepo,
		Uploader:    telemetryService,
		Log:         logger,
	})
	handler.NewImportHandler(importService, logger).
		RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	progressHandler := handler.NewProgressHandler(progressService, logger)
	progressHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	handler.NewDriverStatsHandler(service.NewDriverStatsService(driverStatsRepo), logger).
		RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	handler.NewProblemReportHandler(
		service.NewProblemReportService(repository.NewProblemReportRepository(database), logger), logger).
		RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

	if jobVerifier != nil {
		handler.NewJobsHandler(jobRunner, jobDispatcher, cfg.JobsRunBudget, logger).
			RegisterRoutes(router, jobs.Middleware(jobVerifier, logger))
	} else {
		logger.Warn("job endpoint disabled: set JOBS_SERVICE_ACCOUNT (production) or JOBS_LOCAL_TOKEN (local); queued jobs will not run")
	}

	// Without these, a client that opens a connection and then sends bytes slowly
	// (or not at all) holds it, and a goroutine, forever.
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		// Long enough for a 20 MiB recording upload over a weak mobile connection.
		ReadTimeout:    3 * time.Minute,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 64 << 10,
	}

	shutdownCh := make(chan os.Signal, 1)
	signal.Notify(shutdownCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatal("server failed", zap.Error(err))
		}
	}()

	sig := <-shutdownCh
	logger.Info("shutdown signal received", zap.String("signal", sig.String()))

	ctxShutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctxShutdown); err != nil {
		logger.Error("server shutdown error", zap.Error(err))
	}
}
