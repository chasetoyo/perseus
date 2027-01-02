# Following and sharing

Drivers can follow each other and open each other's sessions. Nothing is shared
until a driver chooses to.

## Who can open a session

Someone other than its driver can open a session when all of these hold:

1. It is finished, and neither it nor either account has been deleted.
2. Neither driver has blocked the other.
3. Either it was shared with them by name, or its `visibility` is `profile` and
   they can see the profile: it is public, or they follow it and were accepted.

That rule is one piece of SQL, `viewableSession` in
`internal/repository/sharing_repository.go`. Every list, total and read of
another driver's sessions uses it, on every request, so access that is taken
away ends at the next request.

| Setting | Starts as | Other value |
|---|---|---|
| Profile | `private`: followers the driver accepted | `public`: any signed-in driver |
| Session | `profile`: whoever can see the profile | `private`: nobody, except by name |
| Free drive | `private` | `profile` |

Turning a profile public accepts the requests still waiting.

## What a viewer gets

* **Read only.** Another driver's sessions are served from `/shared/sessions`,
  which has no route that changes one. The routes under `/sessions` still check
  ownership, and answer 404 to everyone else.
* **The same answer for "no" and "not there".** Both are 404.
* **No more than a viewer needs.** `SharedSession` and `DriverCard` are separate
  models with their own short lists of fields, and a test fails if a field is
  added. Not sent: email, sign-in id, car, paired devices, upload id, personal
  bests, and the lap Pace was scored against, since that can be from a session
  that isn't shared.
* **A private profile shows a username and a short name** ("Alex R.") to someone
  who isn't following it. No photo and no totals.
* **Totals add up only what the viewer can open.**
* **A shared free drive leaves out about half a mile of road around where it
  started and ended.** The hidden area is centered on a grid point near the spot
  and not on the spot, so its edge doesn't give the address away.

## Finding drivers

A public profile is found by how its username starts, from three characters. A
private one is only found by its whole username. Usernames can no longer differ
only by upper and lower case.

## What this does not do

The rules are in the API, and not Postgres row-level security. The API and the
migrations share one database user that owns every table, and Postgres doesn't
apply row policies to an owner. Giving the API its own restricted user comes
first; see "One database user" in [deploy-gcp.md](deploy-gcp.md).
