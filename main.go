package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	firebase "firebase.google.com/go/v4"
	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"go.uber.org/zap"

	"track-manager-service/pkg/config"
	"track-manager-service/pkg/handler"
	"track-manager-service/pkg/middleware"
	"track-manager-service/pkg/repository"
	"track-manager-service/pkg/service"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	logger, err := zap.NewProduction()
	if err != nil {
		panic(err)
	}
	defer logger.Sync()

	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	db, err := sqlx.Connect("postgres", cfg.DatabaseURL)
	if err != nil {
		logger.Fatal("failed to connect to database", zap.Error(err))
	}
	defer db.Close()
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(25)
	db.SetConnMaxLifetime(time.Hour)

	ctx := context.Background()
	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: cfg.FirebaseProjectID})
	if err != nil {
		logger.Fatal("failed to create firebase app", zap.Error(err))
	}

	authClient, err := app.Auth(ctx)
	if err != nil {
		logger.Fatal("failed to create firebase auth client", zap.Error(err))
	}

	userRepo := repository.NewUserRepository(db, logger)
	trackRepo := repository.NewTrackRepository(db, logger)

	userService := service.NewUserService(userRepo, logger)
	trackService := service.NewTrackService(trackRepo, logger)

	authenticator := middleware.NewAuthenticator(authClient, logger)
	authMiddleware := authenticator.Middleware()

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(middleware.Logger(logger))

	router.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	router.GET("/version", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"service": cfg.ServiceName,
			"version": cfg.ServiceVersion,
		})
	})

	userHandler := handler.NewUserHandler(userService, logger)
	trackHandler := handler.NewTrackHandler(trackService, logger)

	userHandler.RegisterRoutes(router.Group(""), authMiddleware)
	trackHandler.RegisterRoutes(router.Group(""), authMiddleware)

	srv := &http.Server{
		Addr:    ":" + cfg.Port,
		Handler: router,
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
