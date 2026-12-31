package repository_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

func TestProblemReports_KeepsOneCopyAndTheNewestTwenty(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	repo := repository.NewProblemReportRepository(db)
	userID, otherID := newUser(t, db), newUser(t, db)
	count := func(id uuid.UUID) (n int) {
		require.NoError(t, db.Get(&n, `SELECT count(*) FROM problem_reports WHERE user_id = $1`, id))
		return n
	}
	report := func() model.ProblemReportInput {
		return model.ProblemReportInput{ID: uuid.New(), Message: "No GPS", Log: "line"}
	}

	first := report()
	require.NoError(t, repo.Create(ctx, userID, first))
	require.NoError(t, repo.Create(ctx, userID, first))
	assert.Equal(t, 1, count(userID), "a retry is not a second report")

	require.NoError(t, repo.Create(ctx, otherID, report()))
	for range 20 {
		require.NoError(t, repo.Create(ctx, userID, report()))
	}
	assert.Equal(t, 20, count(userID))
	assert.Equal(t, 1, count(otherID), "another driver's reports are left alone")
	var kept bool
	require.NoError(t, db.Get(&kept, `SELECT EXISTS (SELECT 1 FROM problem_reports WHERE id = $1)`, first.ID))
	assert.False(t, kept, "the oldest goes first")

	_, err := db.Exec(`UPDATE problem_reports SET created_at = now() - interval '91 days' WHERE user_id = $1`, otherID)
	require.NoError(t, err)
	require.NoError(t, repo.Create(ctx, userID, report()))
	assert.Equal(t, 0, count(otherID), "nothing is kept past 90 days")

	require.NoError(t, repository.NewUserRepository(db, zap.NewNop()).SoftDelete(ctx, userID))
	assert.Equal(t, 0, count(userID), "reports go with the account")
}
