package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"go.uber.org/zap"

	"perseus/internal/config"
	"perseus/internal/model"
)

// FirebaseAuthService handles Firebase Identity Toolkit API calls.
type FirebaseAuthService interface {
	SignInWithPassword(ctx context.Context, email, password string) (*model.CustomTokenExchangeResponse, error)
	SignInWithCustomToken(ctx context.Context, token string) (*model.CustomTokenExchangeResponse, error)
}

type firebaseAuthService struct {
	apiKey string
	client *http.Client
	log    *zap.Logger
}

// NewFirebaseAuthService creates a new FirebaseAuthService.
func NewFirebaseAuthService(cfg *config.Config, log *zap.Logger) FirebaseAuthService {
	return &firebaseAuthService{
		apiKey: cfg.FirebaseAPIKey,
		client: &http.Client{Timeout: 10 * time.Second},
		log:    log,
	}
}

func (s *firebaseAuthService) SignInWithPassword(ctx context.Context, email, password string) (*model.CustomTokenExchangeResponse, error) {
	if s.apiKey == "" {
		return nil, fmt.Errorf("FIREBASE_API_KEY is required")
	}

	request := model.FirebaseSignInRequest{
		Email:             email,
		Password:          password,
		ReturnSecureToken: true,
	}

	return s.signIn(ctx, "signInWithPassword", request)
}

func (s *firebaseAuthService) SignInWithCustomToken(ctx context.Context, token string) (*model.CustomTokenExchangeResponse, error) {
	if s.apiKey == "" {
		return nil, fmt.Errorf("FIREBASE_API_KEY is required")
	}

	request := model.FirebaseSignInRequest{
		Token:             token,
		ReturnSecureToken: true,
	}

	return s.signIn(ctx, "signInWithCustomToken", request)
}

func (s *firebaseAuthService) signIn(ctx context.Context, endpoint string, request model.FirebaseSignInRequest) (*model.CustomTokenExchangeResponse, error) {
	baseURL := cmp.Or(os.Getenv("GOOGLE_IDENTITY_TOOLKIT_API"), "https://identitytoolkit.googleapis.com")
	url := fmt.Sprintf("%s/v1/accounts:%s?key=%s", baseURL, endpoint, s.apiKey)

	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("marshal firebase request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("create firebase request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("firebase request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("firebase api error: status %d", resp.StatusCode)
	}

	var firebaseResp model.FirebaseSignInResponse
	if err := json.NewDecoder(resp.Body).Decode(&firebaseResp); err != nil {
		return nil, fmt.Errorf("decode firebase response: %w", err)
	}

	s.log.Info("firebase sign in successful",
		zap.String("endpoint", endpoint),
		zap.String("local_id", firebaseResp.LocalID),
		zap.String("email", firebaseResp.Email))

	return &model.CustomTokenExchangeResponse{
		UserID:      firebaseResp.LocalID,
		AccessToken: firebaseResp.IDToken,
		ExpiresIn:   firebaseResp.ExpiresIn,
		TokenType:   "Bearer",
	}, nil
}
