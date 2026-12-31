package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

type fakeIdentity struct {
	refuse  string
	deleted []string
}

func (f *fakeIdentity) DeleteUser(_ context.Context, uid string) error {
	if uid == f.refuse {
		return errors.New("unavailable")
	}
	f.deleted = append(f.deleted, uid)
	return nil
}

type fakeErasureRepo struct {
	repository.ErasureRepository
	before      time.Time
	users       []repository.DeletedUser
	erasedUsers []uuid.UUID
}

func (f *fakeErasureRepo) DeletedSessions(_ context.Context, before time.Time, _ int) ([]uuid.UUID, error) {
	f.before = before
	return nil, errors.New("unavailable")
}

func (f *fakeErasureRepo) EraseTracksAndVehicles(context.Context, time.Time) (int64, error) {
	return 0, nil
}

func (f *fakeErasureRepo) EraseProblemReports(context.Context, time.Time) (int64, error) {
	return 0, nil
}

func (f *fakeErasureRepo) DeletedUsers(context.Context, time.Time, int) ([]repository.DeletedUser, error) {
	return f.users, nil
}

func (f *fakeErasureRepo) EraseUser(_ context.Context, id uuid.UUID, _ time.Time) error {
	f.erasedUsers = append(f.erasedUsers, id)
	return nil
}

// An account whose sign-in can't be removed keeps its row, which is the only
// record of which sign-in is left. One failure doesn't hold up the rest.
func TestErasure_KeepsAnAccountWhoseSignInRemains(t *testing.T) {
	stuck := repository.DeletedUser{ID: uuid.New(), FirebaseAuthID: "stuck"}
	gone := repository.DeletedUser{ID: uuid.New(), FirebaseAuthID: "gone"}
	repo := &fakeErasureRepo{users: []repository.DeletedUser{stuck, gone}}
	identity := &fakeIdentity{refuse: "stuck"}

	NewErasureService(repo, identity, zap.NewNop()).Run(context.Background())

	assert.Equal(t, []string{"gone"}, identity.deleted)
	assert.Equal(t, []uuid.UUID{gone.ID}, repo.erasedUsers)
	assert.WithinDuration(t, time.Now().Add(-28*24*time.Hour), repo.before, time.Minute)
}

type deletingUserRepo struct {
	repository.UserRepository
	softDeleted bool
}

func (r *deletingUserRepo) GetByID(_ context.Context, id uuid.UUID) (*model.User, error) {
	return &model.User{ID: id, FirebaseAuthID: "uid"}, nil
}

func (r *deletingUserRepo) SoftDelete(context.Context, uuid.UUID) error {
	r.softDeleted = true
	return nil
}

func TestDeleteUser_RemovesTheSignIn(t *testing.T) {
	for _, refuse := range []string{"", "uid"} {
		repo, identity := &deletingUserRepo{}, &fakeIdentity{refuse: refuse}
		err := NewUserService(repo, identity, zap.NewNop()).DeleteUser(context.Background(), uuid.New())
		require.NoError(t, err, "the account is deleted even if the sign-in has to wait")
		assert.True(t, repo.softDeleted)
		assert.Equal(t, refuse == "", len(identity.deleted) == 1)
	}
}
