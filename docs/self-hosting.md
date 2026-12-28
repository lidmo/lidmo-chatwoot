# Self-hosting lidmo-chatwoot

One deployment bridges **one** Chatwoot inbox to **one** Lidmo WhatsApp asset.
Run a separate deployment per inbox.

## Prerequisites

- A host with Docker + the Compose plugin.
- A domain name with a DNS **A record** pointing at the host (needed for the
  bundled Caddy to get a TLS certificate). Skip if you front the service with
  your own reverse proxy.
- From Lidmo: the BSP base URL, an **API key**, and the WhatsApp
  `phone_number_id` (the asset `from`).
- From Chatwoot: the base URL, the numeric **account id**, and an **admin API
  access token**.

Webhooks from both the Lidmo relay and the Chatwoot account are delivered to
this service, so it must be reachable at a public **https** URL.

**Host clock must be NTP-synced.** The Lidmo relay signs each webhook with a
timestamp (`X-Lidmo-Signature: t=<ts>,v1=<hex>`), and this connector rejects
signatures outside a **300-second (5 minute) freshness window**. If the host
clock drifts more than 300 s from real time, valid relay webhooks are rejected
with `401` and deliveries fail. Keep the host clock synchronized with NTP (for
example `systemd-timesyncd`, `chrony`, `ntpd`, or your platform's clock sync)
and verify it with `timedatectl status` (`System clock synchronized: yes`).

## 1. Configure

```bash
cp .env.example .env
```

Fill in everything **except** the four values that provisioning produces
(`CHATWOOT_INBOX_IDENTIFIER`, `CHATWOOT_INBOX_ID`, `CHATWOOT_WEBHOOK_SECRET`,
`LIDMO_WEBHOOK_SECRET`) — leave those at their placeholders for now. Set
`PUBLIC_BASE_URL` to the external https URL, and `PUBLIC_DOMAIN` to the bare
host of that URL (only used by the bundled Caddy).

## 2. Provision the inbox (one-shot)

This creates the Chatwoot API inbox + its signed account webhook, and registers
the Lidmo relay webhook endpoint. It reads `CHATWOOT_API_TOKEN` and
`LIDMO_API_KEY` from `.env`, and writes the four generated values to a `0600`
file you then copy into `.env`.

```bash
mkdir -p out
docker compose run --rm -v "$PWD/out:/out" --entrypoint /provision connector \
  -chatwoot-base-url "$CHATWOOT_BASE_URL" \
  -account-id "$CHATWOOT_ACCOUNT_ID" \
  -inbox-name "Lidmo WhatsApp" \
  -lidmo-base-url "$LIDMO_BASE_URL" \
  -asset-from "$LIDMO_ASSET_FROM" \
  -public-base-url "$PUBLIC_BASE_URL" \
  -env-out /out/provision.env
```

(Expand the `$...` yourself, or `set -a; . ./.env; set +a` first.) It prints the
inbox ids and the two webhook URLs; the secrets go only to `out/provision.env`.
Copy the four lines from `out/provision.env` into `.env`, then delete the file:

```bash
cat out/provision.env   # CHATWOOT_INBOX_IDENTIFIER / CHATWOOT_INBOX_ID / *_WEBHOOK_SECRET
# ...merge those four lines into .env...
rm out/provision.env
```

Re-running provision against the same `-env-out` path fails on purpose (the
relay signing secret is shown only once); remove the file to retry, knowing a
prior run may have already created the Chatwoot inbox/webhook.

## 3. Start

**Turnkey TLS** (bundled Caddy gets a Let's Encrypt cert for `PUBLIC_DOMAIN`):

```bash
docker compose --profile tls up -d
```

**Bring your own reverse proxy** (no Caddy; service published on loopback):

```bash
docker compose -f docker-compose.yml -f docker-compose.byo.yml up -d
```

Then point your proxy at `http://127.0.0.1:8080` and make sure
`PUBLIC_BASE_URL` matches the external https URL it serves.

## 4. Verify

```bash
curl -fsS https://YOUR_DOMAIN/healthz && echo ok
docker compose logs -f connector
```

## 5. Pre-production smoke test (do this once, on the first real inbox)

Three facts about the live Chatwoot/Meta APIs could not be verified without a
live instance. Confirm them end to end before trusting the deployment:

1. **Chatwoot webhook signature.** Send a reply from a Chatwoot agent in this
   inbox. It should arrive on WhatsApp. If the connector logs reject the
   Chatwoot webhook with a signature error (401), the account-webhook signing
   scheme differs from what the connector expects
   (`sha256=HMAC(secret, "{X-Chatwoot-Timestamp}.{body}")`).
2. **Recipient (`to`).** Confirm that agent reply reaches the correct WhatsApp
   number — the connector takes `to` from the Chatwoot contact `source_id`.
3. **24h-window note.** On the first inbound-then-reply within the session
   window, a private note about the 24h window should appear on the
   conversation. If messaging works but the note never appears, the
   conversation-id namespace differs between inbound and the webhook (non-fatal;
   the error-131047 reinforcement path still works).

## Updating

```bash
docker compose pull && docker compose --profile tls up -d
```

## v1 limits

See the "v1 limits" section of the [README](../README.md).
