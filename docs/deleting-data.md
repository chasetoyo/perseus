# Deleting data

Deleting has two stages. A request marks the data as deleted, which hides it at
once. The hourly job run erases it for good 28 days later (`ErasureService`).
Orion's privacy policy promises 30 days, so two are spare.

| What | When it is erased |
|---|---|
| Session | 28 days after it was deleted, with its laps, samples and analysis |
| Driver's own track, or vehicle | 28 days after, unless a session the driver kept still uses it. Then once that session is erased |
| Account | 28 days after, with everything held with it. Its sessions go first, up to 50 an hour |
| Problem report | 90 days after it was sent, or with the account |
| Device, layout, profile photo | At once |

Tracks in the built-in catalog are never erased.

Anyone a session or profile was shared with loses it as soon as it is deleted.
Deleting an account also ends its follows, shares and blocks at once. Blocks
other drivers placed on it stay until it is erased. See [sharing.md](sharing.md).

Deleting an account also removes its Firebase sign-in at once. If Firebase
refuses, the request still succeeds, and the job tries again before it erases
the account. Signing up again makes a new account with nothing in it.

Backups keep erased data for 30 more days. **After restoring one, run the job**
(`gcloud scheduler jobs run perseus-jobs-sweeper --location us-west1`), and
delete again whatever was deleted since that backup was taken.

## Before the first deploy

The first run erases everything deleted more than 28 days ago, and only a backup
can bring it back. This shows how much that is:

```sql
SELECT 'sessions' AS what, count(*) FROM sessions
 WHERE deleted AND COALESCE(deleted_at, updated_at) < now() - interval '28 days'
UNION ALL SELECT 'own tracks', count(*) FROM tracks
 WHERE deleted AND NOT official AND user_id IS NOT NULL
   AND COALESCE(deleted_at, updated_at) < now() - interval '28 days'
UNION ALL SELECT 'accounts', count(*) FROM users
 WHERE deleted AND COALESCE(deleted_at, updated_at) < now() - interval '28 days';
```

Accounts deleted in the app before it called this API lost only their sign-in, so
their data isn't marked as deleted. An admin has to delete those with
`DELETE /api/v1/users/{id}`.
