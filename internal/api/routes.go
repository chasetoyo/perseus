package api

import (
	"perseus/internal/api/handlers"
	"perseus/internal/api/middleware"
	"perseus/internal/config"
	"perseus/internal/service"
	"perseus/pkg/logger"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// SetupRouter configures the API routes
func SetupRouter(cfg *config.Config, services *service.ServiceContainer, log *logger.Logger) *gin.Engine {
	// Set Gin mode
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	// Create router with default middleware
	r := gin.New()

	// Add middleware
	r.Use(gin.Logger())
	r.Use(gin.Recovery())
	r.Use(middleware.CORSMiddleware())
	r.Use(middleware.RequestIDMiddleware())
	r.Use(middleware.LoggingMiddleware(log))

	// Initialize handlers with the service container
	// The auth service is already available in the services container
	userHandler := handlers.NewUserHandler(services, services.AuthService, log)
	carHandler := handlers.NewCarHandler(services, log)
	trackHandler := handlers.NewTrackHandler(services, log)

	// Add auth middleware
	r.Use(middleware.AuthMiddleware(services.AuthService, log))

	// API v1 routes
	v1 := r.Group("/api/v1")
	{
		// Health check
		v1.GET("/health", healthCheck)

		// Auth routes
		auth := v1.Group("/auth")
		{
			auth.POST("/register", userHandler.Register)
			auth.POST("/login", userHandler.Login)
		}

		// User routes
		users := v1.Group("/users")
		users.Use(middleware.RequireAuth())
		{
			users.GET("/me", userHandler.GetProfile)
			users.PUT("/me", userHandler.UpdateProfile)
			users.PUT("/me/password", userHandler.ChangePassword)

			// Admin-only routes
			admin := users.Group("")
			admin.Use(middleware.RequireRole("admin"))
			{
				admin.POST("", userHandler.CreateUser)
				admin.GET("/:id", userHandler.GetUserByID)
				admin.PUT("/:id", userHandler.UpdateUser)
				admin.DELETE("/:id", userHandler.DeleteUser)
				admin.GET("/:id/cars", userHandler.GetUserCars)
				admin.GET("/:id/tracks", userHandler.GetUserTracks)
			}
		}

		// Car routes
		cars := v1.Group("/cars")
		cars.Use(middleware.RequireAuth())
		{
			cars.GET("", carHandler.ListCars)
			cars.POST("", carHandler.CreateCar)
			cars.GET("/:id", carHandler.GetCar)
			cars.PUT("/:id", carHandler.UpdateCar)
			cars.DELETE("/:id", carHandler.DeleteCar)
		}

		// Track routes
		tracks := v1.Group("/tracks")
		{
			tracks.GET("", trackHandler.ListTracks)
			tracks.GET("/:id", trackHandler.GetTrack)

			// Protected routes (require authentication)
			authorized := tracks.Group("")
			authorized.Use(middleware.RequireAuth())
			{
				authorized.POST("", trackHandler.CreateTrack)
				// authorized.PUT("/:id", trackHandler.UpdateTrack)
				// authorized.DELETE("/:id", trackHandler.DeleteTrack)

				// Track outlines
				// authorized.POST("/:id/outlines", trackHandler.CreateTrackOutline)
				// authorized.GET("/:id/outlines", trackHandler.GetTrackOutlines)
			}
		}
	}

	// Swagger documentation
	if cfg.Environment != "production" {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	}

	return r
}

// healthCheck handles the health check endpoint
func healthCheck(c *gin.Context) {
	c.JSON(200, gin.H{
		"status": "ok",
	})
}
