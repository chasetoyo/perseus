# EMQX Local Dev Setup

## One-time: extract the Firebase service account public key

EMQX verifies JWT signatures using the RSA public key from the Firebase service account.
Run this once and commit the result (it is a public key — no secrets).

```bash
jq -r '.private_key' /path/to/firebase-service-account.json \
  | openssl pkey -pubout \
  > deploy/emqx/jwt_public_key.pem
```

The `jwt_public_key.pem` file is mounted into the EMQX container at
`/opt/emqx/etc/jwt_public_key.pem`.

## Dashboard

http://localhost:18083

EMQX ships with the dashboard login `admin` / `public`. Do not keep it:

- Set your own password when you start the container, with
  `-e EMQX_DASHBOARD__DEFAULT_PASSWORD='<strong password>'`. This applies only on
  first start; for an existing data dir, change it in the dashboard or with
  `emqx ctl admins passwd admin '<strong password>'`.
- Publish the dashboard port on loopback only: `-p 127.0.0.1:18083:18083`, never
  `-p 18083:18083`. Do not expose 18083 on any deployed host.

## Topic structure

```
orion/{mqttUserID}/sessions/{sessionID}/samples
orion/{mqttUserID}/sessions/{sessionID}/events
```

`mqttUserID` is the `user_id` returned by `GET /api/v1/mqtt/credentials`.
