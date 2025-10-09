package main

import (
	"log"

	"perseus/internal/api"
	"perseus/internal/config"
	"perseus/internal/service"
	"perseus/pkg/logger"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

// @title           Perseus API
// @version         1.0
// @description     Perseus API for track and outline management
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
func main() {
	// Load environment variables
	err := godotenv.Load("../../.env")
	if err != nil {
		log.Fatal("Error loading .env file")
	}

	// Initialize logger
	log := logger.InitLogger()

	// Load configuration
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Set Gin mode
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	// Initialize services
	services, err := service.NewService(cfg, log)
	if err != nil {
		log.Fatalf("Failed to initialize services: %v", err)
	}

	// Setup router
	router := api.SetupRouter(cfg, services, log)

	// Start server
	log.Infof("Starting server on %s", cfg.ServerAddress)
	if err := router.Run(cfg.ServerAddress); err != nil {
		log.Fatalf("Failed to start server: %v", err)
	}
}
