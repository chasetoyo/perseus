package main

import (
	"log"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"

	"perseus/internal/api"
	"perseus/internal/config"
	"perseus/internal/service"
	firebasepkg "perseus/pkg/firebase"
	"perseus/pkg/logger"
)

// @title           Perseus API
// @version         1.0
// @description     Perseus API for RaceLine — track and session management
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Firebase ID token prefixed with "Bearer ".
func main() {
	if err := godotenv.Load("../../.env"); err != nil {
		log.Println("Warning: no .env file found, relying on environment variables")
	}

	log := logger.InitLogger()

	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	services, err := service.NewService(cfg, log)
	if err != nil {
		log.Fatalf("Failed to initialize services: %v", err)
	}

	firebaseClient, err := firebasepkg.NewAuthClient(cfg)
	if err != nil {
		log.Fatalf("Failed to initialize Firebase auth client: %v", err)
	}

	router := api.SetupRouter(cfg, services, firebaseClient, log)

	log.Infof("Starting server on %s", cfg.ServerAddress)
	if err := router.Run(cfg.ServerAddress); err != nil {
		log.Fatalf("Failed to start server: %v", err)
	}
}
