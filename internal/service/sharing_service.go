package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"perseus/internal/model"
	"perseus/internal/repository"
)

const (
	// minSearchLength is the shortest username there can be.
	minSearchLength  = 3
	maxSearchLength  = 30
	maxSearchResults = 20
)

// SharingService is who a driver follows, who follows them, and who can open
// their sessions. The caller always comes first and always acts for themselves.
type SharingService interface {
	Search(ctx context.Context, caller uuid.UUID, username string) ([]model.DriverCard, error)
	Driver(ctx context.Context, caller, driver uuid.UUID) (*model.DriverProfile, error)
	DriverPhoto(ctx context.Context, caller, driver uuid.UUID) ([]byte, error)

	// These three return the driver as they stand afterwards.
	Follow(ctx context.Context, caller, driver uuid.UUID) (*model.DriverCard, error)
	Unfollow(ctx context.Context, caller, driver uuid.UUID) (*model.DriverCard, error)
	AcceptFollower(ctx context.Context, caller, follower uuid.UUID) (*model.DriverCard, error)

	RemoveFollower(ctx context.Context, caller, follower uuid.UUID) error
	Followers(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.DriverListResponse, error)
	Requests(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.DriverListResponse, error)
	Following(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.DriverListResponse, error)
	Counts(ctx context.Context, caller uuid.UUID) (*model.SocialCounts, error)

	Block(ctx context.Context, caller, driver uuid.UUID) error
	Unblock(ctx context.Context, caller, driver uuid.UUID) error
	Blocked(ctx context.Context, caller uuid.UUID) ([]model.DriverCard, error)

	SetSessionVisibility(ctx context.Context, caller, session uuid.UUID, visibility string) (*model.Session, error)
	SessionShares(ctx context.Context, caller, session uuid.UUID) ([]model.DriverCard, error)
	ShareSession(ctx context.Context, caller, session, driver uuid.UUID) ([]model.DriverCard, error)
	UnshareSession(ctx context.Context, caller, session, driver uuid.UUID) ([]model.DriverCard, error)
	LeaveSession(ctx context.Context, caller, session uuid.UUID) error
}

type sharingService struct {
	repo     repository.SharingRepository
	profiles repository.ProfileRepository
}

// NewSharingService constructs a SharingService.
func NewSharingService(repo repository.SharingRepository, profiles repository.ProfileRepository) SharingService {
	return &sharingService{repo: repo, profiles: profiles}
}

// requireProfile stops a driver with no username from reaching another, who
// would be asked to trust somebody with no name.
func (s *sharingService) requireProfile(ctx context.Context, caller uuid.UUID) error {
	_, err := s.profiles.GetByUserID(ctx, caller)
	if errors.Is(err, model.ErrNotFound) {
		return fmt.Errorf("create a profile first: %w", model.ErrBadRequest)
	}
	return err
}

func cards(rows []model.DriverRow) []model.DriverCard {
	out := make([]model.DriverCard, len(rows))
	for i, row := range rows {
		out[i] = row.Card()
	}
	return out
}

func (s *sharingService) card(ctx context.Context, caller, driver uuid.UUID) (*model.DriverCard, error) {
	row, err := s.repo.Driver(ctx, caller, driver)
	if err != nil {
		return nil, err
	}
	card := row.Card()
	return &card, nil
}

func (s *sharingService) Search(ctx context.Context, caller uuid.UUID, username string) ([]model.DriverCard, error) {
	username = strings.TrimPrefix(strings.TrimSpace(username), "@")
	// Too short or too long to be anyone's.
	if n := utf8.RuneCountInString(username); n < minSearchLength || n > maxSearchLength {
		return []model.DriverCard{}, nil
	}
	rows, err := s.repo.SearchDrivers(ctx, caller, username, maxSearchResults)
	if err != nil {
		return nil, err
	}
	return cards(rows), nil
}

func (s *sharingService) Driver(ctx context.Context, caller, driver uuid.UUID) (*model.DriverProfile, error) {
	card, err := s.card(ctx, caller, driver)
	if err != nil {
		return nil, err
	}
	out := &model.DriverProfile{DriverCard: *card}
	if card.CanView {
		if out.Stats, err = s.repo.DriverStats(ctx, caller, driver); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *sharingService) DriverPhoto(ctx context.Context, caller, driver uuid.UUID) ([]byte, error) {
	return s.repo.DriverPhoto(ctx, caller, driver)
}

func (s *sharingService) Follow(ctx context.Context, caller, driver uuid.UUID) (*model.DriverCard, error) {
	if err := s.requireProfile(ctx, caller); err != nil {
		return nil, err
	}
	if err := s.repo.Follow(ctx, caller, driver); err != nil {
		return nil, err
	}
	return s.card(ctx, caller, driver)
}

func (s *sharingService) Unfollow(ctx context.Context, caller, driver uuid.UUID) (*model.DriverCard, error) {
	if err := s.repo.Unfollow(ctx, caller, driver); err != nil {
		return nil, err
	}
	return s.card(ctx, caller, driver)
}

func (s *sharingService) AcceptFollower(ctx context.Context, caller, follower uuid.UUID) (*model.DriverCard, error) {
	if err := s.repo.AcceptFollower(ctx, caller, follower); err != nil {
		return nil, err
	}
	return s.card(ctx, caller, follower)
}

func (s *sharingService) RemoveFollower(ctx context.Context, caller, follower uuid.UUID) error {
	return s.repo.RemoveFollower(ctx, caller, follower)
}

func (s *sharingService) Followers(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.DriverListResponse, error) {
	page = page.Clamped()
	rows, total, err := s.repo.Followers(ctx, caller, false, page)
	return driverList(rows, total, page, err)
}

func (s *sharingService) Requests(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.DriverListResponse, error) {
	page = page.Clamped()
	rows, total, err := s.repo.Followers(ctx, caller, true, page)
	return driverList(rows, total, page, err)
}

func (s *sharingService) Following(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.DriverListResponse, error) {
	page = page.Clamped()
	rows, total, err := s.repo.Following(ctx, caller, page)
	return driverList(rows, total, page, err)
}

func driverList(rows []model.DriverRow, total int, page model.PageParams, err error) (*model.DriverListResponse, error) {
	if err != nil {
		return nil, err
	}
	return &model.DriverListResponse{
		Drivers: cards(rows), Limit: page.Limit, Offset: page.Offset, TotalCount: total,
	}, nil
}

func (s *sharingService) Counts(ctx context.Context, caller uuid.UUID) (*model.SocialCounts, error) {
	return s.repo.Counts(ctx, caller)
}

func (s *sharingService) Block(ctx context.Context, caller, driver uuid.UUID) error {
	return s.repo.Block(ctx, caller, driver)
}

func (s *sharingService) Unblock(ctx context.Context, caller, driver uuid.UUID) error {
	return s.repo.Unblock(ctx, caller, driver)
}

func (s *sharingService) Blocked(ctx context.Context, caller uuid.UUID) ([]model.DriverCard, error) {
	rows, err := s.repo.Blocked(ctx, caller)
	if err != nil {
		return nil, err
	}
	out := cards(rows)
	for i := range out {
		// The profile may be public, but not to someone who blocked it.
		out[i].CanView = false
		out[i].PhotoURL = nil
	}
	return out, nil
}

func (s *sharingService) SetSessionVisibility(ctx context.Context, caller, session uuid.UUID, visibility string) (*model.Session, error) {
	return s.repo.SetSessionVisibility(ctx, caller, session, visibility)
}

func (s *sharingService) SessionShares(ctx context.Context, caller, session uuid.UUID) ([]model.DriverCard, error) {
	rows, err := s.repo.SessionShares(ctx, caller, session)
	if err != nil {
		return nil, err
	}
	return cards(rows), nil
}

func (s *sharingService) ShareSession(ctx context.Context, caller, session, driver uuid.UUID) ([]model.DriverCard, error) {
	if err := s.requireProfile(ctx, caller); err != nil {
		return nil, err
	}
	if err := s.repo.ShareSession(ctx, caller, session, driver); err != nil {
		return nil, err
	}
	return s.SessionShares(ctx, caller, session)
}

func (s *sharingService) UnshareSession(ctx context.Context, caller, session, driver uuid.UUID) ([]model.DriverCard, error) {
	if err := s.repo.UnshareSession(ctx, caller, session, driver); err != nil {
		return nil, err
	}
	return s.SessionShares(ctx, caller, session)
}

func (s *sharingService) LeaveSession(ctx context.Context, caller, session uuid.UUID) error {
	return s.repo.LeaveSession(ctx, caller, session)
}
