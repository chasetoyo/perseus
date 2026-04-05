# EMQX Local Dev Setup

## One-time: extract the Firebase service account public key

EMQX verifies JWT signatures using the RSA public key from the Firebase service account.
Run this once and commit the result (it is a public key — no secrets).

```bash
cat /path/to/firebase-service-account.json \
  | jq -r '.private_key' \
  | openssl rsa -pubout \
  > deploy/emqx/jwt_public_key.pem
```

The `jwt_public_key.pem` file is mounted into the EMQX container at
`/opt/emqx/etc/jwt_public_key.pem`.

## Dashboard

http://localhost:18083 — default credentials: `admin` / `public`

## Topic structure

```
orion/{mqttUserID}/sessions/{sessionID}/samples
orion/{mqttUserID}/sessions/{sessionID}/events
```

`mqttUserID` is the `user_id` returned by `GET /api/v1/mqtt/credentials`.
