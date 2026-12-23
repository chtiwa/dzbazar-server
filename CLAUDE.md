# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
# Run with hot reload (development)
air

# Build
go build -o ./tmp/main.exe .

# Run directly
go run .

# Add a dependency
go get <package>
go mod tidy

# New schema migration
goose -dir migrate/migrations create <name> sql
# edit the generated file's -- +goose Up / -- +goose Down, then just boot the app — Migrate() runs it
```

Tests are pure-logic table tests with no DB or HTTP — see
`controllers/deliveryRate_logic_test.go` and `services/orders_pricing_test.go`
for the shape. Run them with `go test ./...`. Handlers that touch the DB are
verified manually against the dev database (see `.claude/skills/run-server`),
not with a test harness.

## Architecture

Go REST API using **Gin** (HTTP router) + **GORM** (ORM) + **PostgreSQL**. Entry point is `main.go`.

### Startup sequence (`main.go` → `init()`)
1. Load `.env` via `godotenv`
2. Load static carrier reference data into memory (`initializers.InitStaticData` — Osen/ZR municipality/territory JSON only; wilayas moved to Postgres, see below)
3. Connect to PostgreSQL (`initializers.DB`)
4. Initialize Backblaze B2 S3-compatible client (`initializers.S3Client`)
5. Connect to Redis (`initializers.RedisClient`)
6. Run versioned SQL migrations (`migrate/migrate.go`, via `goose`) from `migrate/migrations/`, embedded into the binary. `00001_baseline.sql` is a `pg_dump --schema-only` snapshot of the schema as GORM `AutoMigrate` had left it — new schema changes are new numbered `.sql` files from here on, not AutoMigrate or ad-hoc `Exec` calls
7. Warm the wilaya cache from the DB (`services.GetWilayas`) — must run after step 6, since the `wilayas` table is created/seeded by migration `00019_wilayas_table.sql`
8. Register all routes and start the server on the port from `$PORT` (default `:8080`)

### Request lifecycle
- All shop-scoped routes follow the pattern `/api/v1/shops/:shopId/<resource>`
- `middleware.RequireAuthentication` — validates JWT from `AccessToken` cookie, auto-rotates using `RefreshToken` cookie if expired, sets `user` and `role` in gin context
- `middleware.RequireShopAccess("Owner")` — checks `X-Shop-ID` header against `shop_members` table, enforces role

### Multi-tenancy model
A `User` can belong to multiple `Shop`s via `ShopMember` (with a `role`: `owner` | `moderator` | `confirmation`). The active shop is communicated on every request via the `X-Shop-ID` header set by the frontend after login.

### Key domain relationships
- `Shop` → `Product` → `Variant` → `VariantItem`; `Product` → `ProductVariantCombination` (flattened SKU rows linking back to `VariantItem` via `Option1ID/2ID/3ID`)
- `Order` → `OrderItem` → `ProductVariantCombination` (FK is `OnDelete:RESTRICT` — never delete a combination that has orders)
- `Order` → `Client` (upserted by phone number per shop on order creation)
- `Shop` → `DeliveryCompany` (per-shop credentials) → `AvailableDeliveryCompany` (global admin-managed list with name, URL, image)
- `Shop` → `DeliveryRate` (one row per wilaya, seeded at shop creation from the `wilayas` table — `services.GetWilayas`, in-memory cached, invalidated on super-admin edits via `services.InvalidateWilayaCache`)
- `Shop` → `Pixel` (Facebook/TikTok conversion tracking pixels)
- `Shop` → `Bureau` (one stopdesk desk name per wilaya, seeded at shop creation from the `wilayas` table exactly like `DeliveryRate`, and backfilled for pre-existing shops by `00036_bureaux_table.sql`. Not carrier-linked — the carrier is chosen later at ship time, so one list serves all of them. `Client.StopdeskPoint` stays a plain string with no FK, so deleting a bureau never touches past orders)

### Confirmatrice auto-assign eligibility
`services.EligibleConfirmatrices` (used by `AutoAssignOrder` and the stale-order `ReassignStaleOrders` sweep) picks active `confirmation` members whose `confirmatrice_products` scope covers an order's products. A member with **no scope rows covers every product**; once any rows exist it's an allow-list. History: it used to be an inner `JOIN`, so a newly added confirmatrice (no rows) was never eligible and orders silently stayed unassigned (fixed 2026-12-23, `f181c08`; verified by build only, not against real orders). If auto-assign "does nothing", check in order: `shops.auto_assign_enabled`, `shop_members.active`, role = `confirmation`, scope rows, and that the order isn't `is_hidden` (hidden orders are skipped).

### Product variant update constraint
When updating variants/combinations on a product, the order matters:
1. Null out `option1_id/2/3` on existing combinations first (FK to `variant_items`)
2. Delete variants (cascades to `variant_items`)
3. Recreate variants and items
4. Upsert combinations by SKU — update existing, create new, retire removed ones (set `quantity=0` if referenced by orders, hard-delete otherwise)

### Image storage
All images upload to Backblaze B2 via the AWS S3-compatible SDK. The upload helper pattern (content-type sniff → seek reset → `PutObject`) is consistent across shops, products, and delivery companies. Public URL is constructed from `B2_PUBLIC_BASE_URL` env var if set, otherwise falls back to the standard B2 URL format.

### Async post-order tasks
After a successful order creation, a goroutine fires email notification (Resend), Facebook CAPI purchase event, and a WebSocket broadcast to connected dashboard clients. It has a `recover()` guard and re-fetches the full order from DB before processing.

### Environment variables required
`DB_URI`, `JWT_SECRET`, `APP_ENV`, `B2_BUCKET_NAME`, `B2_REGION`, `B2_PUBLIC_BASE_URL`, `B2_KEY_ID`, `B2_APP_KEY`, `B2_ENDPOINT`, `REDIS_URL`, `RESEND_API_KEY`, `FACEBOOK_TEST_CODE` (dev only)

Carrier credentials (Osen Express, Leopard Express, ZR Express, Anderson/Ecotrack) are per-shop `DeliveryCompany` rows, with a per-shop `IsActive` toggle (migration 00039) that pauses a carrier as a ship target without deleting its stored token.

### Post-deploy: flush stale orders:list cache (one-time, after the User JSON-tag fix)
`models.User.Password`/`EmailOTP`/`EmailOTPExpiresAt` used to be serialized into
JSON (no `json:"-"`), and `orders:list:default:<shopID>` Redis entries
(`ordersListCacheKey`, 15min TTL) embed the full preloaded
`AssignedMember.User`. After deploying the `json:"-"` fix, any cache entry
written before the deploy still has the old plaintext fields baked in until
it naturally expires (worst case 15 minutes post-deploy). If that's not
acceptable, run once against prod Redis: `redis-cli --scan --pattern
"orders:list:*" | xargs redis-cli del`.

### Backups & restore (owner must confirm the TODO lines)
One Railway Postgres holds every merchant's orders + customer PII. No backup tooling lives in the repo.
- **Primary:** Railway Postgres backups + PITR, enabled 2026-11-15 (owner-confirmed). Retention per Railway docs: scheduled snapshots daily 6d / weekly 1mo / monthly 3mo; PITR ~4 weeks (last 4 weekly full backups + WAL). Window starts at first base backup after enabling. Wiping the volume deletes its backups, so keep a periodic off-Railway `pg_dump` (below) as the only copy that survives losing the project.
- **Off-Railway copy (recommended even with PITR)** — weekly `pg_dump` to B2 (run as a Railway cron service with `postgresql-client` + `awscli`; reuse the `B2_*` vars, use a *separate private* bucket, never the public image bucket):
  `pg_dump "$DB_URI" -Fc | aws s3 cp - "s3://$B2_BACKUP_BUCKET/dz-$(date +%F).dump" --endpoint-url "$B2_ENDPOINT"`
  Add a B2 lifecycle rule (e.g. keep 8 weeks). Add `B2_BACKUP_BUCKET` to `.env.example` when this is wired.
- **Restore drill** (do once before taking money, then each quarter): create a scratch Railway Postgres → `pg_restore --no-owner -d "$SCRATCH_URI" file.dump` (or Railway's restore-to-new-service for PITR) → check `SELECT count(*) FROM orders` and the newest `created_at` against prod → delete the scratch DB. Goose migration table restores with the dump, so the server boots against it unchanged. Last drill: none yet (skipped 2026-11-15 by owner decision) — backups are unverified until one restore succeeds.
