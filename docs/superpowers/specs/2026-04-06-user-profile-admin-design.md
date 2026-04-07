# User/Profile Split, Admin Middleware & Soft-Delete Design

**Date:** 2026-04-06  
**Status:** Approved

---

## Overview

This spec covers four related changes to the Perseus backend:

1. **Admin middleware** — a `RequireAdmin` middleware that checks the Firebase `admin: true` custom claim
2. **User model simplification** — `users` table becomes a pure Firebase ↔ internal UUID identity mapping
3. **Profile domain** — a new `profiles` table and full CRUD layer for user profile data
4. **Soft-delete** — `deleted`/`deleted_at` columns on `users`, `sessions`, and `tracks`; cascade on user deletion; immediate filtering on list/get endpoints

A Google Cloud Function (GCF) is triggered on Firebase user creation and calls `POST /api/v1/users` to register the user in the database. The mobile app calls `POST /api/v1/profile` separately when the user fills out their profile.

---

## 1. Data Model

### 1.1 `users` table (restructured)

Remove all profile fields. Add soft-delete columns.

```sql
users:
  id               UUID PRIMARY KEY DEFAULT uuid_generate_v4()
  firebase_auth_id TEXT UNIQUE NOT NULL
  deleted          BOOLEAN NOT NULL DEFAULT FALSE
  deleted_at       TIMESTAMPTZ
  created_at       TIMESTAMPTZ DEFAULT NOW()
  updated_at       TIMESTAMPTZ DEFAULT NOW()
```

### 1.2 `profiles` table (new)

One row per user. Created by the mobile app after account creation.

```sql
profiles:
  id                UUID PRIMARY KEY DEFAULT uuid_generate_v4()
  user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE
  first_name        TEXT NOT NULL
  last_name         TEXT NOT NULL
  username          TEXT UNIQUE NOT NULL
  birthday          DATE
  gender            VARCHAR(10)
  height_cm         NUMERIC(5,2)
  weight_kg         NUMERIC(5,2)
  profile_photo_url TEXT
  created_at        TIMESTAMPTZ DEFAULT NOW()
  updated_at        TIMESTAMPTZ DEFAULT NOW()

UNIQUE(user_id)        -- one profile per user
UNIQUE(username)       -- globally unique handles
INDEX idx_profiles_user_id ON profiles(user_id)
```

### 1.3 `sessions` table (soft-delete added)

```sql
ALTER TABLE sessions ADD COLUMN deleted     BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sessions ADD COLUMN deleted_at  TIMESTAMPTZ;
```

### 1.4 `tracks` table (soft-delete added)

```sql
ALTER TABLE tracks ADD COLUMN deleted     BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE tracks ADD COLUMN deleted_at  TIMESTAMPTZ;
```

### 1.5 `track_configs` table (deleted_at added)

`track_configs` already has `deleted BOOLEAN`. Add `deleted_at TIMESTAMPTZ` for consistency with the 90-day cleanup intent.

### 1.6 Data migration

The migration that restructures `users` must first copy `first_name`, `last_name`, etc. from existing user rows into new `profiles` rows before dropping those columns. Existing users without profile data get a synthetic profile with empty-string name fields and a generated username (e.g. `user_<uuid_prefix>`).

---

## 2. Go Model Changes

### `model.User` (simplified)

```go
type User struct {
    ID             uuid.UUID  `db:"id"               json:"id"`
    FirebaseAuthID string     `db:"firebase_auth_id" json:"firebase_auth_id"`
    Deleted        bool       `db:"deleted"          json:"deleted"`
    DeletedAt      *time.Time `db:"deleted_at"       json:"deleted_at,omitempty"`
    CreatedAt      time.Time  `db:"created_at"       json:"created_at"`
    UpdatedAt      time.Time  `db:"updated_at"       json:"updated_at"`
}
```

### `model.CreateUserInput` (simplified)

```go
type CreateUserInput struct {
    FirebaseAuthID string `json:"firebase_auth_id" binding:"required"`
}
```

### `model.Profile` (new)

```go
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
```

### `model.CreateProfileInput` (new)

```go
type CreateProfileInput struct {
    FirstName string   `json:"first_name" binding:"required"`
    LastName  string   `json:"last_name"  binding:"required"`
    Username  string   `json:"username"   binding:"required,min=3,max=30"`
    Birthday  *string  `json:"birthday"`
    Gender    *string  `json:"gender"`
    HeightCM  *float64 `json:"height_cm"`
    WeightKG  *float64 `json:"weight_kg"`
}
```

### `model.UpdateProfileInput` (new)

All fields optional (partial update).

```go
type UpdateProfileInput struct {
    FirstName *string  `json:"first_name"`
    LastName  *string  `json:"last_name"`
    Username  *string  `json:"username"`
    Birthday  *string  `json:"birthday"`
    Gender    *string  `json:"gender"`
    HeightCM  *float64 `json:"height_cm"`
    WeightKG  *float64 `json:"weight_kg"`
}
```

### `model.UpdateProfilePhotoInput` (new)

```go
type UpdateProfilePhotoInput struct {
    ProfilePhotoURL string `json:"profile_photo_url" binding:"required,url"`
}
```

### New errors

```go
ErrForbidden = errors.New("forbidden")   // 403
ErrDeleted   = errors.New("resource deleted") // 410
```

---

## 3. API Endpoints

### 3.1 Users

| Method | Path | Auth | Description |
|--------|------|------|-------------|
| `POST` | `/api/v1/users` | `authMiddleware` + `requireAdmin` | GCF creates user record |
| `DELETE` | `/api/v1/users/:id` | `authMiddleware` | Self or admin soft-delete |

**DELETE `/api/v1/users/:id`** authorization logic (in handler):
1. Read `*auth.Token` from context (set by `authMiddleware`)
2. If `token.Claims["admin"] == true` → allow (skip UUID lookup; admin may not have a DB row)
3. Else resolve caller's internal UUID from Firebase UID via user repo
4. If `caller_uuid == :id` → allow
5. Else → `403 Forbidden`

This order avoids calling `UserUUIDMiddleware` for admins who may not have a corresponding `users` row.

On delete:
- Set `users.deleted = true`, `users.deleted_at = NOW()`
- In the same transaction: set `deleted = true`, `deleted_at = NOW()` on all `sessions` where `user_id = :id`
- In the same transaction: set `deleted = true`, `deleted_at = NOW()` on all `tracks` where `user_id = :id`

### 3.2 Profiles

| Method | Path | Auth | Description |
|--------|------|------|-------------|
| `POST` | `/api/v1/profile` | `authMiddleware` + `userUUIDMiddleware` | Create own profile |
| `GET` | `/api/v1/profiles/:user_id` | `authMiddleware` | Read any profile by internal UUID |
| `PUT` | `/api/v1/profile` | `authMiddleware` + `userUUIDMiddleware` | Update own profile (no photo) |
| `PUT` | `/api/v1/profile/photo` | `authMiddleware` + `userUUIDMiddleware` | Update own profile photo URL |

Profile write endpoints derive the user's internal UUID from context — no `:id` param needed.

### 3.3 Soft-delete filtering (existing endpoints)

Add `AND deleted = false` to all list and get queries in:
- `session_repository` — `GetByID`, `ListByUserID`
- `track_repository` — `GetByID`, `List`

`track_configs` queries already filter `deleted = false`; verify and add `deleted_at` where needed.

---

## 4. Middleware

### `RequireAdmin` (`internal/middleware/admin.go`)

```go
func RequireAdmin() gin.HandlerFunc
```

- Reads the `*auth.Token` stored in Gin context by `authMiddleware` (context key `firebase_token`)
- Checks `token.Claims["admin"] == true`
- Returns `403 Forbidden` with `{"error": "forbidden"}` if claim is absent or not `true`

**Breaking change**: `authMiddleware` currently only stores the UID in context. It must be updated to also store the full `*auth.Token` (or at minimum the claims map) under a new context key `firebase_token` so `RequireAdmin` and the delete handler can read it without re-verifying.

---

## 5. Architecture — New Files

```
internal/
  middleware/
    admin.go                  ← RequireAdmin middleware
  model/
    model.go                  ← User simplified, Profile added, new errors
  repository/
    profile_repository.go     ← ProfileRepository interface + sqlx impl
  service/
    profile_service.go        ← ProfileService interface + impl
  handler/
    profile_handler.go        ← Profile HTTP handlers
internal/db/migrations/
  20260406000001_user_profile_split.sql      ← restructure users, create profiles
  20260406000002_softdelete_sessions_tracks.sql ← add deleted cols to sessions/tracks
test/
  profile_test.go             ← integration tests for profile endpoints
  user_delete_test.go         ← integration tests for delete + cascade
```

`user_repository.go` gains: `SoftDelete(ctx, id)` method.  
`user_service.go` gains: `DeleteUser(ctx, callerUID, targetID)` method.  
`user_handler.go` gains: `deleteUser` handler and route registration for `DELETE /users/:id`.

---

## 6. Error Handling

| Error | HTTP Status |
|-------|-------------|
| `model.ErrForbidden` | `403 Forbidden` |
| `model.ErrDeleted` | `410 Gone` |
| `model.ErrConflict` | `409 Conflict` (username taken) |
| `model.ErrNotFound` | `404 Not Found` |
| `model.ErrBadRequest` | `400 Bad Request` |

---

## 7. Testing Plan

### Admin middleware tests (`test/admin_middleware_test.go`)
- `TestRequireAdmin_MissingClaim` → `403`
- `TestRequireAdmin_FalseClaimValue` → `403`
- `TestRequireAdmin_ValidAdminClaim` → passes through to handler

### User delete tests (`test/user_delete_test.go`)
- `TestCreateUser_RequiresAdmin` → non-admin token → `403`
- `TestDeleteUser_Self` → user deletes own account → `200`, `deleted=true` in DB
- `TestDeleteUser_AsAdmin` → admin deletes another user → `200`
- `TestDeleteUser_Forbidden` → non-admin deletes another user → `403`
- `TestDeleteUser_CascadeSessions` → user sessions have `deleted=true` after user delete
- `TestDeleteUser_CascadeTracks` → user-created tracks have `deleted=true` after user delete

### Profile tests (`test/profile_test.go`)
- `TestCreateProfile_Success`
- `TestCreateProfile_DuplicateUsername` → `409`
- `TestCreateProfile_Conflict` → second create for same user → `409`
- `TestGetProfile_AnyAuthenticatedUser` → user B reads user A's profile → `200`
- `TestGetProfile_NotFound` → unknown UUID → `404`
- `TestUpdateProfile_Success` → fields updated, photo URL unchanged
- `TestUpdateProfilePhoto_Success` → only photo URL updated

### Test helper additions
- `createAdminFirebaseUser` — sets `admin: true` custom claim, mints fresh ID token
- Update `createFirebaseAndDBUser` to reflect simplified `CreateUserInput`

---

## 8. Out of Scope

- **90-day hard delete worker** — `deleted_at` columns are in place; the cleanup job is a future `cmd/cleanup-worker` binary
- **Profile visibility controls** — all authenticated users can read any profile; access tiers are future work
- **Username validation rules** — min 3, max 30 chars, `binding` tag handles it; regex enforcement (alphanumeric + underscores) is future work
