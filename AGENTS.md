# AGENTS.md

Detailed context for AI agents (and humans skim-reading) working on this codebase.

## What This Project Is

A **Mattermost plugin** that lets a system administrator delegate management of Custom Profile Attribute (CPA) fields to specific non-admin users. Those users — "attribute owners" — get a dedicated workspace where they can create, edit, and delete the attributes they own, and grant other users assignment-only rights ("delegates") on individual attributes.

This is **not** a starter template anymore. It is a working plugin with a fixed responsibility surface: delegated management of CPA fields and their per-user values, no external data sources, no scheduled sync jobs.

**Plugin ID:** `com.mattermost.delegated-attribute-manager`
**Min Mattermost version:** `11.6.0` (the protected-attr access-control layer must be present server-side)
**Languages:** Go 1.24+ (server), TypeScript/React (webapp)

## Three Roles

|Role|Set by|Can do|
|---|---|---|
|**System admin**|n/a|Promotes/demotes attribute owners via System Console. Cannot edit a plugin-managed attribute through System Console because the field is `protected=true` server-side.|
|**Attribute owner**|System admin (KV-persisted)|Creates / edits / deletes attributes they own. Adds or removes delegates on those attributes. Assigns values to any user for attributes they own.|
|**Delegate**|Attribute owner (per-attribute)|Assigns values to any user **for the specific attributes they were delegated to**. Cannot change the attribute schema.|

Authorization is layered: every endpoint runs through `requireSession`, mutating endpoints layer on `requireSystemAdmin`, `ownerOnly`, or `requireFieldOwner`, and the canonical Mattermost protected-attr check (`PropertyAccessService.checkFieldWriteAccess`) is the last line of defense at the server layer.

## Architecture

```text
                    System Console
                          │
              ┌───────────┴───────────┐
              ▼                       ▼
    Attribute Owners list       Plugin admin pages
    (KV-store, CAS-backed)
              │
              │ promotes
              ▼
   ┌──────────────────────────┐
   │  Attribute Owner UI       │
   │  /delegated-attributes    │
   │                           │
   │  - Create CPA fields      │ ─────► Mattermost CPA store
   │  - Manage delegates        │       (Property* APIs, fields stamped
   │  - Assign per-user values  │        protected=true + source_plugin_id)
   │                           │
   └──────────────────────────┘

   Plugin KV state (one key per concern, all written via CAS):
   - "attribute_owners" : []userID
   - "attributes"       : []{ field_id, owner_user_id, delegates }
```

There is **no background job**. Everything is request-driven. The only background work is a one-shot `repairAttributeProtection` migration on activation that ensures every plugin-tracked CPA field has `attrs.protected = true` and `attrs.source_plugin_id = manifest.Id`.

## Package Layout

```text
server/
├── main.go              plugin.ClientMain entry
├── manifest.go          auto-generated from plugin.json
├── plugin.go            Plugin struct, lifecycle hooks, api.Deps impl, WS publishers
├── repair.go            self-healing protected-attr migration (runs on OnActivate)
├── errors.go            safeAppErr (typed-nil normalizer for pluginapi error returns)
├── configuration.go     plugin configuration (currently empty placeholder)
│
├── cpa/                 Custom Profile Attribute helpers (depend on `model` only)
│   ├── field.go         SanitizeOwnerSubmission, SanitizeOwnerPatch, ToRPCSafePropertyField
│   └── field_test.go
│
├── store/               KV-backed persistence with CAS (SetAtomicWithRetries)
│   ├── store.go         dedupSorted helper
│   ├── owners.go        OwnersStore: List, Contains, Add, Remove
│   ├── attributes.go    AttributesStore + Record: ListAll, Get, Mutate, Add,
│   │                    Remove, AddDelegate, RemoveDelegate, HasAnyDelegation
│   ├── store_test.go    in-memory KV with real CAS semantics
│   ├── owners_test.go
│   └── attributes_test.go
│
└── api/                 HTTP layer (gorilla/mux)
    ├── api.go           API struct + routes()
    ├── deps.go          Deps interface (the api package's contract with the rest of the plugin)
    ├── middleware.go    recoverPanic, limitBody (1 MiB cap),
    │                    requireSession, rateLimit, requireSystemAdmin,
    │                    requireFieldOwner, ownerOnly
    ├── ratelimit.go     per-user token bucket (5 req/s, burst 10)
    ├── audit.go         Auditor wrapping plugin.MakeAuditRecord +
    │                    p.API.LogAuditRec; AuditEvent* / AuditObject* constants
    ├── response.go      writeJSON + hardening headers
    ├── context.go       caller-id / attribute-record / *plugin.Context plumbing
    ├── errors.go        safeErr + sentinel errors used in audit Fail paths
    ├── owners.go        owner CRUD handlers (admin-only)
    ├── attributes.go    attribute CRUD + delegate handlers
    ├── values.go        per-user CPA value GET/PATCH handlers
    └── *_test.go        full unit-test coverage of the security-critical paths

webapp/
└── src/
    ├── index.tsx                                Plugin registration + product
    │                                            switcher gating (cached in localStorage
    │                                            so refreshes don't redirect to /error)
    ├── api/client.ts                            Typed fetch client for the plugin API
    │                                            and a few Mattermost public endpoints
    ├── components/
    │   ├── attribute_owners_setting/            System Console "Attribute Owners" picker
    │   └── attribute_manager_page/              The owner/delegate workspace
    │       ├── attribute_manager_page.tsx       Tabs + access guard
    │       ├── attributes_tab.tsx               Table layout for attributes (system_properties-style)
    │       ├── users_tab.tsx                    User list + per-user value editor (system_users-style)
    │       ├── value_editor.tsx                 Type-aware single/multi value input
    │       ├── user_picker.tsx                  Debounced user search
    │       └── attribute_manager_page.scss      Theme-aware styles (uses --center-channel-color-rgb)
    └── types/
```

## Key Files and Their Roles

### Server

|File|Role|
|---|---|
|`server/plugin.go`|Plugin struct + `OnActivate`/`OnDeactivate`. Resolves the CPA group id, builds stores and API, kicks off the protection-repair migration in a goroutine. Implements `api.Deps` (wires `Plugin.LogAuditRec` to `p.API.LogAuditRec`, etc.).|
|`server/repair.go`|One-shot self-healing migration: re-stamps every plugin-tracked CPA field with `protected=true` + `source_plugin_id`. Logged-only on failure.|
|`server/api/api.go`|`API` struct, `routes()` route table. Middleware order: `recoverPanic → limitBody → requireSession → rateLimit`.|
|`server/api/middleware.go`|Six middlewares; the comment block explains each one's threat model and why it's where it is.|
|`server/api/audit.go`|`Auditor` builds canonical `model.AuditRecord` values via `plugin.MakeAuditRecord`. Pattern: `auditRec := a.audit.MakeRecord(r, AuditEventX); defer a.audit.LogRecord(auditRec); ...; auditRec.Success(); auditRec.AddEventResultState(obj)`.|
|`server/api/attributes.go`|All attribute CRUD + delegate handlers. `handleCreateAttribute` is the most subtle path -- it sanitizes admin-only attrs (H-1), creates the upstream field, then persists metadata under a CAS write whose validate callback re-checks owner status (M-5).|
|`server/api/values.go`|Per-user CPA value get/set. Authorization rule: every requested field id must be in the caller's manageable set; one disallowed entry aborts the entire write.|
|`server/api/owners.go`|Admin-only handlers behind `requireSystemAdmin` for promoting/demoting attribute owners.|
|`server/cpa/field.go`|`SanitizeOwnerSubmission` strips `ldap`, `saml`, `managed`, `value_type`, `protected`, `source_plugin_id` from owner-supplied payloads (H-1). `ToRPCSafePropertyField` JSON-roundtrips `attrs` so the gob-encoder can serialize them.|
|`server/store/owners.go`|`OwnersStore`. CAS via `pluginapi.KV.SetAtomicWithRetries` -- the in-process mutex from earlier was removed once CAS landed.|
|`server/store/attributes.go`|`AttributesStore`. `Mutate(fn)` is the CAS primitive; `Add` and `AddDelegate` accept a `validate` callback that runs **inside** the CAS loop so owner-status TOCTOU windows shrink to nothing.|

### Webapp

|File|Role|
|---|---|
|`webapp/src/index.tsx`|Plugin entry: registers System Console custom setting, conditionally registers the product (so refreshing `/delegated-attributes` doesn't bounce to `/error?type=team_not_found`).|
|`webapp/src/api/client.ts`|Typed fetch client for the plugin's `/api/v1/*` and a small wrapper around Mattermost's `/api/v4/users` endpoints.|
|`webapp/src/components/attribute_owners_setting/`|The System Console picker for who counts as an attribute owner. Persists to KV via the plugin API, not via Mattermost's standard config.|
|`webapp/src/components/attribute_manager_page/`|The owner/delegate workspace, accessible from the product switcher when the user has access. Two tabs: Attributes (table + create/edit/delegate panels) and Users (table + per-user value editor).|

## Data Flow Summary

1. **Admin promotes a user** via System Console → Plugins → Delegated Attribute Manager.
   - Webapp POSTs `/api/v1/owners` → admin gate → `OwnersStore.Add` (CAS) → WS event `access_changed` to that user.
2. **Owner opens the workspace** at `/delegated-attributes`.
   - Webapp GETs `/api/v1/me` to learn role; gates UI accordingly.
3. **Owner creates an attribute**:
   - Webapp POSTs `model.CPAField` JSON to `/api/v1/attributes`.
   - Server: `cpa.SanitizeOwnerSubmission` strips admin-only attrs → forces `protected=true` + `source_plugin_id` → `SanitizeAndValidate` → `ValidatePropertyFieldAccessMode` → `Property.CreatePropertyField` → metadata persist with TOCTOU-safe owner re-check.
4. **Owner adds a delegate**:
   - POST `/api/v1/attributes/{id}/delegates` → owner gate → `AttributesStore.AddDelegate` (CAS) → WS event to delegate.
5. **Delegate assigns a value**:
   - PATCH `/api/v1/users/{user_id}/values` with `{field_id: value}` map → manageable-set authorization → per-field `SanitizeAndValidatePropertyValue` → `Property.UpsertPropertyValues`.
6. **Audit**: every state change emits a canonical `model.AuditRecord` through `p.API.LogAuditRec`.

## Code Conventions

- **Error handling:** standard library `errors` and `fmt.Errorf("context: %w", err)`. Wrap pluginapi-returned errors with `safeErr` / `safeAppErr` to defend against the typed-nil `*model.AppError` pattern.
- **Logging:** `p.client.Log.Info/Warn/Error("message", "key", value)` for operational logs; `Auditor.MakeRecord` + `defer LogRecord` for everything security-relevant.
- **CAS writes:** every KV mutation goes through `pluginapi.KVService.SetAtomicWithRetries`. The in-process mutex is gone -- the CAS loop is the serialization point.
- **Authorization-in-CAS:** TOCTOU-sensitive operations (create attribute, add delegate) accept a `validate func() error` that runs inside the CAS callback so owner-status revocations cannot interleave.
- **Sanitize early, re-assert late:** owner-supplied CPA fields are sanitized with `cpa.SanitizeOwnerSubmission` before any other validation, and `protected` / `source_plugin_id` are re-asserted after `cpaField.Patch()` runs in case a future Mattermost server adds new admin-only attrs.
- **Hardening headers:** `writeJSON` always sets `Content-Type: application/json`, `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`, `Pragma: no-cache`.
- **Body limit:** `limitBody` middleware caps every request body at 1 MiB via `http.MaxBytesReader`.
- **Rate limit:** `RateLimiter` token bucket -- 5 req/s, burst 10, per caller id. Buckets are pruned after 10 minutes idle.

## Mattermost API Surface

Used via `pluginapi.Client`:

- `Property.GetPropertyGroup(name)` — resolve CPA group id once at activation
- `Property.GetPropertyField(groupID, fieldID)` — read live schema for response hydration
- `Property.CreatePropertyField(field)` / `UpdatePropertyField(groupID, field)` / `DeletePropertyField(groupID, fieldID)`
- `Property.SearchPropertyValues(groupID, opts)` — read CPA values for a user
- `Property.UpsertPropertyValues([]value)` — bulk write
- `User.Get(userID)` — owner / delegate hydration
- `User.HasPermissionTo(userID, perm)` — system-admin check in `requireSystemAdmin`
- `KV.SetAtomicWithRetries(key, fn)` — CAS for both stores

Used via `p.API` directly (not yet wrapped by pluginapi):

- `p.API.LogAuditRec(rec)` — emit canonical audit record
- `p.API.PublishWebSocketEvent(...)` — `access_changed`, `attributes_changed`, `owner_status_changed`

## Build & Test Commands

```bash
make                    # check-style + test + dist
make test               # Go gotestsum + Node jest
make check-style        # golangci-lint + eslint + type checking
make server             # compile Go binaries only
make webapp             # build webapp bundle only
make dist               # build and create tar.gz bundle
make deploy             # build + deploy to running Mattermost
make watch              # auto-rebuild webapp on changes
make clean              # remove all build artifacts
make install-go-tools   # install golangci-lint, gotestsum
make logs-watch         # tail plugin logs on running server
```

**Environment variables:**

- `MM_DEBUG=1` — debug build (disables optimizations)
- `MM_SERVICESETTINGS_ENABLEDEVELOPER=1` — build for current platform only (faster local iteration)
- `MM_SERVICESETTINGS_SITEURL` — server URL for `make deploy`
- `MM_ADMIN_TOKEN` — admin token for `make deploy`

## Testing

Tests live next to the code they exercise. Naming: `*_test.go`.

- **`server/cpa/`** — pure-function tests for the H-1 sanitizer and the gob-safe roundtrip.
- **`server/store/`** — uses an in-memory KV (`fakeKV` in `store_test.go`) that implements real CAS semantics via `compareAndSet`, so the concurrent tests exercise `SetAtomicWithRetries` end-to-end.
- **`server/api/`** — `testhelpers_test.go` builds a `fakeDeps` backed by the same in-memory KV plus a `loggingAPI` wrapper around `plugintest.API` that swallows variadic log calls and captures emitted `model.AuditRecord` values for assertion.
- Coverage focuses on the security-critical paths: H-1 (admin-attr stripping, both CREATE and PATCH), H-2 (concurrent CAS convergence), M-1 (oversize body), M-3 (rate limit), M-4 (audit record shape both happy and failure path), M-5 (CAS-internal validate callback), L-1 (404 vs 403 collapse), L-5 (response headers).

## Key Dependencies

**Go:**

- `github.com/mattermost/mattermost/server/public` — plugin API, model types
- `github.com/gorilla/mux` — router
- `golang.org/x/time/rate` — token bucket
- `github.com/stretchr/testify` — testing

Application code uses the standard library for error wrapping
(`errors`, `fmt.Errorf` with `%w`). The legacy `github.com/pkg/errors`
dependency is kept transitively only because the upstream
`build/manifest` codegen tool requires it -- our plugin code does
not import it.

**Node:**

- React 17, Redux, mattermost-redux, `@mattermost/types`
- Webpack, Babel, TypeScript, ESLint, Jest

## Common Tasks

- **Adding a new endpoint:** wire it in `server/api/api.go::routes()` choosing the right middleware (admin? owner? delegate?). Implement the handler in `owners.go` / `attributes.go` / `values.go`. Add an audit record at the top of the handler with `defer auditor.LogRecord(rec)`.
- **Adding a new store mutation:** put it in `server/store/`. Use `Mutate(fn)` so the operation is CAS-safe; if the decision depends on freshly-read state from another KV key (e.g. owner status), thread it in via a `validate func() error` parameter that runs inside the CAS callback.
- **Adding a webapp tab:** add the React component under `webapp/src/components/attribute_manager_page/`. Hook it from `attribute_manager_page.tsx`. Use the existing `client.ts` API surface; if you need a new endpoint, type it there too.
