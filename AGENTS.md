# lidmo-chatwoot — Contexto do Repositório

> Conector standalone **single-tenant** entre um ativo WhatsApp do `lidmo-bsp` e
> uma inbox API do **Chatwoot** (Go, Apache-2.0, `bbolt`). **Zero mudança no
> `lidmo-bsp`.**

## Estado real (2026-12-22)

- Repo `github.com/lidmo/lidmo-chatwoot`, **`main`, tag `v0.1.0`**.
- CI em `.github/workflows/ci.yml` e workflow de release GHCR em
  `.github/workflows/release.yml` (`ghcr.io/lidmo/lidmo-chatwoot`).
- Pacote self-host (Docker Compose, Caddy e passo a passo):
  `docs/self-hosting.md`.

## Arquitetura e contrato com o `lidmo-bsp`

- Binários: `cmd/lidmo-chatwoot` (serviço) e `cmd/provision` (onboarding
  one-shot que cria inbox/webhook no Chatwoot e `WebhookEndpoint` no BSP).
- Endpoints: `POST /webhooks/lidmo`, `POST /webhooks/chatwoot`, `GET /healthz`.
- Superfície BSP consumida: Relay assinado, `POST /v1/messages` (`from` +
  `client_reference`) e `/v1/media`.
- Isolamento: webhook de account do Chatwoot filtrado estritamente por
  `CHATWOOT_INBOX_ID`. Store local em `bbolt` (`STORE_PATH`).

## Blockers / limites v1 (validar no 1º onboarding real)

- **Esquema HMAC** do webhook do Chatwoot ainda precisa de smoke test real.
- 1 attachment por mensagem; caption de áudio descartado.
- Nota de janela 24h por rastreio local, reforçada no erro Meta `131047`.
- Destinatário (`to`) vem do `source_id` do contato no Chatwoot.

## Manutenção

- Após validar o 1º onboarding ou lançar nova tag, atualize
  `../lidmo-bsp/docs/delivery-plan.md` (§14) e
  `../lidmo-bsp/docs/integration-channels-map.md`.
- `CLAUDE.md` contém apenas `@AGENTS.md`; edite sempre este arquivo.
