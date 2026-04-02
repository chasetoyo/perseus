package api

import (
	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	"perseus/internal/api/handlers"
	"perseus/internal/api/middleware"
	"perseus/internal/config"
	"perseus/internal/service"
	"perseus/pkg/logger"
)

// SetupRouter configures the API routes
func SetupRouter(cfg *config.Config, services *service.ServiceContainer, firebaseClient *firebaseauth.Client, log *logger.Logger) *gin.Engine {
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	r := gin.New()

	r.Use(gin.Logger())
	r.Use(gin.Recovery())
	r.Use(middleware.CORSMiddleware())
	r.Use(middleware.RequestIDMiddleware())
	r.Use(middleware.LoggingMiddleware(log))
	r.Use(middleware.AuthMiddleware(firebaseClient, services.UserService, log))

	userHandler := handlers.NewUserHandler(services, log)
	carHandler := handlers.NewCarHandler(services, log)
	trackHandler := handlers.NewTrackHandler(services, log)

	v1 := r.Group("/api/v1")
	{
		v1.GET("/health", healthCheck)

		// User routes
		users := v1.Group("/users")
		users.Use(middleware.RequireAuth())
		{
			users.GET("/me", userHandler.GetProfile)
			users.PUT("/me", userHandler.UpdateProfile)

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

			authorized := tracks.Group("")
			authorized.Use(middleware.RequireAuth())
			{
				authorized.POST("", trackHandler.CreateTrack)
			}
		}
	}

	if cfg.Environment != "production" {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	}

	return r
}

func healthCheck(c *gin.Context) {
	c.JSON(200, gin.H{"status": "ok"})
}
