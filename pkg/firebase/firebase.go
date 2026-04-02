package firebase

import (
	"context"
	"fmt"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/auth"
	"google.golang.org/api/option"

	"perseus/internal/config"
)

// NewAuthClient initializes a Firebase Auth client using a service account file.
func NewAuthClient(cfg *config.Config) (*auth.Client, error) {
	if cfg.Firebase.ServiceAccountPath == "" {
		return nil, fmt.Errorf("firebase.NewAuthClient: FIREBASE_SERVICE_ACCOUNT path not configured")
	}

	opt := option.WithCredentialsFile(cfg.Firebase.ServiceAccountPath)
	app, err := firebase.NewApp(context.Background(), nil, opt)
	if err != nil {
		return nil, fmt.Errorf("firebase.NewAuthClient: initialize app: %w", err)
	}

	client, err := app.Auth(context.Background())
	if err != nil {
		return nil, fmt.Errorf("firebase.NewAuthClient: get auth client: %w", err)
	}

	return client, nil
}
