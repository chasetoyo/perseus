package service

import (
	"context"
	"time"

	"firebase.google.com/go/v4/auth"
	"go.uber.org/zap"

	"perseus/internal/repository"
)

const (
	// ErasureDelay is how long something stays recoverable after a driver
	// deletes it. The privacy policy promises it is gone within 30 days; the two
	// spare days are for a sweeper that was down or had a lot to get through.
	ErasureDelay = 28 * 24 * time.Hour

	// problemReportRetention matches the limit applied when a report comes in.
	problemReportRetention = 90 * 24 * time.Hour

	// One run is small because queued analysis waits behind it.
	erasureBatch   = 50
	erasureTimeout = time.Minute
)

// IdentityProvider is where drivers' sign-ins live. *auth.Client satisfies it.
type IdentityProvider interface {
	DeleteUser(ctx context.Context, uid string) error
}

// deleteIdentity removes a sign-in, and is happy to find it already gone.
func deleteIdentity(ctx context.Context, provider IdentityProvider, uid string) error {
	if err := provider.DeleteUser(ctx, uid); err != nil && !auth.IsUserNotFound(err) {
		return err
	}
	return nil
}

// ErasureService is the second stage of deleting: it removes for good what was
// marked as deleted more than ErasureDelay ago.
type ErasureService struct {
	repo     repository.ErasureRepository
	identity IdentityProvider
	log      *zap.Logger
}

// NewErasureService constructs an ErasureService.
func NewErasureService(repo repository.ErasureRepository, identity IdentityProvider, log *zap.Logger) *ErasureService {
	return &ErasureService{repo: repo, identity: identity, log: log}
}

// Run erases one batch. A failure is logged and left for the next run, and
// never stops the other kinds of data from being erased.
func (s *ErasureService) Run(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, erasureTimeout)
	defer cancel()
	before := time.Now().Add(-ErasureDelay)

	var sessions, users int
	ids, err := s.repo.DeletedSessions(ctx, before, erasureBatch)
	s.check("list sessions", err)
	for _, id := range ids {
		if err := s.repo.EraseSession(ctx, id, before); err != nil {
			s.check("session", err)
			break
		}
		sessions++
	}

	others, err := s.repo.EraseTracksAndVehicles(ctx, before)
	s.check("tracks and vehicles", err)
	reports, err := s.repo.EraseProblemReports(ctx, time.Now().Add(-problemReportRetention))
	s.check("problem reports", err)

	due, err := s.repo.DeletedUsers(ctx, before, erasureBatch)
	s.check("list users", err)
	for _, user := range due {
		// First, because the row holds the only record of which sign-in it is.
		if err := deleteIdentity(ctx, s.identity, user.FirebaseAuthID); err != nil {
			s.check("sign-in", err)
			continue
		}
		if err := s.repo.EraseUser(ctx, user.ID, before); err != nil {
			s.check("user", err)
			continue
		}
		users++
	}

	if sessions+users > 0 || others+reports > 0 {
		s.log.Info("erased deleted data", zap.Int("sessions", sessions), zap.Int("users", users),
			zap.Int64("tracks_and_vehicles", others), zap.Int64("problem_reports", reports))
	}
}

func (s *ErasureService) check(what string, err error) {
	if err != nil {
		s.log.Error("could not erase deleted data", zap.String("what", what), zap.Error(err))
	}
}
