# User/Profile Split, Admin Middleware & Soft-Delete Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Split the User model into an identity record (firebase↔UUID) and a Profile, add admin-claim middleware guarding user creation, add soft-delete to users/sessions/tracks with cascade, and wire a full profile CRUD layer.

**Architecture:** Option A from the design — separate handler/service/repo per domain, following existing codebase patterns. `users` table becomes a pure identity mapping. `profiles` is a new domain with its own stack. Admin middleware chains after the existing Firebase auth middleware.

**Tech Stack:** Go, Gin, sqlx/pgx v5, Firebase Admin SDK, PostgreSQL, zap, testify

**Spec:** `docs/superpowers/specs/2026-04-06-user-profile-admin-design.md`

---

## File Map

| Action | Path | Responsibility |
|--------|------|----------------|
| Create | `internal/db/migrations/20260406000001_user_profile_split.sql` | Restructure users, create profiles, migrate data |
| Create | `internal/db/migrations/20260406000002_softdelete_sessions_tracks.sql` | Add deleted cols to sessions, tracks, track_configs |
| Modify | `internal/model/model.go` | Simplify User, add Profile, new errors, new DTOs |
| Modify | `internal/middleware/auth.go` | Also store `*auth.Token` in context |
| Create | `internal/middleware/admin.go` | RequireAdmin middleware |
| Modify | `internal/repository/user_repository.go` | Add SoftDelete, filter deleted in GetByFirebaseID |
| Modify | `internal/service/user_service.go` | Simplify CreateUser signature, add DeleteUser |
| Modify | `internal/handler/user_handler.go` | Apply admin MW on create, add deleteUser |
| Modify | `internal/repository/track_repository.go` | Add deleted cols to const, filter in List/GetWithConfigs |
| Modify | `internal/repository/telemetry_repository.go` | Add deleted cols to const, filter in session queries |
| Create | `internal/repository/profile_repository.go` | ProfileRepository interface + sqlx impl |
| Create | `internal/service/profile_service.go` | ProfileService interface + impl |
| Create | `internal/handler/profile_handler.go` | Profile HTTP handlers |
| Modify | `cmd/api/main.go` | Wire profile handler, pass admin MW |
| Modify | `test/auth_test.go` | Update helpers + existing user tests |
| Create | `test/admin_middleware_test.go` | Admin claim tests |
| Create | `test/user_delete_test.go` | Delete + cascade tests |
| Create | `test/profile_test.go` | Profile CRUD tests |

---

## Task 1: Write database migration — user/profile split

**Files:**
- Create: `internal/db/migrations/20260406000001_user_profile_split.sql`

- [ ] **Step 1: Write the migration**

```sql
-- migrate:up

-- 1. Create profiles table
CREATE TABLE profiles (
    id               UUID        PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id          UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    first_name       TEXT        NOT NULL DEFAULT '',
    last_name        TEXT        NOT NULL DEFAULT '',
    username         TEXT        NOT NULL,
    birthday         DATE,
    gender           VARCHAR(10),
    height_cm        NUMERIC(5,2),
    weight_kg        NUMERIC(5,2),
    profile_photo_url TEXT,
    created_at       TIMESTAMPTZ DEFAULT NOW(),
    updated_at       TIMESTAMPTZ DEFAULT NOW(),
    UNIQUE(user_id),
    UNIQUE(username)
);

CREATE INDEX idx_profiles_user_id ON profiles(user_id);

-- 2. Migrate existing user data into profiles
INSERT INTO profiles (user_id, first_name, last_name, username, birthday, gender, height_cm, weight_kg)
SELECT
    id,
    first_name,
    last_name,
    'user_' || SUBSTRING(id::TEXT, 1, 8),
    birthday,
    gender,
    height_cm,
    weight_kg
FROM users;

-- 3. Drop profile columns from users
ALTER TABLE users DROP COLUMN IF EXISTS first_name;
ALTER TABLE users DROP COLUMN IF EXISTS last_name;
ALTER TABLE users DROP COLUMN IF EXISTS birthday;
ALTER TABLE users DROP COLUMN IF EXISTS gender;
ALTER TABLE users DROP COLUMN IF EXISTS height_cm;
ALTER TABLE users DROP COLUMN IF EXISTS weight_kg;

-- 4. Add soft-delete to users
ALTER TABLE users ADD COLUMN deleted    BOOLEAN     NOT NULL DEFAULT FALSE;
ALTER TABLE users ADD COLUMN deleted_at TIMESTAMPTZ;

-- migrate:down

-- Restore profile columns on users
ALTER TABLE users ADD COLUMN first_name TEXT        NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN last_name  TEXT        NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN birthday   DATE;
ALTER TABLE users ADD COLUMN gender     VARCHAR(10);
ALTER TABLE users ADD COLUMN height_cm  NUMERIC(5,2);
ALTER TABLE users ADD COLUMN weight_kg  NUMERIC(5,2);

UPDATE users u
SET first_name = p.first_name,
    last_name  = p.last_name,
    birthday   = p.birthday,
    gender     = p.gender,
    height_cm  = p.height_cm,
    weight_kg  = p.weight_kg
FROM profiles p
WHERE p.user_id = u.id;

DROP TABLE IF EXISTS profiles;

ALTER TABLE users DROP COLUMN IF EXISTS deleted;
ALTER TABLE users DROP COLUMN IF EXISTS deleted_at;
```

- [ ] **Step 2: Write the soft-delete migration for sessions and tracks**

Create `internal/db/migrations/20260406000002_softdelete_sessions_tracks.sql`:

```sql
-- migrate:up

ALTER TABLE sessions ADD COLUMN deleted    BOOLEAN     NOT NULL DEFAULT FALSE;
ALTER TABLE sessions ADD COLUMN deleted_at TIMESTAMPTZ;

ALTER TABLE tracks ADD COLUMN deleted    BOOLEAN     NOT NULL DEFAULT FALSE;
ALTER TABLE tracks ADD COLUMN deleted_at TIMESTAMPTZ;

-- track_configs already has 'deleted'; add deleted_at for 90-day cleanup consistency
ALTER TABLE track_configs ADD COLUMN deleted_at TIMESTAMPTZ;

-- migrate:down

ALTER TABLE sessions    DROP COLUMN IF EXISTS deleted;
ALTER TABLE sessions    DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE tracks      DROP COLUMN IF EXISTS deleted;
ALTER TABLE tracks      DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE track_configs DROP COLUMN IF EXISTS deleted_at;
```

- [ ] **Step 3: Run migrations**

```bash
make migrate-up
```

Expected: both migrations apply cleanly. `make migrate-up` runs dbmate and exits 0.

- [ ] **Step 4: Commit**

```bash
git add internal/db/migrations/
git commit -m "feat(db): add profiles table, user soft-delete, session/track soft-delete cols"
```

---

## Task 2: Update model.go

**Files:**
- Modify: `internal/model/model.go`

- [ ] **Step 1: Replace the User struct and its input types**

Find and replace the entire `User` struct block (lines 81–103):

```go
// User represents the users table — a pure Firebase ↔ internal UUID identity mapping.
type User struct {
	ID             uuid.UUID  `db:"id"               json:"id"`
	FirebaseAuthID string     `db:"firebase_auth_id" json:"firebase_auth_id"`
	Deleted        bool       `db:"deleted"          json:"deleted"`
	DeletedAt      *time.Time `db:"deleted_at"       json:"deleted_at,omitempty"`
	CreatedAt      time.Time  `db:"created_at"       json:"created_at"`
	UpdatedAt      time.Time  `db:"updated_at"       json:"updated_at"`
}

// CreateUserInput is the payload sent by the GCF on user creation.
type CreateUserInput struct {
	FirebaseAuthID string `json:"firebase_auth_id" binding:"required"`
}
```

- [ ] **Step 2: Add Profile types after CreateUserInput**

```go
// Profile represents the profiles table — user-supplied personal data.
type Profile struct {
	ID              uuid.UUID  `db:"id"                json:"id"`
	UserID          uuid.UUID  `db:"user_id"           json:"user_id"`
	FirstName       string     `db:"first_name"        json:"first_name"`
	LastName        string     `db:"last_name"         json:"last_name"`
	Username        string     `db:"username"          json:"username"`
	Birthday        *time.Time `db:"birthday"          json:"birthday,omitempty"`
	Gender          *string    `db:"gender"            json:"gender,omitempty"`
	HeightCM        *float64   `db:"height_cm"         json:"height_cm,omitempty"`
	WeightKG        *float64   `db:"weight_kg"         json:"weight_kg,omitempty"`
	ProfilePhotoURL *string    `db:"profile_photo_url" json:"profile_photo_url,omitempty"`
	CreatedAt       time.Time  `db:"created_at"        json:"created_at"`
	UpdatedAt       time.Time  `db:"updated_at"        json:"updated_at"`
}

// CreateProfileInput is the payload to create a user profile.
type CreateProfileInput struct {
	FirstName string   `json:"first_name" binding:"required"`
	LastName  string   `json:"last_name"  binding:"required"`
	Username  string   `json:"username"   binding:"required,min=3,max=30"`
	Birthday  *string  `json:"birthday"`
	Gender    *string  `json:"gender"`
	HeightCM  *float64 `json:"height_cm"`
	WeightKG  *float64 `json:"weight_kg"`
}

// UpdateProfileInput is a partial-update payload for a profile (photo excluded).
type UpdateProfileInput struct {
	FirstName *string  `json:"first_name"`
	LastName  *string  `json:"last_name"`
	Username  *string  `json:"username"`
	Birthday  *string  `json:"birthday"`
	Gender    *string  `json:"gender"`
	HeightCM  *float64 `json:"height_cm"`
	WeightKG  *float64 `json:"weight_kg"`
}

// UpdateProfilePhotoInput carries the new profile photo URL.
type UpdateProfilePhotoInput struct {
	ProfilePhotoURL string `json:"profile_photo_url" binding:"required,url"`
}
```

- [ ] **Step 3: Add new domain errors to the var block**

Find the existing errors block and add two new errors:

```go
var (
	ErrNotFound       = errors.New("resource not found")
	ErrConflict       = errors.New("resource conflict")
	ErrBadRequest     = errors.New("invalid request")
	ErrNotImplemented = errors.New("not implemented")
	ErrForbidden      = errors.New("forbidden")
	ErrDeleted        = errors.New("resource deleted")
)
```

- [ ] **Step 4: Add deleted fields to Track struct**

In the `Track` struct, add after `UpdatedAt`:

```go
Deleted   bool       `db:"deleted"    json:"deleted"`
DeletedAt *time.Time `db:"deleted_at" json:"deleted_at,omitempty"`
```

- [ ] **Step 5: Add deleted fields to Session struct**

In the `Session` struct, add after `UpdatedAt`:

```go
Deleted   bool       `db:"deleted"    json:"deleted"`
DeletedAt *time.Time `db:"deleted_at" json:"deleted_at,omitempty"`
```

- [ ] **Step 6: Confirm compilation**

```bash
make build
```

Expected: compilation errors on `user_service.go` and `user_handler.go` (they reference removed fields). These are fixed in subsequent tasks. Note the errors — do not fix them yet.

- [ ] **Step 7: Commit**

```bash
git add internal/model/model.go
git commit -m "feat(model): simplify User, add Profile types, ErrForbidden/ErrDeleted"
```

---

## Task 3: Update auth middleware to store token in context

**Files:**
- Modify: `internal/middleware/auth.go`

The `RequireAdmin` middleware (Task 4) needs the raw `*auth.Token` to read custom claims. Currently `Middleware()` only stores the UID string.

- [ ] **Step 1: Add the token context key and update Middleware()**

In `auth.go`, add `firebaseTokenKey` to the const block:

```go
const (
	authorizationHeader = "Authorization"
	bearerPrefix        = "Bearer "
	firebaseUIDKey      = contextKey("firebase_uid")
	firebaseTokenKey    = contextKey("firebase_token")
	requestIDKey        = contextKey("request_id")
	requestIDHeader     = "X-Request-ID"
)
```

In `Middleware()`, replace the two lines that store uid in context with:

```go
uid := token.UID
ctx := context.WithValue(c.Request.Context(), firebaseUIDKey, uid)
ctx = context.WithValue(ctx, firebaseTokenKey, token)
c.Request = c.Request.WithContext(ctx)
c.Set(string(firebaseUIDKey), uid)
c.Set(string(firebaseTokenKey), token)
```

- [ ] **Step 2: Add FirebaseTokenFromContext helper**

After `FirebaseUIDFromContext`:

```go
// FirebaseTokenFromContext retrieves the verified Firebase token from context.
func FirebaseTokenFromContext(ctx context.Context) (*auth.Token, bool) {
	val := ctx.Value(firebaseTokenKey)
	if t, ok := val.(*auth.Token); ok && t != nil {
		return t, true
	}
	return nil, false
}
```

- [ ] **Step 3: Verify it compiles**

```bash
make build 2>&1 | grep -v "user_service\|user_handler"
```

Expected: only the known errors from model.go changes. No new errors in auth.go.

- [ ] **Step 4: Commit**

```bash
git add internal/middleware/auth.go
git commit -m "feat(middleware): store full auth.Token in context for claim inspection"
```

---

## Task 4: Add admin middleware

**Files:**
- Create: `internal/middleware/admin.go`

- [ ] **Step 1: Implement RequireAdmin**

Create `internal/middleware/admin.go`:

```go
package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// RequireAdmin aborts with 403 if the verified Firebase token does not carry admin:true.
// Must be chained after the auth Middleware.
func RequireAdmin(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := FirebaseTokenFromContext(c.Request.Context())
		if !ok {
			log.Warn("require_admin: no token in context")
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}

		isAdmin, _ := token.Claims["admin"].(bool)
		if !isAdmin {
			log.Warn("require_admin: caller lacks admin claim",
				zap.String("uid", token.UID))
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}

		c.Next()
	}
}
```

- [ ] **Step 3: Confirm it compiles**

```bash
make build 2>&1 | grep -v "user_service\|user_handler"
```

Expected: no new errors in middleware package.

- [ ] **Step 4: Commit**

```bash
git add internal/middleware/admin.go
git commit -m "feat(middleware): add RequireAdmin middleware checking admin:true claim"
```

---

## Task 5: Update user repository

**Files:**
- Modify: `internal/repository/user_repository.go`

Changes: filter deleted users in `GetByFirebaseID`, add `SoftDelete` with cascade.

- [ ] **Step 1: Update the UserRepository interface**

Replace the interface:

```go
// UserRepository describes persistence operations for users.
type UserRepository interface {
	Create(ctx context.Context, params CreateUserParams) (*model.User, error)
	GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error)
	GetByID(ctx context.Context, id uuid.UUID) (*model.User, error)
	SoftDelete(ctx context.Context, id uuid.UUID) error
}
```

- [ ] **Step 2: Update CreateUserParams**

Replace `CreateUserParams`:

```go
// CreateUserParams captures inputs to create a user identity record.
type CreateUserParams struct {
	FirebaseAuthID string
}
```

- [ ] **Step 3: Update the Create query**

Replace `func (r *userRepository) Create`:

```go
func (r *userRepository) Create(ctx context.Context, params CreateUserParams) (*model.User, error) {
	const query = `
		INSERT INTO users (firebase_auth_id)
		VALUES ($1)
		RETURNING id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
	`

	var user model.User
	if err := r.db.QueryRowxContext(ctx, query, params.FirebaseAuthID).StructScan(&user); err != nil {
		if pqErr, ok := err.(*pq.Error); ok && pqErr.Code == "23505" {
			r.log.Warn("conflict creating user", zap.String("firebase_auth_id", params.FirebaseAuthID))
			return nil, model.ErrConflict
		}
		r.log.Error("failed to create user", zap.String("firebase_auth_id", params.FirebaseAuthID), zap.Error(err))
		return nil, err
	}

	r.log.Debug("user created", zap.String("firebase_auth_id", params.FirebaseAuthID), zap.String("user_id", user.ID.String()))
	return &user, nil
}
```

- [ ] **Step 4: Update GetByFirebaseID to filter deleted users**

Replace the `GetByFirebaseID` method:

```go
func (r *userRepository) GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
		FROM users
		WHERE firebase_auth_id = $1 AND deleted = false
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, firebaseID); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve user by firebase id", zap.String("firebase_id", firebaseID), zap.Error(err))
		return nil, err
	}

	return &user, nil
}
```

- [ ] **Step 5: Add GetByID method**

```go
func (r *userRepository) GetByID(ctx context.Context, id uuid.UUID) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
		FROM users
		WHERE id = $1 AND deleted = false
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, id); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve user by id", zap.String("user_id", id.String()), zap.Error(err))
		return nil, err
	}

	return &user, nil
}
```

- [ ] **Step 6: Add SoftDelete with cascade transaction**

Add the `uuid` import if not present. Add the `time` import. Then add:

```go
func (r *userRepository) SoftDelete(ctx context.Context, id uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	now := time.Now()

	res, err := tx.ExecContext(ctx,
		`UPDATE users SET deleted = true, deleted_at = $1, updated_at = $1 WHERE id = $2 AND deleted = false`,
		now, id,
	)
	if err != nil {
		return fmt.Errorf("soft delete user: %w", err)
	}
	if rows, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("rows affected: %w", err)
	} else if rows == 0 {
		return model.ErrNotFound
	}

	if _, err = tx.ExecContext(ctx,
		`UPDATE sessions SET deleted = true, deleted_at = $1, updated_at = $1 WHERE user_id = $2 AND deleted = false`,
		now, id,
	); err != nil {
		return fmt.Errorf("cascade sessions: %w", err)
	}

	if _, err = tx.ExecContext(ctx,
		`UPDATE tracks SET deleted = true, deleted_at = $1, updated_at = $1 WHERE user_id = $2 AND deleted = false`,
		now, id,
	); err != nil {
		return fmt.Errorf("cascade tracks: %w", err)
	}

	return tx.Commit()
}
```

Add required imports `"fmt"`, `"time"`, `"github.com/google/uuid"` if not already present.

- [ ] **Step 7: Remove now-unused helper functions**

Delete `nullableTimeValue`, `nullableStringValue`, `nullableFloatValue` from `user_repository.go` — they were only used by the old Create method.

- [ ] **Step 8: Confirm it compiles**

```bash
make build 2>&1 | grep -v "user_service\|user_handler"
```

Expected: no errors in repository package.

- [ ] **Step 9: Commit**

```bash
git add internal/repository/user_repository.go
git commit -m "feat(repo): simplify user create, add SoftDelete with session/track cascade"
```

---

## Task 6: Update user service

**Files:**
- Modify: `internal/service/user_service.go`

- [ ] **Step 1: Replace the UserService interface and CreateUser implementation**

Replace the entire file:

```go
package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// UserService defines business logic for user management.
type UserService interface {
	CreateUser(ctx context.Context, input model.CreateUserInput) (*model.User, error)
	GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error)
	DeleteUser(ctx context.Context, id uuid.UUID) error
}

type userService struct {
	repo repository.UserRepository
	log  *zap.Logger
}

// NewUserService constructs a new UserService.
func NewUserService(repo repository.UserRepository, log *zap.Logger) UserService {
	return &userService{repo: repo, log: log}
}

func (s *userService) CreateUser(ctx context.Context, input model.CreateUserInput) (*model.User, error) {
	if input.FirebaseAuthID == "" {
		return nil, model.ErrBadRequest
	}

	existing, err := s.repo.GetByFirebaseID(ctx, input.FirebaseAuthID)
	if err == nil {
		s.log.Warn("user already exists", zap.String("firebase_uid", input.FirebaseAuthID))
		return existing, model.ErrConflict
	}
	if !errors.Is(err, model.ErrNotFound) {
		s.log.Error("failed to check existing user", zap.String("firebase_uid", input.FirebaseAuthID), zap.Error(err))
		return nil, err
	}

	user, err := s.repo.Create(ctx, repository.CreateUserParams{
		FirebaseAuthID: input.FirebaseAuthID,
	})
	if err != nil {
		s.log.Error("failed to create user", zap.String("firebase_uid", input.FirebaseAuthID), zap.Error(err))
		return nil, err
	}

	s.log.Info("user created", zap.String("user_id", user.ID.String()), zap.String("firebase_uid", input.FirebaseAuthID))
	return user, nil
}

func (s *userService) GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error) {
	if firebaseUID == "" {
		return nil, model.ErrBadRequest
	}

	user, err := s.repo.GetByFirebaseID(ctx, firebaseUID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to get user by firebase id", zap.String("firebase_uid", firebaseUID), zap.Error(err))
		}
		return nil, err
	}

	s.log.Debug("user retrieved", zap.String("user_id", user.ID.String()), zap.String("firebase_uid", firebaseUID))
	return user, nil
}

func (s *userService) DeleteUser(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.SoftDelete(ctx, id); err != nil {
		s.log.Error("failed to delete user", zap.String("user_id", id.String()), zap.Error(err))
		return err
	}
	s.log.Info("user soft-deleted", zap.String("user_id", id.String()))
	return nil
}
```

- [ ] **Step 2: Confirm it compiles**

```bash
make build 2>&1 | grep -v "user_handler"
```

Expected: only `user_handler.go` errors remain (it still calls old signature). No errors in service package.

- [ ] **Step 3: Commit**

```bash
git add internal/service/user_service.go
git commit -m "feat(service): simplify CreateUser, add DeleteUser, remove profile fields"
```

---

## Task 7: Update user handler

**Files:**
- Modify: `internal/handler/user_handler.go`

- [ ] **Step 1: Replace the entire user handler**

```go
package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/service"
)

// UserHandler exposes HTTP handlers for user-related endpoints.
type UserHandler struct {
	service service.UserService
	log     *zap.Logger
}

// NewUserHandler constructs a new UserHandler instance.
func NewUserHandler(service service.UserService, log *zap.Logger) *UserHandler {
	return &UserHandler{service: service, log: log}
}

// RegisterRoutes binds user routes to the provided router group.
// adminMiddleware must already be constructed from middleware.RequireAdmin.
func (h *UserHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware, adminMiddleware gin.HandlerFunc) {
	router.POST("/users", authMiddleware, adminMiddleware, h.createUser)
	router.DELETE("/users/:id", authMiddleware, h.deleteUser)
}

// CreateUser godoc
// @Summary      Create a user record
// @Description  Admin-only. Called by the Google Cloud Function on Firebase user creation.
// @Tags         Users
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        user  body      model.CreateUserInput  true  "User payload"
// @Success      201   {object}  model.User
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      403   {object}  model.ErrorResponse
// @Failure      409   {object}  model.ErrorResponse
// @Failure      500   {object}  model.ErrorResponse
// @Router       /api/v1/users [post]
func (h *UserHandler) createUser(c *gin.Context) {
	var input model.CreateUserInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid user payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	user, err := h.service.CreateUser(c.Request.Context(), input)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrConflict):
			c.JSON(http.StatusConflict, gin.H{"error": "user already exists"})
		case errors.Is(err, model.ErrBadRequest):
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		default:
			h.log.Error("failed to create user", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusCreated, user)
}

// DeleteUser godoc
// @Summary      Delete a user
// @Description  Soft-deletes a user and cascades to their sessions and tracks. Caller must be the user themselves or an admin.
// @Tags         Users
// @Security     OAuth2Password
// @Param        id   path      string  true  "Internal user UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      403  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/users/{id} [delete]
func (h *UserHandler) deleteUser(c *gin.Context) {
	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}

	token, ok := middleware.FirebaseTokenFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	// Admins bypass the self-check — they may not have a DB row themselves.
	isAdmin, _ := token.Claims["admin"].(bool)
	if !isAdmin {
		caller, err := h.service.GetUserByFirebaseID(c.Request.Context(), token.UID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
				return
			}
			h.log.Error("failed to resolve caller for delete", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		if caller.ID != targetID {
			c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}
	}

	if err := h.service.DeleteUser(c.Request.Context(), targetID); err != nil {
		switch {
		case errors.Is(err, model.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		default:
			h.log.Error("failed to delete user", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.Status(http.StatusNoContent)
}
```

- [ ] **Step 2: Compile check**

```bash
make build 2>&1 | grep -v "main.go"
```

Expected: only `main.go` errors (RegisterRoutes signature changed). No errors in handler package.

- [ ] **Step 3: Commit**

```bash
git add internal/handler/user_handler.go
git commit -m "feat(handler): apply admin MW to user create, add deleteUser handler"
```

---

## Task 8: Add soft-delete filtering to track repository

**Files:**
- Modify: `internal/repository/track_repository.go`

- [ ] **Step 1: Add deleted columns to trackColumns constant**

Replace the `trackColumns` const:

```go
const trackColumns = `
	id, name, length_m, altitude_m, country, official, track_type,
	bounds_north, bounds_east, bounds_south, bounds_west,
	center_lat, center_lng, types, user_id, deleted, deleted_at, created_at, updated_at`
```

- [ ] **Step 2: Add deleted filter to List query**

In `List`, change:

```go
sb.WriteString(fmt.Sprintf(`SELECT %s FROM tracks WHERE 1=1`, trackColumns))
```

to:

```go
sb.WriteString(fmt.Sprintf(`SELECT %s FROM tracks WHERE deleted = false`, trackColumns))
```

- [ ] **Step 3: Add deleted filter to GetWithConfigs track query**

In `GetWithConfigs`, change:

```go
trackQuery := fmt.Sprintf(`SELECT %s FROM tracks WHERE id = $1`, trackColumns)
```

to:

```go
trackQuery := fmt.Sprintf(`SELECT %s FROM tracks WHERE id = $1 AND deleted = false`, trackColumns)
```

- [ ] **Step 4: Add deleted filter to FindTrackConfigByLocation**

In `FindTrackConfigByLocation`, add `AND t.deleted = false` to the WHERE clause:

```go
err := r.db.QueryRowxContext(ctx, `
    SELECT `+configColumns+`
    FROM track_configs tc
    JOIN tracks t ON t.id = tc.track_id
    WHERE t.bounds_north >= $1
      AND t.bounds_south <= $1
      AND t.bounds_east  >= $2
      AND t.bounds_west  <= $2
      AND t.deleted      = false
      AND tc.is_default  = true
      AND tc.deleted     = false
    ORDER BY t.id
    LIMIT 1`,
    lat, lng,
).StructScan(&cfg)
```

- [ ] **Step 5: Compile check**

```bash
make build 2>&1 | grep -v "main.go"
```

Expected: clean except main.go.

- [ ] **Step 6: Commit**

```bash
git add internal/repository/track_repository.go
git commit -m "feat(repo): filter deleted tracks from List, GetWithConfigs, FindByLocation"
```

---

## Task 9: Add soft-delete filtering to telemetry repository (sessions)

**Files:**
- Modify: `internal/repository/telemetry_repository.go`

- [ ] **Step 1: Add deleted columns to sessionColumns constant**

Replace `sessionColumns`:

```go
const sessionColumns = `id, user_id, track_config_id, status, started_at, ended_at, deleted, deleted_at, created_at, updated_at`
```

- [ ] **Step 2: Filter deleted in GetSessionByID**

Change:

```go
err := r.db.QueryRowxContext(ctx,
    `SELECT `+sessionColumns+` FROM sessions WHERE id = $1`, id,
).StructScan(&s)
```

to:

```go
err := r.db.QueryRowxContext(ctx,
    `SELECT `+sessionColumns+` FROM sessions WHERE id = $1 AND deleted = false`, id,
).StructScan(&s)
```

- [ ] **Step 3: Filter deleted in ListSessionsByUserID**

Change the initial whereClause:

```go
whereClause := `WHERE user_id = $1 AND deleted = false`
```

- [ ] **Step 4: Filter deleted in GetActiveSessionByUserID**

Add `AND deleted = false` to the WHERE clause:

```go
err := r.db.QueryRowxContext(ctx, `
    SELECT `+sessionColumns+`
    FROM sessions
    WHERE user_id = $1
      AND status IN ('staging', 'active')
      AND updated_at > $2
      AND deleted = false
    ORDER BY updated_at DESC
    LIMIT 1`,
    userID, cutoff,
).StructScan(&s)
```

- [ ] **Step 5: Filter deleted in FindOverlappingSession**

Add `AND deleted = false`:

```go
err := r.db.QueryRowxContext(ctx, `
    SELECT `+sessionColumns+`
    FROM sessions
    WHERE user_id = $1
      AND started_at <= $3
      AND (ended_at IS NULL OR ended_at >= $2)
      AND status != 'historical'
      AND deleted = false
    ORDER BY started_at DESC
    LIMIT 1`,
    userID, startedAt, endedAt,
).StructScan(&s)
```

- [ ] **Step 6: Filter deleted in ListExpiredActiveSessions**

Add `AND deleted = false`:

```go
err := r.db.SelectContext(ctx, &sessions, `
    SELECT `+sessionColumns+`
    FROM sessions
    WHERE status IN ('staging', 'active')
      AND updated_at < $1
      AND deleted = false`,
    cutoff,
)
```

- [ ] **Step 7: Compile check**

```bash
make build 2>&1 | grep -v "main.go"
```

Expected: clean except main.go.

- [ ] **Step 8: Commit**

```bash
git add internal/repository/telemetry_repository.go
git commit -m "feat(repo): filter deleted sessions from all session read queries"
```

---

## Task 10: Create profile repository

**Files:**
- Create: `internal/repository/profile_repository.go`

- [ ] **Step 1: Write the profile repository**

```go
package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// ProfileRepository describes persistence operations for user profiles.
type ProfileRepository interface {
	Create(ctx context.Context, params CreateProfileParams) (*model.Profile, error)
	GetByUserID(ctx context.Context, userID uuid.UUID) (*model.Profile, error)
	Update(ctx context.Context, userID uuid.UUID, params UpdateProfileParams) (*model.Profile, error)
	UpdatePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error)
}

// CreateProfileParams holds all fields for inserting a new profile row.
type CreateProfileParams struct {
	UserID    uuid.UUID
	FirstName string
	LastName  string
	Username  string
	Birthday  *sql.NullTime
	Gender    *sql.NullString
	HeightCM  *sql.NullFloat64
	WeightKG  *sql.NullFloat64
}

// UpdateProfileParams holds optional fields for a partial profile update.
type UpdateProfileParams struct {
	FirstName *string
	LastName  *string
	Username  *string
	Birthday  *sql.NullTime
	Gender    *sql.NullString
	HeightCM  *sql.NullFloat64
	WeightKG  *sql.NullFloat64
}

const profileColumns = `
	id, user_id, first_name, last_name, username,
	birthday, gender, height_cm, weight_kg, profile_photo_url,
	created_at, updated_at`

type profileRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewProfileRepository constructs a ProfileRepository backed by sqlx.
func NewProfileRepository(db *sqlx.DB, log *zap.Logger) ProfileRepository {
	return &profileRepository{db: db, log: log}
}

func (r *profileRepository) Create(ctx context.Context, params CreateProfileParams) (*model.Profile, error) {
	query := fmt.Sprintf(`
		INSERT INTO profiles (user_id, first_name, last_name, username, birthday, gender, height_cm, weight_kg)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING %s`, profileColumns)

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query,
		params.UserID,
		params.FirstName,
		params.LastName,
		params.Username,
		nullableTimeValue(params.Birthday),
		nullableStringValue(params.Gender),
		nullableFloatValue(params.HeightCM),
		nullableFloatValue(params.WeightKG),
	).StructScan(&p); err != nil {
		if code := pgErrCode(err); code == "23505" {
			r.log.Warn("profile conflict", zap.String("user_id", params.UserID.String()))
			return nil, model.ErrConflict
		}
		r.log.Error("failed to create profile", zap.String("user_id", params.UserID.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("profile created", zap.String("user_id", params.UserID.String()))
	return &p, nil
}

func (r *profileRepository) GetByUserID(ctx context.Context, userID uuid.UUID) (*model.Profile, error) {
	const query = `
		SELECT p.id, p.user_id, p.first_name, p.last_name, p.username,
		       p.birthday, p.gender, p.height_cm, p.weight_kg, p.profile_photo_url,
		       p.created_at, p.updated_at
		FROM profiles p
		JOIN users u ON u.id = p.user_id
		WHERE p.user_id = $1 AND u.deleted = false`

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query, userID).StructScan(&p); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to get profile", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	return &p, nil
}

func (r *profileRepository) Update(ctx context.Context, userID uuid.UUID, params UpdateProfileParams) (*model.Profile, error) {
	setClauses := make([]string, 0)
	args := make([]interface{}, 0)
	idx := 1

	if params.FirstName != nil {
		setClauses = append(setClauses, fmt.Sprintf("first_name = $%d", idx))
		args = append(args, *params.FirstName)
		idx++
	}
	if params.LastName != nil {
		setClauses = append(setClauses, fmt.Sprintf("last_name = $%d", idx))
		args = append(args, *params.LastName)
		idx++
	}
	if params.Username != nil {
		setClauses = append(setClauses, fmt.Sprintf("username = $%d", idx))
		args = append(args, *params.Username)
		idx++
	}
	if params.Birthday != nil {
		setClauses = append(setClauses, fmt.Sprintf("birthday = $%d", idx))
		args = append(args, nullableTimeValue(params.Birthday))
		idx++
	}
	if params.Gender != nil {
		setClauses = append(setClauses, fmt.Sprintf("gender = $%d", idx))
		args = append(args, nullableStringValue(params.Gender))
		idx++
	}
	if params.HeightCM != nil {
		setClauses = append(setClauses, fmt.Sprintf("height_cm = $%d", idx))
		args = append(args, nullableFloatValue(params.HeightCM))
		idx++
	}
	if params.WeightKG != nil {
		setClauses = append(setClauses, fmt.Sprintf("weight_kg = $%d", idx))
		args = append(args, nullableFloatValue(params.WeightKG))
		idx++
	}

	if len(setClauses) == 0 {
		return r.GetByUserID(ctx, userID)
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	query := fmt.Sprintf(`
		UPDATE profiles SET %s WHERE user_id = $%d
		RETURNING %s`,
		strings.Join(setClauses, ", "), idx, profileColumns)

	args = append(args, userID)

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query, args...).StructScan(&p); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		if code := pgErrCode(err); code == "23505" {
			return nil, model.ErrConflict
		}
		r.log.Error("failed to update profile", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("profile updated", zap.String("user_id", userID.String()))
	return &p, nil
}

func (r *profileRepository) UpdatePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error) {
	query := fmt.Sprintf(`
		UPDATE profiles SET profile_photo_url = $1, updated_at = NOW()
		WHERE user_id = $2
		RETURNING %s`, profileColumns)

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query, photoURL, userID).StructScan(&p); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to update profile photo", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("profile photo updated", zap.String("user_id", userID.String()))
	return &p, nil
}

// nullableTimeValue, nullableStringValue, nullableFloatValue are defined in user_repository.go
// (same package). No need to redefine here — they are accessible within the package.
// Remove the comment if you moved them to a shared file.
```

**Important:** The helper functions `nullableTimeValue`, `nullableStringValue`, `nullableFloatValue`, and `pgErrCode` are already defined in `user_repository.go` and `track_repository.go` respectively within the same `repository` package. They are accessible here without redeclaring. If you get "redeclared" errors, check that `user_repository.go` still has those helpers (they were NOT removed in Task 5 since `nullableTimeValue` etc. are needed here).

Wait — in Task 5, Step 7, we removed those helpers from `user_repository.go`. Re-add them to a new shared file instead:

- [ ] **Step 2: Move shared helpers to a new file**

Create `internal/repository/helpers.go`:

```go
package repository

import "database/sql"

func nullableTimeValue(val *sql.NullTime) interface{} {
	if val == nil || !val.Valid {
		return nil
	}
	return val.Time
}

func nullableStringValue(val *sql.NullString) interface{} {
	if val == nil || !val.Valid {
		return nil
	}
	return val.String
}

func nullableFloatValue(val *sql.NullFloat64) interface{} {
	if val == nil || !val.Valid {
		return nil
	}
	return val.Float64
}
```

Then remove those same functions from `user_repository.go` (the step in Task 5 already said to remove them).

- [ ] **Step 3: Compile check**

```bash
make build 2>&1 | grep -v "main.go"
```

Expected: clean except main.go.

- [ ] **Step 4: Commit**

```bash
git add internal/repository/profile_repository.go internal/repository/helpers.go
git commit -m "feat(repo): add ProfileRepository with create/get/update/photo operations"
```

---

## Task 11: Create profile service

**Files:**
- Create: `internal/service/profile_service.go`

- [ ] **Step 1: Write the profile service**

```go
package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// ProfileService defines business logic for user profiles.
type ProfileService interface {
	CreateProfile(ctx context.Context, userID uuid.UUID, input model.CreateProfileInput) (*model.Profile, error)
	GetProfile(ctx context.Context, userID uuid.UUID) (*model.Profile, error)
	UpdateProfile(ctx context.Context, userID uuid.UUID, input model.UpdateProfileInput) (*model.Profile, error)
	UpdateProfilePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error)
}

type profileService struct {
	repo repository.ProfileRepository
	log  *zap.Logger
}

// NewProfileService constructs a new ProfileService.
func NewProfileService(repo repository.ProfileRepository, log *zap.Logger) ProfileService {
	return &profileService{repo: repo, log: log}
}

func (s *profileService) CreateProfile(ctx context.Context, userID uuid.UUID, input model.CreateProfileInput) (*model.Profile, error) {
	params := repository.CreateProfileParams{
		UserID:    userID,
		FirstName: input.FirstName,
		LastName:  input.LastName,
		Username:  input.Username,
		Birthday:  parseBirthday(input.Birthday),
		Gender:    parseNullableString(input.Gender),
		HeightCM:  parseNullableFloat(input.HeightCM),
		WeightKG:  parseNullableFloat(input.WeightKG),
	}

	profile, err := s.repo.Create(ctx, params)
	if err != nil {
		if !errors.Is(err, model.ErrConflict) {
			s.log.Error("failed to create profile", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("profile created", zap.String("user_id", userID.String()))
	return profile, nil
}

func (s *profileService) GetProfile(ctx context.Context, userID uuid.UUID) (*model.Profile, error) {
	profile, err := s.repo.GetByUserID(ctx, userID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to get profile", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}
	return profile, nil
}

func (s *profileService) UpdateProfile(ctx context.Context, userID uuid.UUID, input model.UpdateProfileInput) (*model.Profile, error) {
	params := repository.UpdateProfileParams{
		FirstName: input.FirstName,
		LastName:  input.LastName,
		Username:  input.Username,
		Birthday:  parseBirthdayPtr(input.Birthday),
		Gender:    parseNullableString(input.Gender),
		HeightCM:  parseNullableFloat(input.HeightCM),
		WeightKG:  parseNullableFloat(input.WeightKG),
	}

	profile, err := s.repo.Update(ctx, userID, params)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) && !errors.Is(err, model.ErrConflict) {
			s.log.Error("failed to update profile", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("profile updated", zap.String("user_id", userID.String()))
	return profile, nil
}

func (s *profileService) UpdateProfilePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error) {
	profile, err := s.repo.UpdatePhoto(ctx, userID, photoURL)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to update profile photo", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("profile photo updated", zap.String("user_id", userID.String()))
	return profile, nil
}

// parseBirthdayPtr handles the *string → *sql.NullTime conversion for UpdateProfileInput
// where a nil Birthday means "don't update this field" (vs CreateProfileInput where nil means "no birthday").
func parseBirthdayPtr(value *string) *sql.NullTime {
	if value == nil {
		return nil
	}
	return parseBirthday(value)
}

// parseBirthday, parseNullableString, parseNullableFloat are defined in user_service.go (same package).
```

Note: `parseBirthday`, `parseNullableString`, and `parseNullableFloat` are still in `user_service.go` from the original code and are accessible within the `service` package.

- [ ] **Step 2: Compile check**

```bash
make build 2>&1 | grep -v "main.go"
```

Expected: clean except main.go.

- [ ] **Step 3: Commit**

```bash
git add internal/service/profile_service.go
git commit -m "feat(service): add ProfileService with CRUD and photo update"
```

---

## Task 12: Create profile handler

**Files:**
- Create: `internal/handler/profile_handler.go`

- [ ] **Step 1: Write the profile handler**

```go
package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ProfileHandler exposes HTTP handlers for user profile endpoints.
type ProfileHandler struct {
	service service.ProfileService
	log     *zap.Logger
}

// NewProfileHandler constructs a new ProfileHandler instance.
func NewProfileHandler(service service.ProfileService, log *zap.Logger) *ProfileHandler {
	return &ProfileHandler{service: service, log: log}
}

// RegisterRoutes binds profile routes.
// authMiddleware validates the Firebase token.
// userUUIDMiddleware resolves the caller's internal UUID (stored as "user_uuid" in context).
func (h *ProfileHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware, userUUIDMiddleware gin.HandlerFunc) {
	router.POST("/profile", authMiddleware, userUUIDMiddleware, h.createProfile)
	router.GET("/profiles/:user_id", authMiddleware, h.getProfile)
	router.PUT("/profile", authMiddleware, userUUIDMiddleware, h.updateProfile)
	router.PUT("/profile/photo", authMiddleware, userUUIDMiddleware, h.updateProfilePhoto)
}

// CreateProfile godoc
// @Summary      Create user profile
// @Description  Creates the profile for the authenticated user
// @Tags         Profiles
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        profile  body      model.CreateProfileInput  true  "Profile payload"
// @Success      201      {object}  model.Profile
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/profile [post]
func (h *ProfileHandler) createProfile(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.CreateProfileInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid profile payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	profile, err := h.service.CreateProfile(c.Request.Context(), userID, input)
	if err != nil {
		h.respondProfileError(c, err, "failed to create profile")
		return
	}

	c.JSON(http.StatusCreated, profile)
}

// GetProfile godoc
// @Summary      Get user profile
// @Description  Returns the profile for the given internal user UUID
// @Tags         Profiles
// @Produce      json
// @Security     OAuth2Password
// @Param        user_id  path      string  true  "Internal user UUID"
// @Success      200      {object}  model.Profile
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/profiles/{user_id} [get]
func (h *ProfileHandler) getProfile(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("user_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}

	profile, err := h.service.GetProfile(c.Request.Context(), userID)
	if err != nil {
		h.respondProfileError(c, err, "failed to get profile")
		return
	}

	c.JSON(http.StatusOK, profile)
}

// UpdateProfile godoc
// @Summary      Update user profile
// @Description  Partial update of the authenticated user's profile (photo excluded)
// @Tags         Profiles
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        profile  body      model.UpdateProfileInput  true  "Partial profile update"
// @Success      200      {object}  model.Profile
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/profile [put]
func (h *ProfileHandler) updateProfile(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.UpdateProfileInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid profile update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	profile, err := h.service.UpdateProfile(c.Request.Context(), userID, input)
	if err != nil {
		h.respondProfileError(c, err, "failed to update profile")
		return
	}

	c.JSON(http.StatusOK, profile)
}

// UpdateProfilePhoto godoc
// @Summary      Update profile photo URL
// @Description  Sets the profile photo URL for the authenticated user
// @Tags         Profiles
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        photo  body      model.UpdateProfilePhotoInput  true  "Photo URL"
// @Success      200    {object}  model.Profile
// @Failure      400    {object}  model.ErrorResponse
// @Failure      401    {object}  model.ErrorResponse
// @Failure      404    {object}  model.ErrorResponse
// @Failure      500    {object}  model.ErrorResponse
// @Router       /api/v1/profile/photo [put]
func (h *ProfileHandler) updateProfilePhoto(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.UpdateProfilePhotoInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid photo update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	profile, err := h.service.UpdateProfilePhoto(c.Request.Context(), userID, input.ProfilePhotoURL)
	if err != nil {
		h.respondProfileError(c, err, "failed to update profile photo")
		return
	}

	c.JSON(http.StatusOK, profile)
}

func (h *ProfileHandler) respondProfileError(c *gin.Context, err error, msg string) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
	case errors.Is(err, model.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "username already taken"})
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	default:
		h.log.Error(msg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}

// userUUIDFromContext reads the internal user UUID set by UserUUIDMiddleware.
func userUUIDFromContext(c *gin.Context) (uuid.UUID, bool) {
	raw, exists := c.Get("user_uuid")
	if !exists {
		return uuid.Nil, false
	}
	rawStr, ok := raw.(string)
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(rawStr)
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}
```

- [ ] **Step 2: Compile check**

```bash
make build 2>&1 | grep -v "main.go"
```

Expected: clean except main.go.

- [ ] **Step 3: Commit**

```bash
git add internal/handler/profile_handler.go
git commit -m "feat(handler): add ProfileHandler with create/get/update/photo endpoints"
```

---

## Task 13: Wire everything in main.go

**Files:**
- Modify: `cmd/api/main.go`

- [ ] **Step 1: Update RegisterRoutes calls and add profile wiring**

In `main.go`, find and update the user handler registration:

```go
// Before (line ~159):
userHandler.RegisterRoutes(v1, authMiddleware)

// After:
adminMiddleware := middleware.RequireAdmin(logger)
userHandler.RegisterRoutes(v1, authMiddleware, adminMiddleware)
```

Add profile wiring after the user handler lines:

```go
profileRepo := repository.NewProfileRepository(database, logger)
profileService := service.NewProfileService(profileRepo, logger)
profileHandler := handler.NewProfileHandler(profileService, logger)
profileHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)
```

Note: `userUUIDMiddleware` is already constructed on line ~171. Move its construction to before `profileHandler.RegisterRoutes` if needed, or reference it from where it's defined.

The relevant section of `main.go` should look like:

```go
userRepo := repository.NewUserRepository(database, logger)
trackRepo := repository.NewTrackRepository(database, logger)
profileRepo := repository.NewProfileRepository(database, logger)

userService := service.NewUserService(userRepo, logger)
trackService := service.NewTrackService(trackRepo, logger)
profileService := service.NewProfileService(profileRepo, logger)

// ... redis, mqtt, auth setup unchanged ...

adminMiddleware := middleware.RequireAdmin(logger)
userUUIDMiddleware := middleware.UserUUIDMiddleware(userRepo, logger)

userHandler := handler.NewUserHandler(userService, logger)
trackHandler := handler.NewTrackHandler(trackService, logger)
mqttHandler := handler.NewMQTTHandler(mqttService, logger)
authHandler := handler.NewAuthHandler(userService, firebaseAuthService, logger)
profileHandler := handler.NewProfileHandler(profileService, logger)

v1 := router.Group("/api/v1")
userHandler.RegisterRoutes(v1, authMiddleware, adminMiddleware)
trackHandler.RegisterRoutes(v1, authMiddleware)
mqttHandler.RegisterRoutes(v1, authMiddleware)
authHandler.RegisterRoutes(v1)
profileHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)

// Telemetry stack
telemetryRepo := repository.NewTelemetryRepository(database, logger)
telemetryService := service.NewTelemetryService(telemetryRepo, logger)
telemetryHandler := handler.NewTelemetryHandler(telemetryService, logger)
telemetryHandler.RegisterRoutes(v1, authMiddleware, userUUIDMiddleware)
```

- [ ] **Step 2: Full build — must be clean**

```bash
make build
```

Expected: exits 0, binary at `bin/perseus`.

- [ ] **Step 3: Commit**

```bash
git add cmd/api/main.go
git commit -m "feat(main): wire profile handler, admin middleware, userUUID middleware"
```

---

## Task 14: Update existing tests

**Files:**
- Modify: `test/auth_test.go`

The `CreateUserInput` no longer has `FirstName`/`LastName`. The create user endpoint requires admin auth. Update the helpers and existing tests.

- [ ] **Step 1: Add createAdminFirebaseUser helper**

In `test/auth_test.go`, add after `createFirebaseUser`:

```go
// createAdminFirebaseUser creates a Firebase user with the admin:true custom claim.
// The returned IDToken carries the admin claim and can be used for admin-protected endpoints.
func createAdminFirebaseUser(t *testing.T, env *testEnv) *firebaseTestUser {
	t.Helper()

	ctx := context.Background()

	params := (&firebaseauth.UserToCreate{}).
		Email(fmt.Sprintf("admin+%d@integration.example.com", randomInt())).
		Password("TestPass123!")

	record, err := env.authClient.CreateUser(ctx, params)
	require.NoError(t, err, "failed to create admin firebase user")

	t.Cleanup(func() {
		if err := env.authClient.DeleteUser(ctx, record.UID); err != nil {
			t.Logf("warning: failed to delete admin firebase user %s: %v", record.UID, err)
		}
	})

	err = env.authClient.SetCustomUserClaims(ctx, record.UID, map[string]interface{}{"admin": true})
	require.NoError(t, err, "failed to set admin custom claim")

	// Mint custom token AFTER setting claims so the exchanged ID token carries them.
	customToken, err := env.authClient.CustomToken(ctx, record.UID)
	require.NoError(t, err, "failed to mint admin custom token")

	idToken, err := exchangeCustomToken(env.apiKey, customToken)
	require.NoError(t, err, "failed to exchange admin custom token for ID token")

	return &firebaseTestUser{UID: record.UID, IDToken: idToken}
}
```

- [ ] **Step 2: Update createFirebaseAndDBUser to use admin auth and simplified input**

Replace `createFirebaseAndDBUser`:

```go
// createFirebaseAndDBUser creates a Firebase user, then uses an admin token to register
// them in the database. Returns both the Firebase UID and the internal UUID.
func createFirebaseAndDBUser(t *testing.T, env *testEnv, adminUser *firebaseTestUser) *firebaseAndDBUser {
	t.Helper()
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{
		FirebaseAuthID: fbUser.UID,
	}
	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "create db user: %s", w.Body.String())

	var created model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))

	return &firebaseAndDBUser{
		UID:        fbUser.UID,
		IDToken:    fbUser.IDToken,
		InternalID: created.ID,
	}
}
```

- [ ] **Step 3: Update TestCreateUser_Success**

```go
func TestCreateUser_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{
		FirebaseAuthID: fbUser.UID,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, fbUser.UID, created.FirebaseAuthID)
	assert.False(t, created.Deleted)

	var dbUser model.User
	err := env.firebaseDB.GetContext(context.Background(), &dbUser,
		"SELECT id, firebase_auth_id, deleted FROM users WHERE firebase_auth_id = $1",
		fbUser.UID,
	)
	require.NoError(t, err, "user should be persisted in PostgreSQL")
	assert.Equal(t, fbUser.UID, dbUser.FirebaseAuthID)
}
```

- [ ] **Step 4: Update TestCreateUser_Conflict**

```go
func TestCreateUser_Conflict(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: fbUser.UID}
	body, _ := json.Marshal(payload)

	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req1.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusCreated, w1.Code)

	body2, _ := json.Marshal(payload)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusConflict, w2.Code)
}
```

- [ ] **Step 5: Replace TestCreateUser_FirebaseUIDMismatch with a non-admin test**

The old test is no longer meaningful (create is admin-only now). Replace it:

```go
func TestCreateUser_NonAdminForbidden(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: fbUser.UID}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}
```

- [ ] **Step 6: Add userUUIDMiddleware to setupTestEnv router**

In `setupTestEnv`, after constructing `userUUIDMiddleware`, wire profile routes. Also update the `userHandler.RegisterRoutes` call to pass the admin middleware:

```go
adminMiddleware := middleware.RequireAdmin(log)
userUUIDMiddleware := middleware.UserUUIDMiddleware(userRepo, log)

userHandler := handler.NewUserHandler(userService, log)
trackHandler := handler.NewTrackHandler(trackService, log)
mqttHandler := handler.NewMQTTHandler(mqttService, log)

profileRepo := repository.NewProfileRepository(database, log)
profileService := service.NewProfileService(profileRepo, log)
profileHandler := handler.NewProfileHandler(profileService, log)

userHandler.RegisterRoutes(router.Group(""), authMiddleware, adminMiddleware)
trackHandler.RegisterRoutes(router.Group(""), authMiddleware)
mqttHandler.RegisterRoutes(router.Group(""), authMiddleware)
profileHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)

telemetryRepo := repository.NewTelemetryRepository(database, log)
telemetryService := service.NewTelemetryService(telemetryRepo, log)
telemetryHandler := handler.NewTelemetryHandler(telemetryService, log)
telemetryHandler.RegisterRoutes(router.Group(""), authMiddleware, userUUIDMiddleware)
```

- [ ] **Step 7: Run all existing tests**

```bash
go test -v -run "TestAuth|TestCreateUser|TestListTracks|TestCreateTrack" ./test/
```

Expected: all pass. Fix any remaining compile issues before proceeding.

- [ ] **Step 8: Commit**

```bash
git add test/auth_test.go
git commit -m "test: update user creation tests for admin-only endpoint and simplified input"
```

---

## Task 15: Write admin middleware tests

**Files:**
- Modify: `test/admin_middleware_test.go` (created in Task 4, now completing it)

- [ ] **Step 1: Replace the placeholder test file with complete tests**

```go
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

func TestRequireAdmin_NonAdminToken_Returns403(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: "some-uid"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestRequireAdmin_NoToken_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", nil)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestRequireAdmin_AdminToken_PassesThrough(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: fbUser.UID}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "admin should pass middleware: %s", w.Body.String())
}
```

Add missing `"encoding/json"` import if not already present (the file likely already imports it).

- [ ] **Step 2: Run admin middleware tests**

```bash
go test -v -run "TestRequireAdmin" ./test/
```

Expected:
```
--- PASS: TestRequireAdmin_NonAdminToken_Returns403
--- PASS: TestRequireAdmin_NoToken_Returns401
--- PASS: TestRequireAdmin_AdminToken_PassesThrough
```

- [ ] **Step 3: Commit**

```bash
git add test/admin_middleware_test.go
git commit -m "test: add admin middleware integration tests"
```

---

## Task 16: Write user delete tests

**Files:**
- Create: `test/user_delete_test.go`

- [ ] **Step 1: Write the test file**

```go
package main_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeleteUser_Self_Returns204(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	// Verify DB row is soft-deleted
	var deleted bool
	err := env.firebaseDB.QueryRowContext(context.Background(),
		"SELECT deleted FROM users WHERE id = $1", dbUser.InternalID,
	).Scan(&deleted)
	require.NoError(t, err)
	assert.True(t, deleted)
}

func TestDeleteUser_AsAdmin_Returns204(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	var deleted bool
	err := env.firebaseDB.QueryRowContext(context.Background(),
		"SELECT deleted FROM users WHERE id = $1", dbUser.InternalID,
	).Scan(&deleted)
	require.NoError(t, err)
	assert.True(t, deleted)
}

func TestDeleteUser_NonAdminDeletesOther_Returns403(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)

	// Two regular users
	victim := createFirebaseAndDBUser(t, env, adminUser)
	attacker := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+victim.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+attacker.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)

	// Victim should still exist
	var deleted bool
	err := env.firebaseDB.QueryRowContext(context.Background(),
		"SELECT deleted FROM users WHERE id = $1", victim.InternalID,
	).Scan(&deleted)
	require.NoError(t, err)
	assert.False(t, deleted)
}

func TestDeleteUser_CascadeSessions(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	// Insert a session for this user directly
	ctx := context.Background()
	var sessionID string
	err := env.firebaseDB.QueryRowContext(ctx,
		`INSERT INTO sessions (id, user_id, status, started_at, created_at, updated_at)
		 VALUES (uuid_generate_v4(), $1, 'closed', NOW(), NOW(), NOW())
		 RETURNING id`,
		dbUser.InternalID,
	).Scan(&sessionID)
	require.NoError(t, err)

	// Delete the user
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)

	// Session should be soft-deleted
	var sessionDeleted bool
	err = env.firebaseDB.QueryRowContext(ctx,
		"SELECT deleted FROM sessions WHERE id = $1", sessionID,
	).Scan(&sessionDeleted)
	require.NoError(t, err)
	assert.True(t, sessionDeleted, "session should be soft-deleted when user is deleted")
}

func TestDeleteUser_CascadeTracks(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	// Insert a user-created track
	ctx := context.Background()
	trackName := fmt.Sprintf("Test Track %d", randomInt())
	var trackID string
	err := env.firebaseDB.QueryRowContext(ctx,
		`INSERT INTO tracks (id, name, user_id, created_at, updated_at)
		 VALUES (uuid_generate_v4(), $1, $2, NOW(), NOW())
		 RETURNING id`,
		trackName, dbUser.InternalID,
	).Scan(&trackID)
	require.NoError(t, err)
	t.Cleanup(func() {
		env.firebaseDB.ExecContext(ctx, "DELETE FROM tracks WHERE id = $1", trackID)
	})

	// Delete the user
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)

	// Track should be soft-deleted
	var trackDeleted bool
	err = env.firebaseDB.QueryRowContext(ctx,
		"SELECT deleted FROM tracks WHERE id = $1", trackID,
	).Scan(&trackDeleted)
	require.NoError(t, err)
	assert.True(t, trackDeleted, "user-created track should be soft-deleted when user is deleted")
}

func TestDeleteUser_NotFound_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)

	nonExistentID := "00000000-0000-0000-0000-000000000001"

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+nonExistentID, nil)
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}
```

- [ ] **Step 2: Run delete tests**

```bash
go test -v -run "TestDeleteUser" ./test/
```

Expected:
```
--- PASS: TestDeleteUser_Self_Returns204
--- PASS: TestDeleteUser_AsAdmin_Returns204
--- PASS: TestDeleteUser_NonAdminDeletesOther_Returns403
--- PASS: TestDeleteUser_CascadeSessions
--- PASS: TestDeleteUser_CascadeTracks
--- PASS: TestDeleteUser_NotFound_Returns404
```

- [ ] **Step 3: Commit**

```bash
git add test/user_delete_test.go
git commit -m "test: add user delete and cascade soft-delete integration tests"
```

---

## Task 17: Write profile tests

**Files:**
- Create: `test/profile_test.go`

- [ ] **Step 1: Write the test file**

```go
package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

func TestCreateProfile_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateProfileInput{
		FirstName: "Alice",
		LastName:  "Smith",
		Username:  fmt.Sprintf("alice_%d", randomInt()),
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, dbUser.InternalID, created.UserID)
	assert.Equal(t, "Alice", created.FirstName)
	assert.Equal(t, payload.Username, created.Username)

	// Cleanup
	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", dbUser.InternalID)
	})
}

func TestCreateProfile_DuplicateUsername_Returns409(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser1 := createFirebaseAndDBUser(t, env, adminUser)
	dbUser2 := createFirebaseAndDBUser(t, env, adminUser)

	sharedUsername := fmt.Sprintf("shared_%d", randomInt())

	// First user creates profile
	payload1 := model.CreateProfileInput{FirstName: "Bob", LastName: "A", Username: sharedUsername}
	body1, _ := json.Marshal(payload1)
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body1))
	req1.Header.Set("Authorization", "Bearer "+dbUser1.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusCreated, w1.Code)

	// Second user tries same username
	payload2 := model.CreateProfileInput{FirstName: "Carol", LastName: "B", Username: sharedUsername}
	body2, _ := json.Marshal(payload2)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+dbUser2.IDToken)
	req2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusConflict, w2.Code)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id IN ($1, $2)", dbUser1.InternalID, dbUser2.InternalID)
	})
}

func TestCreateProfile_Conflict_SameUser_Returns409(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateProfileInput{
		FirstName: "Dave",
		LastName:  "Test",
		Username:  fmt.Sprintf("dave_%d", randomInt()),
	}

	// First call
	body, _ := json.Marshal(payload)
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body))
	req1.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusCreated, w1.Code)

	// Second call same user
	body2, _ := json.Marshal(payload)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusConflict, w2.Code)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", dbUser.InternalID)
	})
}

func TestGetProfile_AnyAuthenticatedUser(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)

	// Owner creates their profile
	owner := createFirebaseAndDBUser(t, env, adminUser)
	username := fmt.Sprintf("owner_%d", randomInt())
	createProfile(t, env, owner.IDToken, model.CreateProfileInput{
		FirstName: "Owner", LastName: "User", Username: username,
	})

	// A different user reads the owner's profile
	reader := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/profiles/"+owner.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+reader.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var profile model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&profile))
	assert.Equal(t, owner.InternalID, profile.UserID)
	assert.Equal(t, "Owner", profile.FirstName)
	assert.Equal(t, username, profile.Username)
}

func TestGetProfile_NotFound_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/profiles/00000000-0000-0000-0000-000000000001", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateProfile_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	username := fmt.Sprintf("update_test_%d", randomInt())
	createProfile(t, env, dbUser.IDToken, model.CreateProfileInput{
		FirstName: "Before", LastName: "Update", Username: username,
	})

	newName := "After"
	update := model.UpdateProfileInput{FirstName: &newName}
	body, _ := json.Marshal(update)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/profile", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, "After", updated.FirstName)
	assert.Equal(t, "Update", updated.LastName)      // unchanged
	assert.Equal(t, username, updated.Username)       // unchanged
	assert.Nil(t, updated.ProfilePhotoURL)            // photo untouched
}

func TestUpdateProfilePhoto_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	createProfile(t, env, dbUser.IDToken, model.CreateProfileInput{
		FirstName: "Photo", LastName: "Test", Username: fmt.Sprintf("photo_%d", randomInt()),
	})

	photoInput := model.UpdateProfilePhotoInput{
		ProfilePhotoURL: "https://storage.example.com/photos/test.jpg",
	}
	body, _ := json.Marshal(photoInput)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/profile/photo", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	require.NotNil(t, updated.ProfilePhotoURL)
	assert.Equal(t, "https://storage.example.com/photos/test.jpg", *updated.ProfilePhotoURL)
}

// createProfile is a test helper that creates a profile and asserts success.
func createProfile(t *testing.T, env *testEnv, idToken string, input model.CreateProfileInput) *model.Profile {
	t.Helper()

	body, _ := json.Marshal(input)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "createProfile helper: %s", w.Body.String())

	var p model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&p))
	return &p
}
```

- [ ] **Step 2: Run profile tests**

```bash
go test -v -run "TestCreateProfile|TestGetProfile|TestUpdateProfile" ./test/
```

Expected:
```
--- PASS: TestCreateProfile_Success
--- PASS: TestCreateProfile_DuplicateUsername_Returns409
--- PASS: TestCreateProfile_Conflict_SameUser_Returns409
--- PASS: TestGetProfile_AnyAuthenticatedUser
--- PASS: TestGetProfile_NotFound_Returns404
--- PASS: TestUpdateProfile_Success
--- PASS: TestUpdateProfilePhoto_Success
```

- [ ] **Step 3: Run the full test suite**

```bash
make test
```

Expected: all tests pass.

- [ ] **Step 4: Commit**

```bash
git add test/profile_test.go
git commit -m "test: add profile CRUD integration tests"
```

---

## Final Verification

- [ ] **Run all tests**

```bash
make test
```

Expected: `ok  perseus/test` with all tests passing.

- [ ] **Run the server and spot-check routes**

```bash
make run
```

Hit `curl http://localhost:8080/health` — expect `{"status":"ok"}`.

Check `http://localhost:8080/swagger/*any` reflects the new endpoints.
