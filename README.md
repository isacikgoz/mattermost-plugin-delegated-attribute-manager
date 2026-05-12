# Delegated Attribute Manager for Mattermost

A Mattermost plugin that lets a system administrator hand off management of Custom Profile Attribute (CPA) fields to specific non-admin users — "**attribute owners**" — without giving them broader admin privileges. Owners can then create, edit, and delete the attributes they own, and grant other users assignment-only rights ("**delegates**") on individual attributes.

Typical use case: HR owns "Department" and "Office Location" fields and delegates value assignment to people-managers; Compliance owns "Clearance Level" and delegates assignment to a small audit team — all without making any of them system admins.

## Roles at a Glance

|Role|Granted by|Can do|
|---|---|---|
|**System admin**|Mattermost role|Promotes/demotes attribute owners. Cannot edit attributes that the plugin manages — those are protected at the server layer.|
|**Attribute owner**|System admin (via this plugin's System Console picker)|Creates, edits, and deletes the attributes they own. Adds or removes delegates on those attributes. Assigns values to any user.|
|**Delegate**|An attribute owner (per-attribute)|Assigns values to any user, but only for the specific attributes they were delegated to. Cannot change the attribute schema.|

## How It Works

Once a user is promoted to attribute owner, an "**Attribute Manager**" entry appears in their product switcher (the 3×3 grid in the top-left). Opening it lands them on `/delegated-attributes` where they get two tabs:

- **Attributes** — a table of every attribute they can manage (theirs as owner, plus anything delegated to them). Owner rows expose Edit, Manage Delegates, and Delete actions.
- **Users** — a searchable user list. Click any user to open a value-assignment panel that shows only the attributes the caller can manage for that user.

Behind the scenes:

1. Every attribute the plugin creates is stamped with `attrs.protected = true` and `attrs.source_plugin_id = <this plugin>`. Mattermost's CPA access-control layer then refuses any non-plugin write — including from System Console > User Attributes. The system admin keeps oversight of who is an owner; the owner keeps exclusive write authority on the attribute schema.
2. Ownership and delegate lists are kept in the plugin's KV store, persisted with compare-and-swap so concurrent admin actions across a Mattermost cluster don't lose updates.
3. Every state change emits a canonical `model.AuditRecord` through Mattermost's plugin audit pipeline, capturing who did what, on which attribute, with the resulting state.

## Walkthrough

A complete end-to-end example so you can see what the experience looks like.

### 1. Admin promotes "Hailey" to attribute owner

The system admin opens **System Console → Plugins → Delegated Attribute Manager**. The custom "Attribute owners" picker is the only setting on the page:

1. Type Hailey's name in the search box.
2. Click her result.
3. Hailey now appears as a chip in the configured list. The KV store is updated immediately; no Save Changes button.

Hailey's connected sessions get a WebSocket event and the "Attribute Manager" entry shows up in her product switcher within a second.

### 2. Hailey creates a "Department" attribute

Hailey clicks the product switcher → "Attribute Manager". On the Attributes tab she clicks **+ Add attribute** and fills in:

- **Name:** `Department`
- **Type:** `Select (single)`
- **Options:** `Engineering`, `Sales`, `Marketing`, `Operations`
- **Access mode:** `Public — visible to everyone`

Click **Create attribute**. The new row appears in the table with the **Owner** badge against her name.

### 3. Hailey delegates value assignment to "Diego" (a people-manager)

In the same row Hailey clicks the *Manage delegates* icon. The panel below the table opens:

1. She types Diego's name in the picker.
2. Clicks his result. He's added as a delegate chip. Done.

Diego's session gets a WebSocket event and the "Attribute Manager" entry appears in *his* product switcher.

### 4. Diego assigns a department to a team member

Diego opens the Attribute Manager. On the Attributes tab he sees `Department` with a **Delegate** badge — he can use it but not edit its schema.

He switches to the **Users** tab, searches for "Adam Palmer", and clicks his row. The right panel opens with one editable field: `Department`. He picks `Engineering` and clicks **Save values**.

### 5. Adam's profile shows the new attribute

The next time anyone opens Adam's profile (or queries `GET /api/v4/users/<adam>/custom_profile_attributes`), `Department: Engineering` is there. Because the access mode was Public, everybody can see it.

### 6. Audit trail (for the admin)

Each step above produced a `delegated_attributes_*` audit record (event name, actor user id, session id, IP, api path, prior/result state). They surface through Mattermost's standard audit log pipeline — you can ship them to a SIEM the same way you would any other Mattermost audit event.

## Access Modes

The same three CPA access modes Mattermost natively supports are exposed in the create/edit form:

|Mode|What it means|Good for|
|---|---|---|
|**Public** (default)|Everyone can read the value via API and UI.|Job titles, department, office location.|
|**Source-only**|Only the plugin can read the value. Other users, admins, and integrations see nothing.|Sensitive employee data that must exist server-side but should not leak: start dates, salary band, internal IDs.|
|**Shared-only** *(select / multiselect only)*|Each viewer only sees the option overlap with the target. Alice in `[Apples, Bananas]` viewing Bob in `[Bananas, Oranges]` only sees `[Bananas]`.|Private categorical membership: certifications, projects, peer groups.|

## Installation

1. Download the latest `tar.gz` build from the [releases](https://github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/releases) page (or build it yourself, see below).
2. Upload it via **System Console → Plugin Management → Upload Plugin**, then enable.
3. Open **System Console → Plugins → Delegated Attribute Manager** and add at least one attribute owner.

**Server requirement:** Mattermost 11.6.0 or newer. The plugin's protection model relies on the protected-attr enforcement that landed in that release.

## Development

### Prerequisites

- Mattermost server 11.6.0 or later (running locally for `make deploy` / `make watch`)
- Go 1.24 or later
- Node 16+ and npm 8+ (for the webapp)

### Clone and build

```bash
git clone https://github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager
cd mattermost-plugin-delegated-attribute-manager
make
```

This runs `check-style + test + dist`. The bundle lands in `dist/com.mattermost.delegated-attribute-manager-<version>.tar.gz`.

### Local deploy (loop)

Enable local mode in your dev Mattermost server's `config.json`:

```json
{
    "ServiceSettings": {
        "EnableLocalMode": true,
        "LocalModeSocketLocation": "/var/tmp/mattermost_local.socket"
    }
}
```

Then deploy:

```bash
make deploy
```

For a tighter loop on the webapp:

```bash
export MM_SERVICESETTINGS_SITEURL=http://localhost:8065
export MM_ADMIN_TOKEN=<a personal access token for an admin>
make watch
```

`make watch` rebuilds the webapp on every change and re-deploys it; the server side is fast enough that re-running `make deploy` after a Go edit is the usual workflow.

To follow logs from the running plugin:

```bash
make logs-watch
```

### Tests

```bash
make test           # all tests (Go + webapp)
make check-style    # lint + type check
```

The Go test suite covers the security-critical paths (admin-attr stripping, CAS convergence under concurrent writers, body-size limit, rate limit, audit record shape). See `AGENTS.md` for a fuller test inventory.

### Project layout

```text
.
├── server/
│   ├── plugin.go             Plugin lifecycle, api.Deps impl, WS publishers
│   ├── repair.go             Self-healing protected-attr migration
│   ├── cpa/                  CPA helpers (admin-attr stripping, RPC-safety)
│   ├── store/                KV-backed persistence (CAS via SetAtomicWithRetries)
│   └── api/                  HTTP layer: router, middleware, handlers, audit
├── webapp/src/
│   ├── index.tsx             Plugin registration, product switcher gating
│   ├── api/client.ts         Typed fetch client
│   └── components/
│       ├── attribute_owners_setting/   System Console picker
│       └── attribute_manager_page/     Owner/delegate workspace
└── plugin.json
```

For deeper architectural notes, see [`AGENTS.md`](./AGENTS.md).

## Security Model (Short Version)

This plugin's purpose is to grant a privilege (CPA management) to non-admins, so it takes the trust boundary seriously:

- **Owner submissions are sanitized** before the canonical Mattermost validator runs. `attrs.ldap`, `attrs.saml`, `attrs.managed`, `attrs.value_type`, `attrs.protected`, and `attrs.source_plugin_id` are stripped from every owner-supplied payload — those are admin-only knobs.
- **Plugin attribution is re-stamped** after every create / patch (`protected=true`, `source_plugin_id=manifest.Id`) so a stale or malicious client cannot disclaim ownership.
- **Server-side protection** (`PropertyAccessService.checkFieldWriteAccess`) refuses any non-plugin update once a field is marked protected, including from the System Console. The plugin's first-line defense is paired with a real server-enforced second line.
- **CAS for every KV write** so multi-node clusters don't lose owner / delegate updates.
- **Per-user rate limit** (5 req/s, burst 10) on every endpoint to blunt scripted abuse.
- **1 MiB request body cap** on every endpoint.
- **Audit log** for every state-changing operation, in Mattermost's canonical `model.AuditRecord` shape, routed through `p.API.LogAuditRec`.

## License

See [LICENSE](./LICENSE).

## Issues / Questions

Bug reports and feature requests welcome at [github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/issues](https://github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/issues).

For Mattermost plugin development background, see the [official plugin docs](https://developers.mattermost.com/extend/plugins/).
