package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	firebase "firebase.google.com/go/v4"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"google.golang.org/api/option"

	"perseus/internal/config"
	"perseus/internal/db"
	"perseus/internal/jobs"
	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
	"perseus/internal/session"
)

func main() {
	logger, err := zap.NewProduction()
	if err != nil {
		panic(err)
	}
	defer logger.Sync() //nolint:errcheck

	cfg, err := config.Load()
	if err != nil {
		logger.Fatal("failed to load config", zap.Error(err))
	}

	// DB
	logger.Info("connecting to database", zap.String("dsn", cfg.DatabaseURL))
	database := db.New(*cfg, logger)
	defer database.Close()

	logger.Info("database connected")

	// Firebase (needed to resolve Firebase UID → internal user)
	ctx := context.Background()
	opt := option.WithCredentialsFile(cfg.FirebaseServiceAccount)
	app, err := firebase.NewApp(ctx, nil, opt)
	if err != nil {
		logger.Fatal("failed to create firebase app", zap.Error(err))
	}
	_, err = app.Auth(ctx)
	if err != nil {
		logger.Fatal("failed to create firebase auth client", zap.Error(err))
	}

	logger.Info("firebase initialized")

	// Redis
	redisOpts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		logger.Fatal("invalid REDIS_URL", zap.Error(err))
	}
	redisClient := redis.NewClient(redisOpts)
	defer redisClient.Close() //nolint:errcheck

	logger.Info("redis initialized")

	// Repositories & services
	userRepo := repository.NewUserRepository(database, logger)
	trackRepo := repository.NewTrackRepository(database, logger)
	telemetryRepo := repository.NewTelemetryRepository(database, logger)
	vehicleSvc := service.NewVehicleService(repository.NewVehicleRepository(database, logger), logger)
	segmentRepo := repository.NewSegmentRepository(database, logger)
	cornerRepo := repository.NewCornerRepository(database, logger)
	progressRepo := repository.NewProgressRepository(database, logger)
	progressSvc := service.NewProgressService(progressRepo, vehicleSvc, logger)
	summaryComputer := service.NewSummaryComputer(
		telemetryRepo, segmentRepo, cornerRepo, progressSvc, logger)
	// The worker only enqueues: a session that closes over MQTT queues its
	// summary and rings the same doorbell the API does. The API runs the jobs,
	// when that call arrives at POST /internal/jobs/run.
	jobDispatcher, _, err := jobs.FromConfig(ctx, cfg)
	if err != nil {
		logger.Fatal("failed to set up the job dispatcher", zap.Error(err))
	}
	jobRunner := service.NewAnalysisJobRunner(service.AnalysisJobRunnerDeps{
		Jobs:       repository.NewJobRepository(database, logger),
		Rollups:    repository.NewRollupRepository(database, logger),
		Stats:      repository.NewDriverStatsRepository(database),
		Sessions:   telemetryRepo,
		Computer:   summaryComputer,
		Progress:   progressSvc,
		Dispatcher: jobDispatcher,
		Log:        logger,
	})
	telemetrySvc := service.NewTelemetryService(service.TelemetryServiceDeps{
		Repo:     telemetryRepo,
		Segments: segmentRepo,
		Corners:  cornerRepo,
		Computer: summaryComputer,
		Queue:    jobRunner,
		Vehicles: vehicleSvc,
		Progress: progressSvc,
		Log:      logger,
	})
	sessionMgr := session.NewSessionManager(telemetryRepo, trackRepo, redisClient, jobRunner, vehicleSvc, logger)

	// Start background sweeper
	sessionMgr.RunSweeper(ctx)

	logger.Info("session manager started")

	// MQTT subscriber
	clientID := fmt.Sprintf("perseus-worker-%d", os.Getpid())
	mqttOpts := mqtt.NewClientOptions().
		AddBroker(cfg.MQTTBrokerURL).
		SetClientID(clientID).
		SetUsername(cfg.MQTTUsername).
		SetPassword(cfg.MQTTPassword).
		SetAutoReconnect(true).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			logger.Warn("MQTT connection lost", zap.Error(err))
		}).
		SetOnConnectHandler(func(c mqtt.Client) {
			logger.Info("MQTT connected", zap.String("broker", cfg.MQTTBrokerURL))
			subscribeTopics(c, cfg.MQTTTopicPrefix, userRepo, telemetrySvc, sessionMgr, logger)
		})

	client := mqtt.NewClient(mqttOpts)
	if token := client.Connect(); token.Wait() && token.Error() != nil {
		logger.Fatal("failed to connect to MQTT broker", zap.Error(token.Error()))
	}

	logger.Info("telemetry-worker started")
	<-ctx.Done()
	logger.Info("shutting down telemetry-worker")
	client.Disconnect(250)
	sessionMgr.StopSweeper()
	logger.Info("telemetry-worker stopped")
}

func subscribeTopics(
	c mqtt.Client,
	prefix string,
	userRepo repository.UserRepository,
	telemetrySvc service.TelemetryService,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) {
	topics := map[string]mqtt.MessageHandler{
		prefix + "/+/telemetry":     makeTelemetryHandler(userRepo, telemetrySvc, sessionMgr, log),
		prefix + "/+/session_start": makeSessionStartHandler(userRepo, sessionMgr, log),
		prefix + "/+/session_stop":  makeSessionStopHandler(userRepo, sessionMgr, log),
	}
	for topic, h := range topics {
		if token := c.Subscribe(topic, 1, h); token.Wait() && token.Error() != nil {
			log.Error("failed to subscribe", zap.String("topic", topic), zap.Error(token.Error()))
		} else {
			log.Info("subscribed", zap.String("topic", topic))
		}
	}
}

// extractFirebaseUID parses the Firebase UID from topic: {prefix}/{uid}/{type}
func extractFirebaseUID(topic string) (string, error) {
	parts := strings.Split(topic, "/")
	if len(parts) != 3 {
		return "", fmt.Errorf("unexpected topic format: %s", topic)
	}
	return parts[1], nil
}

// resolveUserUUID resolves a Firebase UID to the internal DB user UUID string.
func resolveUserUUID(ctx context.Context, firebaseUID string, userRepo repository.UserRepository) (string, error) {
	user, err := userRepo.GetByFirebaseID(ctx, firebaseUID)
	if err != nil {
		return "", fmt.Errorf("resolve user uuid for firebase uid %s: %w", firebaseUID, err)
	}
	return user.ID.String(), nil
}

func makeTelemetryHandler(
	userRepo repository.UserRepository,
	telemetrySvc service.TelemetryService,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		ctx := context.Background()

		firebaseUID, err := extractFirebaseUID(msg.Topic())
		if err != nil {
			log.Warn("bad telemetry topic", zap.Error(err))
			return
		}

		var sample model.IngestSampleInput
		if err := json.Unmarshal(msg.Payload(), &sample); err != nil {
			log.Warn("bad telemetry payload", zap.String("topic", msg.Topic()), zap.Error(err))
			return
		}

		userUUID, err := resolveUserUUID(ctx, firebaseUID, userRepo)
		if err != nil {
			log.Warn("user not found for telemetry", zap.String("firebase_uid", firebaseUID), zap.Error(err))
			return
		}

		sess, err := sessionMgr.GetOrCreateSession(ctx, userUUID, sample)
		if err != nil {
			log.Error("session manager error", zap.Error(err))
			return
		}
		if sess == nil {
			return // waking conditions not met
		}

		if err := telemetrySvc.IngestSamples(ctx, sess.ID, []model.IngestSampleInput{sample}); err != nil {
			log.Error("ingest sample failed", zap.String("session_id", sess.ID.String()), zap.Error(err))
		}
	}
}

type sessionStartPayload struct {
	TrackConfigID *string `json:"track_config_id"`
}

func makeSessionStartHandler(
	userRepo repository.UserRepository,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		ctx := context.Background()

		firebaseUID, err := extractFirebaseUID(msg.Topic())
		if err != nil {
			log.Warn("bad session_start topic", zap.Error(err))
			return
		}

		var payload sessionStartPayload
		_ = json.Unmarshal(msg.Payload(), &payload)

		userUUID, err := resolveUserUUID(ctx, firebaseUID, userRepo)
		if err != nil {
			log.Warn("user not found for session_start", zap.String("firebase_uid", firebaseUID), zap.Error(err))
			return
		}

		var trackConfigID uuid.UUID
		if payload.TrackConfigID != nil {
			parsed, parseErr := uuid.Parse(*payload.TrackConfigID)
			if parseErr != nil {
				log.Warn("invalid track_config_id in session_start", zap.Error(parseErr))
				return
			}
			trackConfigID = parsed
		}

		if _, err := sessionMgr.ActivateSession(ctx, userUUID, trackConfigID); err != nil {
			log.Error("activate session failed", zap.String("user_uuid", userUUID), zap.Error(err))
		}
	}
}

func makeSessionStopHandler(
	userRepo repository.UserRepository,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		ctx := context.Background()

		firebaseUID, err := extractFirebaseUID(msg.Topic())
		if err != nil {
			log.Warn("bad session_stop topic", zap.Error(err))
			return
		}

		userUUID, err := resolveUserUUID(ctx, firebaseUID, userRepo)
		if err != nil {
			log.Warn("user not found for session_stop", zap.String("firebase_uid", firebaseUID), zap.Error(err))
			return
		}

		if err := sessionMgr.CloseSession(ctx, userUUID); err != nil {
			log.Error("close session failed", zap.String("user_uuid", userUUID), zap.Error(err))
		}
	}
}
