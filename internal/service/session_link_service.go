package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"perseus/internal/model"
	"perseus/internal/photo"
	"perseus/internal/repository"
)

// linkTokenBytes is 128 bits, far past guessing.
const linkTokenBytes = 16

// SessionLinkService makes, opens and stops the links to single sessions. The
// caller comes first. Preview and Picture have none: they are public.
type SessionLinkService interface {
	// Save makes the session's link, or updates the picture on the one it has.
	Save(ctx context.Context, caller, session uuid.UUID, picture []byte) (*model.SessionLink, error)
	Get(ctx context.Context, caller, session uuid.UUID) (*model.SessionLink, error)
	Stop(ctx context.Context, caller, session uuid.UUID) error
	Open(ctx context.Context, caller uuid.UUID, token string) (*model.OpenedLink, error)

	Preview(ctx context.Context, token string) (*model.LinkPreview, error)
	Picture(ctx context.Context, token string) ([]byte, error)
	// URL is the full address of a link.
	URL(token string) string
}

type sessionLinkService struct {
	repo     repository.SessionLinkRepository
	profiles repository.ProfileRepository
	base     string
}

// NewSessionLinkService constructs a SessionLinkService. Links start with base;
// while that is empty none can be made.
func NewSessionLinkService(repo repository.SessionLinkRepository, profiles repository.ProfileRepository, base string) SessionLinkService {
	return &sessionLinkService{repo: repo, profiles: profiles, base: base}
}

func (s *sessionLinkService) URL(token string) string { return s.base + "/s/" + token }

func (s *sessionLinkService) link(row *model.SessionLinkRow, err error) (*model.SessionLink, error) {
	if err != nil {
		return nil, err
	}
	return &model.SessionLink{URL: s.URL(row.Token), CreatedAt: row.CreatedAt, OpenedBy: row.OpenedBy}, nil
}

func (s *sessionLinkService) Save(ctx context.Context, caller, session uuid.UUID, picture []byte) (*model.SessionLink, error) {
	if s.base == "" {
		return nil, errors.New("LINK_BASE_URL is not set")
	}
	// Whoever opens it is shown whose session it is.
	if _, err := s.profiles.GetByUserID(ctx, caller); errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("create a profile first: %w", model.ErrBadRequest)
	} else if err != nil {
		return nil, err
	}
	jpeg, err := photo.Normalize(picture)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, linkTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("make link token: %w", err)
	}
	return s.link(s.repo.Save(ctx, caller, session, base64.RawURLEncoding.EncodeToString(raw), jpeg))
}

func (s *sessionLinkService) Get(ctx context.Context, caller, session uuid.UUID) (*model.SessionLink, error) {
	return s.link(s.repo.Get(ctx, caller, session))
}

func (s *sessionLinkService) Stop(ctx context.Context, caller, session uuid.UUID) error {
	return s.repo.Stop(ctx, caller, session)
}

func (s *sessionLinkService) Open(ctx context.Context, caller uuid.UUID, token string) (*model.OpenedLink, error) {
	if !isLinkToken(token) {
		return nil, model.ErrNotFound
	}
	return s.repo.Open(ctx, caller, token)
}

func (s *sessionLinkService) Preview(ctx context.Context, token string) (*model.LinkPreview, error) {
	if !isLinkToken(token) {
		return nil, model.ErrNotFound
	}
	return s.repo.Preview(ctx, token)
}

func (s *sessionLinkService) Picture(ctx context.Context, token string) ([]byte, error) {
	if !isLinkToken(token) {
		return nil, model.ErrNotFound
	}
	return s.repo.Picture(ctx, token)
}

// isLinkToken turns away what can't be a token before it reaches the database.
func isLinkToken(token string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(raw) == linkTokenBytes
}
