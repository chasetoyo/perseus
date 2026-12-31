package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

type fakeUserRepo struct {
	repository.UserRepository
	active, deleted   *model.User
	raceWinner        *model.User // appears when Create or Restore loses a race
	created, restored bool
}

func (f *fakeUserRepo) GetByFirebaseID(context.Context, string) (*model.User, error) {
	if f.active == nil {
		return nil, model.ErrNotFound
	}
	return f.active, nil
}

func (f *fakeUserRepo) GetDeletedByFirebaseID(context.Context, string) (*model.User, error) {
	if f.deleted == nil {
		return nil, model.ErrNotFound
	}
	return f.deleted, nil
}

func (f *fakeUserRepo) Create(context.Context, repository.CreateUserParams) (*model.User, error) {
	if f.raceWinner != nil {
		f.active = f.raceWinner
		return nil, model.ErrConflict
	}
	f.created = true
	return &model.User{}, nil
}

func (f *fakeUserRepo) Restore(context.Context, uuid.UUID) (*model.User, error) {
	if f.raceWinner != nil {
		f.active = f.raceWinner
		return nil, model.ErrNotFound
	}
	f.restored = true
	return f.deleted, nil
}

func TestEnsureUser(t *testing.T) {
	deletedAt := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	gone := &model.User{ID: uuid.New(), Deleted: true, DeletedAt: &deletedAt}
	live := &model.User{ID: uuid.New()}
	after, before := deletedAt.Add(time.Minute), deletedAt.Add(-time.Minute)

	tests := []struct {
		name              string
		repo              fakeUserRepo
		signedInAt        time.Time
		wantErr           error
		created, restored bool
	}{
		{name: "existing account", repo: fakeUserRepo{active: live}, signedInAt: after},
		{name: "first request creates", signedInAt: after, created: true},
		{name: "signed in after deletion restores", repo: fakeUserRepo{deleted: gone}, signedInAt: after, restored: true},
		{name: "older sign-in stays deleted", repo: fakeUserRepo{deleted: gone}, signedInAt: before, wantErr: model.ErrNotFound},
		{name: "lost create race", repo: fakeUserRepo{raceWinner: live}, signedInAt: after},
		{name: "lost restore race", repo: fakeUserRepo{deleted: gone, raceWinner: live}, signedInAt: after},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := tt.repo
			user, err := NewUserService(&repo, nil, zap.NewNop()).EnsureUser(context.Background(), "uid", tt.signedInAt)
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantErr == nil, user != nil)
			assert.Equal(t, tt.created, repo.created, "created")
			assert.Equal(t, tt.restored, repo.restored, "restored")
		})
	}
}
