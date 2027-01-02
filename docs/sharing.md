# Following and sharing

Drivers can follow each other and open each other's sessions. Nothing is shared
until a driver chooses to.

## Who can open a session

Someone other than its driver can open a session when all of these hold:

1. It is finished, and neither it nor either account has been deleted.
2. Neither driver has blocked the other.
3. Either it was shared with them by name, or they opened its link, or its `visibility` is `profile` and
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

## Links

A driver can make a link to one of their finished sessions. It looks like
`https://perseus-b1d4c.web.app/s/<token>`, and anyone who has it can open the
session, whatever the session's visibility says.

* **The token is the permission.** It is 128 random bits. A session has one link
  at a time, and asking again returns the same one with a new picture.
* **Opening it needs the app and an account.** `POST /shared/links/{token}` adds
  a row to `session_shares` marked `via_link`. From then on every rule above
  applies, so a viewer is read only and a free drive's ends stay hidden. These
  rows don't count towards the 50 drivers a session can be shared with by name,
  and the driver is told how many there are and not who.
* **Stopping it takes everything back.** The link leads nowhere, and everyone it
  let in loses the session. Those it was shared with by name keep it. Making a
  new link afterwards makes a new token.
* **A blocked driver gets the answer a dead link gives.** So does everybody once
  the session or the account is deleted, and the picture is deleted at once.

`GET /s/{token}` is the one page people without an account can open. It shows
the picture the app drew, the name of the track and the best lap, and a button
that opens the app. It never names the driver, runs no script, sets no cookie
and asks search engines to stay away. The app sends the picture, and it is
decoded and encoded again like a profile photo.

Orion's website (`firebase.json` in that repository) sends `/s/` on to this
service, and keeps an answer for up to a minute. So a stopped link can show its
page for a minute longer, though it stops opening the session at once. A chat
keeps the preview it has already shown; nothing can take that back.

The address comes from `LINK_BASE_URL`, which the deploy workflow sets. Without
it in production no link can be made. Moving to another address means keeping
the old one working for the links already sent.

## Finding drivers

A public profile is found by how its username starts, from three characters. A
private one is only found by its whole username. Usernames can no longer differ
only by upper and lower case.

## What this does not do

The rules are in the API, and not Postgres row-level security. The API and the
migrations share one database user that owns every table, and Postgres doesn't
apply row policies to an owner. Giving the API its own restricted user comes
first; see "One database user" in [deploy-gcp.md](deploy-gcp.md).
