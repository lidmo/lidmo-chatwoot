# Deploy self-host — lidmo-chatwoot (design)

**Data:** 2026-12-19 · **Status:** proposto (aguardando aprovação)

## Intenção e porquê

Entregar um pacote **turnkey self-host**: o cliente (ou a Lídmo) sobe **um
conector por inbox do Chatwoot** com o mínimo de passos. Coerente com a
estratégia de canais open source self-hosted (repo público, Apache-2.0).

## Decisões (já tomadas com o usuário)

- **Modelo operacional:** cliente self-host (não Lídmo-hospedado/Azure).
- **TLS/ingress:** documentar os dois — compose padrão com **Caddy embutido**
  (HTTPS automático via Let's Encrypt a partir de um domínio no `.env`) e uma
  seção do guia para quem já tem ingress próprio desligar o Caddy.
- **Imagem:** **publicar no GHCR** (`ghcr.io/lidmo/lidmo-chatwoot`) via CI; o
  compose faz `pull`, sem build no cliente.

## Entregáveis

1. **Imagem com os dois binários.** Hoje o Dockerfile builda só
   `cmd/lidmo-chatwoot`. Adicionar `cmd/provision` à imagem (`/provision`),
   mantendo `ENTRYPOINT ["/lidmo-chatwoot"]`. Provisionamento roda como
   one-shot: `docker compose run --rm --entrypoint /provision connector …`.

2. **CI de release** (`.github/workflows/release.yml`): em tag `v*`, build
   multi-arch (amd64/arm64) e push para `ghcr.io/lidmo/lidmo-chatwoot`
   (`docker/login-action` com `GITHUB_TOKEN`, `packages: write`;
   `docker/build-push-action`). Tags `:vX.Y.Z` e `:latest`.

3. **`docker-compose.yml`:**
   - `connector`: `image: ghcr.io/lidmo/lidmo-chatwoot:latest`, `env_file: .env`,
     volume nomeado `lidmo_data:/data`, `restart: unless-stopped`. Sem porta no
     host por padrão (o Caddy acessa via rede interna).
   - `caddy` (perfil `tls`, ligado por padrão): `image: caddy:2`, portas 80/443,
     volumes `caddy_data`/`caddy_config`, monta um `Caddyfile`, reverse-proxy do
     domínio → `connector:8080`.
   - **BYO ingress:** `docker compose --profile "" up` (ou um override) sobe só o
     `connector` publicando 8080; o proxy do cliente termina TLS. Nesse modo o
     `PUBLIC_BASE_URL` precisa bater com a URL externa.

4. **`Caddyfile`:** `{$PUBLIC_DOMAIN} { reverse_proxy connector:8080 }`.

5. **`.env.example`:** acrescentar `PUBLIC_DOMAIN` (usado pelo Caddy).
   `PUBLIC_BASE_URL` já existe.

6. **Guia de self-host** (`docs/self-hosting.md`, linkado no README):
   pré-requisitos (Docker, domínio + registro DNS A, API key da Lídmo, admin
   token do Chatwoot), passos (preencher `.env` → rodar `provision` one-shot →
   subir → verificar `/healthz`), o **smoke-test dos 3 blockers de
   pré-produção** (assinatura do webhook do Chatwoot, `source_id`, namespace do
   conversation id), e a variante BYO-ingress.

## Não-objetivos

Manifests Kubernetes; deploy Lídmo-hospedado (Azure); multi-tenant; registry
que não seja o GHCR.

## Calls do agente (itens menores decididos por mim)

- Multi-arch no release (amd64+arm64) para cobrir VPS ARM comuns.
- Volume **nomeado** (não bind-mount) para o `/data` do bbolt.
- `provision` via `--entrypoint` numa única imagem (sem segunda imagem).
