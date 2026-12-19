# lidmo-chatwoot

[![CI](https://github.com/lidmo/lidmo-chatwoot/actions/workflows/ci.yml/badge.svg)](https://github.com/lidmo/lidmo-chatwoot/actions/workflows/ci.yml)

Single-tenant bridge between a Lidmo BSP WhatsApp asset and one Chatwoot API inbox.
Inbound WhatsApp messages (Lidmo relay webhook) become Chatwoot messages; agent replies
(Chatwoot account webhook) are sent through the Lidmo `/v1/messages` API; delivery
statuses are mirrored back.

Binaries: `cmd/lidmo-chatwoot` (the service) and `cmd/provision` (one-shot onboarding).

**Deploying it?** See [docs/self-hosting.md](docs/self-hosting.md) for the
single-tenant Docker Compose walkthrough (bundled-TLS or bring-your-own proxy).

## Configuration (environment)

| Variable | Required | Secret | Default | Notes |
|---|---|---|---|---|
| `LIDMO_BASE_URL` | yes | no | - | Lidmo BSP base URL, absolute https |
| `LIDMO_API_KEY` | yes | yes | - | API key minted in the Lidmo console |
| `LIDMO_ASSET_FROM` | yes | no | - | WhatsApp `phone_number_id`; used as `from` and asset filter |
| `LIDMO_WEBHOOK_SECRET` | yes | yes | - | Relay WebhookEndpoint signing secret (printed by provision) |
| `CHATWOOT_BASE_URL` | yes | no | - | Chatwoot base URL, absolute https |
| `CHATWOOT_ACCOUNT_ID` | yes | no | - | Integer > 0 |
| `CHATWOOT_INBOX_IDENTIFIER` | yes | no | - | Inbox identifier string (printed by provision) |
| `CHATWOOT_INBOX_ID` | yes | no | - | Numeric inbox id, integer > 0. Outbound events from any other inbox are ignored |
| `CHATWOOT_API_TOKEN` | yes | yes | - | Chatwoot admin API access token |
| `CHATWOOT_WEBHOOK_SECRET` | yes | yes | - | Chatwoot account webhook secret (printed by provision) |
| `PUBLIC_BASE_URL` | yes | no | - | Public https URL of this service, no trailing slash |
| `PORT` | no | no | `8080` | Listen port (1-65535) |
| `STORE_PATH` | no | no | `lidmo-chatwoot.db` | bbolt file; the Docker image sets `/data/lidmo-chatwoot.db` (volume `/data`) |

The `provision` command reads only `CHATWOOT_API_TOKEN` and `LIDMO_API_KEY` from the
environment; everything else is a flag (see below). A copy-ready list is in `.env.example`.

## Onboarding

1. In the Lidmo console, mint a lidmo-bsp API key and note the WhatsApp asset's `phone_number_id`.
2. In Chatwoot, create an admin API access token.
3. Run provision:

   ```sh
   export CHATWOOT_API_TOKEN=... LIDMO_API_KEY=...
   go run ./cmd/provision \
     -chatwoot-base-url https://chatwoot.example.com -account-id 1 \
     -inbox-name "WhatsApp" \
     -lidmo-base-url https://bsp.example.com -asset-from <phone_number_id> \
     -public-base-url https://connector.example.com \
     [-env-out lidmo-chatwoot.provision.env]
   ```

   It creates the Chatwoot API inbox and the account webhook (`<public>/webhooks/chatwoot`),
   registers the Lidmo relay WebhookEndpoint (`<public>/webhooks/lidmo`), prints the
   `inbox_identifier`, the numeric `inbox_id` and both webhook URLs, and writes the signing
   secrets to a new 0600 env file (it refuses to overwrite an existing one; the relay secret is shown once).
4. Copy `CHATWOOT_INBOX_IDENTIFIER`, `CHATWOOT_INBOX_ID`, `CHATWOOT_WEBHOOK_SECRET` and
   `LIDMO_WEBHOOK_SECRET` from that file into the service environment, together with
   `CHATWOOT_API_TOKEN`, `LIDMO_API_KEY` and the remaining variables. Delete the file.
5. Run the service: `go run ./cmd/lidmo-chatwoot`, or the container:

   ```sh
   docker build -t lidmo-chatwoot .
   docker run --env-file .env -p 8080:8080 -v lidmo-chatwoot-data:/data lidmo-chatwoot
   ```

   Docker env files take no inline comments and values must be bare (`.env.example` follows this). The `-p` mapping and `EXPOSE` reflect the default `PORT` (8080); if you change `PORT`, change the mapping to match.

Endpoints: `POST /webhooks/lidmo`, `POST /webhooks/chatwoot`, `GET /healthz`.

## v1 limits

- Single-tenant: one deployment per Chatwoot inbox / WhatsApp asset.
- The WhatsApp recipient (`to`) is taken from the Chatwoot contact `source_id` and is not independently verified (including BSUID-only contacts).
- The 24h-window note is a local approximation, tracked from the last inbound message, not Meta's authoritative session state; it is reinforced when a send fails with error 131047.
- The Chatwoot account webhook delivers events for all inboxes; the connector processes only the one in `CHATWOOT_INBOX_ID`.
- One attachment per message.
- Audio captions are dropped.

## License

Apache License 2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE). Copyright 2026 Lídmo.
