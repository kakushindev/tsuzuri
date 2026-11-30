# Tsuzuri — product requirements, v2

**Tsuzuri by KakushinDev** is a self-hosted data platform for PostgreSQL. It gives any database an instant, permission-aware API and a no-code data studio where administrators shape the schema, the editing experience and access rules from the browser. The project directory and CLI binary are both named `tsuzuri`.

Status: proposed, replaces v1 (30 November 2026). Audience: product, engineering, design, QA and self-hosting operators. Companion documents: [brand and design guidelines](BRAND.md), [implementation steps](IMPLEMENTATION.md).

## 0. Why v2

v1 scoped Tsuzuri as an editorial CMS over operator-enrolled tables: CLI-only enrollment, fixed `editor`/`publisher` roles, a single article workflow, and "schema editing through the browser" explicitly out of scope. That is far from how teams actually use tools like the reference CMS. A typical project, modelled here by the synthetic **Harbor Commons** reference project (§2), is a general back office: a public community website, a merchandise shop with variants, bundles, coupons and referrals, venue master data, message templates, a photo-submission API and a voting API, all modelled by admins in the browser.

v2 changes direction:

| v1 | v2 |
|---|---|
| Operator enrolls existing tables from the CLI | Admins create and edit collections, fields and relations in the studio; existing tables can be adopted too |
| Fixed roles (`anonymous`, `editor`, `publisher`, `admin`) | Admin-defined roles (nested) and composable access policies with item, field, validation and preset rules |
| One article draft/publish workflow | Generic content tooling: status/archive fields, revisions, content versions, comments, shares, flows |
| Email + password only | Local email/password and any number of OIDC providers, each independently enabled or disabled |
| One table view | Table, cards, calendar, kanban and map layouts with saved views, bookmarks, import and export |
| Fixed field widgets | Catalogue of interfaces, displays, conditions, validation and presentation fields |

An existing open-source headless CMS, called "the reference CMS" in this document (pinned version in `test/parity/compose.yaml`), is the product reference for scope and interaction model. We match its capabilities and its API paths, query language, auth flow, GraphQL and WebSocket protocol, while keeping our own REST response envelope (decision D1 in §9, requirement API-8), but we don't copy its visual brand (see [BRAND.md](BRAND.md)) or promise compatibility with its app extensions (D3).

## 1. Product, scope and personas

**Product promise.** Point Tsuzuri at a PostgreSQL database and, without writing code:
1. model data in the browser, including relations, translations and files;
2. give each team a tailored editing studio with the fields, widgets, layouts and permissions it needs;
3. expose the same model as a documented REST, GraphQL and realtime API to apps, with public, token and session access.

**Launch assumptions.** One project per deployment, one PostgreSQL 14+ database, single Go binary (API + worker modes), local disk or S3-compatible storage. Multi-project SaaS, databases other than PostgreSQL, and a hosted marketplace backend are out of scope for v2.

| Persona | Needs |
|---|---|
| Project admin | Model collections and relations, configure the studio, manage roles, policies and users, configure auth providers, branding, flows and AI. |
| Content manager (e.g. "Newsroom", "Shop Staff") | Browse, filter, edit and relate items, upload media, translate content, export data, review history. Sees only the collections their policies grant. |
| App developer | Stable API with a rich query language, typed SDK/OpenAPI/GraphQL schema, expiring scoped personal access tokens, an MCP server for AI tools, realtime subscriptions, webhooks. |
| Public/API consumer | Anonymous reads (and narrow writes, e.g. photo submissions or votes) exactly as the Public policy allows. |
| Operator | Install, configure SSO, migrate, back up, restore, observe and upgrade without proprietary infrastructure. |

## 2. Reference workload

**Harbor Commons** is a synthetic reference project shaped like a typical mid-size project on the reference CMS: a community hub with a public site (news, a help centre, contact desks and a club directory), venue operations, a merchandise shop, and an events programme with photo entries and polls. It holds no real records or personal data. Its schema is the acceptance dataset: Tsuzuri v2 must be able to recreate it in the studio and serve the same client queries. [`test/parity`](test/parity/README.md) builds the schema on the reference CMS (`design/main.go`), keeps its access rules (`fixture/access.json`) and fills it with generated rows (`seed/`). Usage volumes below are the targets the project is sized for, not counts from the fixture.

- **Collections:** 33 table-backed collections and 6 folder collections (grouping only, no table): `Community_Site` (containing `Help_Center` and `Club_Directory`), `Operations` (containing `Venues`) and `Shop`. Nesting goes up to three levels (e.g. `Community_Site › Club_Directory › clubs`).
- **Primary keys:** generated UUIDs (most), auto-increment integers (`districts`, `event_sessions`, `poll_*`, translation and junction rows) and a manual string key (`languages.code`).
- **Relations:** M2O (`venue_rooms.building`, `clubs.category`), O2M (`shop_products.variants` shown as an inline table with `title, price, stock` sorted by `-price`), M2M through a hidden junction (`shop_products.categories` via `shop_products_shop_categories`), an O2M used as a link list (`clubs.tags` via `club_tag_links`), and **translations** (6 collections, `news_posts`, `help_topics`, `help_articles`, `clubs`, `club_categories` and `club_tags`, with `*_translations` rows keyed by `languages`, `en-US` and `id-ID`, with an LTR/RTL `direction`).
- **Files:** image fields pinned to an upload folder (`shop_products.image` → "Shop/Products"), 7 folders (Shop with Products and Categories, News Images, Club Logos, Events with Sessions), S3 storage, asset transforms allowed. The fixture seeds 38 files, 34 of them in folders and 4 outside any folder; the project is sized for about 750.
- **Field features:** unique (`slug`, `code`), required, regex validation with a message (`shop_coupons.amount`), half/full widths, presentation dividers with a title, read-only `user_created`/`date_created`/`date_updated` specials, `cast-json` tag arrays (`event_sessions.roles`), rich text (HTML WYSIWYG with a configurable toolbar, and Markdown), a color picker, dropdowns, labels displays, and a mixed-case column name (`shop_referrals.MaxUses`). Forms in projects like this also use placeholders, left icons, min/max/step, soft length limits, trim, divider icons and colors, and dropdowns with colored and iconed choices.
- **Workflow fields:** `event_sessions` uses a `status` archive field (published/draft/archived) and a manual `sort` field. Shop products and bundles use `available_from`/`available_until` windows and a `channel` enum.
- **Access:** 3 roles (Administrator, Shop Staff, Newsroom) and 6 policies, Public included. Besides Administrator, only "Shop Desk" (the policy behind Shop Staff) has app access. "Newsroom Editors", the only policy of the Newsroom role, has app access off. "Photo Intake API" and "Poll Ballots API" are API-only and attached to service-account users, not to roles. 91 permission rules, including a row filter (`status = approved`), an insert preset (`status = pending`), field allow-lists, Public file reads limited to a list of upload folders (Products, Categories, News Images, Club Logos), plus the reference CMS's built-in app-access rules with `$CURRENT_USER`/`$CURRENT_ROLES` dynamic variables on system collections.
- **Auth:** one OIDC provider ("Harbor ID", key `harbor`) with local login disabled (`disableDefault: true`). Public registration off. 25 login attempts before lockout.
- **Usage targets:** about 14k activity events and 10k revisions; personal saved views (table column widths, kanban grouping, card templates); async exports delivered as notifications ("Your export of shop_referrals is ready").
- **Settings in use:** project name ("Harbor Commons"), descriptor, URL, color `#E5383B`, logo, login foreground, favicon, auto appearance, a module bar with Visual Editor and Deployments disabled, an extra registry module that is no longer installed (reported as *Missing*), MCP server, AI model allow-lists, collaborative editing switch.

### Reference gaps Tsuzuri must do better

| Observed in the reference CMS | Tsuzuri requirement |
|---|---|
| Translations alias column rendered raw IDs (`[3,4]`) in the relation picker | Translation and relational aliases always render through a display template, defaulting to the current-language value |
| Long collection names truncated in navigation with no way to read them | Tooltip on truncation, resizable navigation pane, full name in breadcrumbs |
| A half-built filter rule (no value) persisted to the user's saved view immediately | Incomplete filter rules are local only until they have a value; saved views change on a deliberate apply |
| Uninstalled extension shown as a bare UUID labelled "Missing" | Missing extensions show name, last known version, the reason and a remove/reinstall action |
| Faded text `#a2b5cd` on white is 2.09:1; a project red (`#E5383B`) on white is 4.23:1 | WCAG 2.2 AA contrast guard for all themed tokens (see BRAND.md §4) |
| A role ("Newsroom") whose only policy has app access off, with no warning that its members can't sign in to the studio | Role and policy screens warn when a role grants content permissions but no path to app access, and vice versa |
| Revision entries titled "Updated 0 Fields" | Hide no-op revisions or label them "Saved without changes" |
| Export to the File Library is disabled for local download, with an unclear notice | Explain each export destination inline and show progress in the notification drawer |

## 3. Requirements

Priority: **P0** is required for v2.0, **P1** for v2.x, **P2** is later. Every P0 row has observable acceptance criteria.

### 3.1 Authentication (AUTH)

| ID | P | Requirement and acceptance |
|---|---|---|
| AUTH-1 | P0 | **Local email + password.** Sign in, sign out, password reset by email, and invite-by-email with an accept-invite page. Argon2id hashes. A configurable password policy (preset levels or a custom regex). Lockout after N failed attempts (default 25, configurable) that sets the user to `suspended`, with an admin unlock. |
| AUTH-2 | P0 | **OIDC providers, any number.** Each provider has: key, button label, icon, client ID/secret (secret write-only), issuer discovery URL, scopes, identifier claim, `allowPublicRegistration`, default role for new users, optional claim → role mapping, and "require verified email". The login page shows one button per enabled provider. Account linking uses `provider` + `external_identifier`. |
| AUTH-3 | P0 | **Independent toggles.** Local login and each OIDC provider can be enabled or disabled on their own. Valid states: local only, SSO only, or both. The system refuses a configuration that leaves zero working sign-in methods. The operator CLI can always re-enable local login or create an admin (break-glass). When only one SSO provider is enabled and local is off, the login page may auto-redirect, with `?local=1` bypass for operators if break-glass local is on. |
| AUTH-4 | P0 | **Sessions and tokens.** HTTP-only session cookies with refresh rotation, a JSON access/refresh mode for apps, and **personal access tokens** for server-to-server, CLI and MCP use (TOK-1..6, §3.13), which replace the reference CMS's single static token per user. Revoking a user, disabling a provider or suspending a status takes effect on the next request. |
| AUTH-5 | P0 | **Two-factor (TOTP).** Users can enroll and remove TOTP. A policy can enforce 2FA for everyone it applies to, which blocks app access until enrollment. TOTP is skipped for OIDC sign-ins when the IdP asserts MFA (configurable). |
| AUTH-6 | P1 | **Public registration.** On/off, role assigned to registrants, email verification, and an email-address filter (e.g. only `@members.harbor.example`). |
| AUTH-7 | P1 | Additional drivers: LDAP, SAML 2.0, OAuth2 (non-OIDC). |
| AUTH-8 | P0 | **Login page** is themed per BRAND.md §9: project logo, name, descriptor, public note, foreground image, background, providers, and per-provider error messages ("Your Harbor ID is not allowed to access this project"). |

### 3.2 Data model studio (MOD)

| ID | P | Requirement and acceptance |
|---|---|---|
| MOD-1 | P0 | **Collections from the browser.** Create a collection with name (snake_case key), primary key type (auto-increment integer, auto-increment big integer, generated UUID, manual string) and optional system fields (`status`, `sort`, `user_created`, `date_created`, `user_updated`, `date_updated`). Creation runs `CREATE TABLE public.<key>` (with the chosen primary key and system columns) in the same transaction as the metadata rows, and records a schema migration entry. Renaming a collection's display name never renames the table; the key is the table name and is fixed after creation. Delete drops the table (and its junction and translations tables when they belong only to it) after the admin types the collection name. A metadata-only "unconfigure" is offered instead for adopted tables. |
| MOD-2 | P0 | **Folder collections** group collections in navigation and are metadata only, with no table. Nesting, drag-to-reorder, collapse state (open/closed/locked) and per-group icon and color. |
| MOD-3 | P0 | **Collection settings:** display name translations, note, icon (Material Symbols name), color, display template (`{{name}} · {{category.name}}`), hidden, singleton, preview URL template, content versioning, archive field + archive/unarchive values + app archive filter, manual sort field, accountability (all / activity only / none), item duplication fields. |
| MOD-4 | P0 | **Adopt existing tables.** Tables in `public` that Tsuzuri doesn't manage (excluding `tsuzuri_*` and the Goose ledger) appear as "unconfigured". Configuring one creates metadata only, with no DDL. Unsupported column types are listed as read-only with the reason. |
| MOD-5 | P0 | **Field types:** the reference CMS's full type set in Appendix A: column-backed `string`, `text`, `integer`, `bigInteger`, `float`, `decimal` (precision/scale), `boolean`, `date`, `time`, `dateTime`, `timestamp`, `json`, `csv`, `uuid`, `hash`, `binary`, `geometry` and its six subtypes, `unknown` (unsupported database types, read-only), plus `alias`, which has no column and backs relations, presentation and group fields. Big integers and decimals round-trip losslessly as strings. |
| MOD-6 | P0 | **Field schema options:** key, type, length, default value, nullable, unique, indexed, and on-create/on-update specials (generate UUID, current user, current timestamp, cast-boolean, cast-json, cast-csv, hash). |
| MOD-7 | P0 | **Relations:** M2O, O2M, M2M (junction auto-created and hidden), M2A (builder), translations (auto-creates `<collection>_translations` + `languages`), file (M2O to files), files (M2M to files), and tree view (self-referencing O2M). Per relation: on-delete (set null, cascade, restrict/no action), on-deselect (nullify or delete), O2M/M2M sort field for manual ordering, and the reverse alias field name. |
| MOD-8a | P0 | **Presentation and group fields are metadata-only fields** (`type: alias`, `special: [alias, no-data]`): Divider, Header, Notice, Buttons/Links, and the Accordion, Detail, Raw and Tabs groups. They have no column, never appear in API payloads, and only shape the form. Their key is generated as `<interface>-<6 random chars>` (e.g. `divider-fy0daz`). Their position in the field order decides where they render, and group fields contain child fields via `meta.group`. The Data Model list shows each one with its interface name ("Divider") next to the key, the primary key with key and hidden icons, and required fields with a red `*`. Divider options: title, icon, color, inline title (as in the reference project's "Story" and "Filing" sections on `news_posts`). |
| MOD-8 | P0 | **Field meta:** interface + options, display + options, read-only, required, hidden on detail, width (half, full, fill), note (translatable), field name translations, drag reorder, groups. Changes save automatically and are audited. |
| MOD-9 | P0 | **Validation:** a filter-rule builder (same as the content filter) plus a translatable custom message. Enforced in the API, not just the form. |
| MOD-10 | P0 | **Conditions:** ordered rules that, when a filter on the current item's values matches, override read-only, hidden, required or interface options. Evaluated live in the form and enforced on write. |
| MOD-11 | P0 | **Field configuration drawer** with tabs: Schema, Relationship (relational only), Field, Interface, Display, Validation, Conditions. Type picker grouped as Text & Numbers, Selection, Relational, Presentation, Groups, Other, with search and preview tiles. Includes an "advanced mode" that exposes every option at once. |
| MOD-12 | P0 | **Schema snapshot / diff / apply** (`tsuzuri schema snapshot|diff|apply` and HTTP endpoints), a portable YAML/JSON format to promote dev → staging → prod. Diff shows destructive steps and requires `--force` for them. A studio "Export Schema" action. |
| MOD-13 | P0 | **Drift detection.** External DDL is detected on boot and on demand. Affected fields show a warning in the data model; queries never silently use stale metadata. |
| MOD-14 | P1 | **Import from the reference CMS.** Read a reference CMS schema snapshot (major versions 10 and 11) and the metadata in its system tables (collections, fields, relations, roles, policies, permissions, presets, settings, folders, files rows) into the matching `tsuzuri_*` tables. Collection tables already sit in `public` with the same names, so they're adopted in place without copying data; its system tables are left untouched until the admin removes them. A reference CMS instance built from the Harbor Commons fixture (`test/parity/reset.sh`) is the acceptance target. |

### 3.3 Interfaces and displays (UI)

Interfaces are form widgets. Displays render values in layouts and relation lists. Each has typed options, and both are pluggable (EXT-1).

| Group | Interfaces (P0 unless marked) |
|---|---|
| Text & Numbers | Input (placeholder, left/right icon, min/max/step, soft length, trim, font, mask, clear), Autocomplete Input (API) P1, Textarea, WYSIWYG (HTML, configurable toolbar, image insert from library into a folder), Markdown, Block Editor P1, Code (language, line numbers), Tags (presets, allow custom, alphabetize, case) |
| Selection | Toggle, Datetime (include seconds, 12/24h), Dropdown and Dropdown (Multiple) (choices with text, value, color, icon; allow other; allow none), Card radio and Card checkboxes P1 (*main only*), Checkboxes, Checkboxes (Tree) P1, Radio Buttons, Color (presets, opacity), Icon, Slider, Repeater (JSON list with sub-fields), Map (geometry draw, basemap) P1 |
| Relational | Many to One (display template, enable create, enable select, filter, link to item), One to Many and Many to Many (list or table layout, fields, sort, enable create/select/link, limit, filter, inline edit), Builder (M2A) P1, Tree View, Translations (default language, user language, split view open by default), File, Image (allowed MIME types, folder, crop), Files, Collection Item Dropdown (single and multiple) |
| Presentation | Header, Divider (title, icon, color, inline title), Notice (type, icon, text), Buttons/Links (call a URL or trigger a flow) P1 |
| Groups | Accordion, Detail Group (start open/closed, header icon/color), Raw Group, Tabs P1 (*main only*, see Appendix A) |
| Other | Hash (masked input), system interfaces (user, role, policy, language, theme pickers) |

| Displays (P0) |
|---|
| Raw, Formatted Value (format, prefix/suffix, conditional colors), Formatted JSON Value, Hash, Labels (choices with colors/icons), Boolean, Color, Datetime (relative, format), Icon, Image, File, Mime type, Filesize, Rating P1, Related Values (display template), User (avatar + name), Translations (current language), Collection |

### 3.4 Content module (CNT)

| ID | P | Requirement and acceptance |
|---|---|---|
| CNT-1 | P0 | **Navigation** mirrors folder groups, filtered by what the user can read. Searchable ("Search Collection…"), collapse state remembered per user, hidden collections excluded, singletons open the form directly. |
| CNT-2 | P0 | **Layouts:** Table (spacing compact/cozy/comfortable, resizable and reorderable columns, nested relational fields such as `labels.label.name`, per-column alignment, header click to sort), Cards (title/subtitle templates, image field, size, crop or contain), Calendar (start/end date fields, template), Kanban (group by a selection or M2O field, title/text/image/date/user/tags fields, drag between columns writes the group field), Map (geometry field, clustering, basemap). Layout choice and options persist per user per collection. |
| CNT-3 | P0 | **Search, filter and sort.** Full-text search over string fields. Filter builder with nested And/Or groups, relational paths (including into translations), and typed operators: equals, not equals, less/greater (or equal), in, not in, between, not between, contains, not contains, starts/ends with (case-sensitive and insensitive), empty, not empty, null, not null, intersects (geometry), regex P1. Dynamic values: `$NOW` (with offsets), `$CURRENT_USER`, `$CURRENT_ROLE(S)`, `$CURRENT_POLICIES`. The filter count shows as a badge. |
| CNT-4 | P0 | **Pagination and counts:** "1–25 of 200 items", page size picker (25/50/100/250/500/1000), page buttons, stable ordering with a primary-key tiebreaker. |
| CNT-5 | P0 | **Batch actions:** select a page or all matches, then batch edit (only fields that can be safely batched), delete, archive/unarchive, and duplicate. Each is confirmed with a count and permission-checked per item. |
| CNT-6 | P0 | **Manual sort:** drag handles when the collection has a sort field and no other sort is active. |
| CNT-7 | P0 | **Saved views:** personal presets are saved automatically. **Bookmarks** are named views with icon and color, scoped to user, role or everyone, and admins manage role/global bookmarks. Auto refresh interval per view. |
| CNT-8 | P0 | **Import:** CSV or JSON upload into a collection, with field mapping, a validation preview, and a transactional all-or-nothing option. |
| CNT-9 | P0 | **Export:** CSV, CSV Excel (UTF-8 BOM), JSON, XML, YAML. Options: limit, sort field and direction, search, filter, fields (including relational paths). Destination is browser download or the File Library (choose folder). Large exports run in the worker and post a notification with a link when ready. |
| CNT-10 | P0 | **Archive view:** collections with an archive field get a toggle between active and archived items. Delete becomes archive by default. |
| CNT-11 | P1 | **Preview / visual editing:** a split-screen live preview from the collection's preview URL template, and a Visual Editor module for configured site URLs. |

### 3.5 Item editor (EDT)

| ID | P | Requirement and acceptance |
|---|---|---|
| EDT-1 | P0 | **Form** generated from field metadata on a two-column grid (half/full/fill), with groups, dividers, notices, conditions and validation messages linked to their fields. Translatable labels and notes. |
| EDT-2 | P0 | **Header actions:** back, breadcrumb (collection › item title from the display template), delete or archive, save. The save menu offers Save and Stay, Save and Create New, Save as Copy, and Discard All Changes. Keyboard shortcut `Mod+S`. An unsaved-changes guard runs on navigation. |
| EDT-3 | P0 | **Relational editing in drawers** (as in the reference CMS: "Club Tag Links › Select Item"). M2O shows the selected item as a row with edit (pencil) and deselect (×). O2M and M2M show related rows with remove (trash) and optional drag handles, plus **Create New** and **Add Existing** buttons. Add Existing opens a right-side selection drawer over the form with collection breadcrumb, "Select Item" title, item count ("1–25 of 378 items"), search, filter, column picker (+), sortable columns, multi-select checkboxes (radio for single select) and a confirm (✓) button. Drawers stack (item → related item → its relation) with the parent dimmed. The back-reference field is shown read-only inside the child. `enableLink` opens the related item in its own page. |
| EDT-4 | P0 | **Translations interface:** one row per language with completion state; a split view shows two languages side by side with language chips on each label (e.g. `en-US` / `id-ID`); deleting a language row removes that translation only. |
| EDT-5 | P0 | **Revisions sidebar:** timeline grouped by day ("Created", "Updated 3 fields", user and time). Selecting one opens a comparison modal with a two-column field diff (Previous Revision vs Item Revision), a switch between comparing to previous and to current, and **Apply** to revert to that revision (creates a new revision). |
| EDT-6 | P0 | **Comments sidebar:** threaded comments on an item, @mentions that notify the mentioned user (in-app and by email if enabled), edit/delete own comments, and permission rules on `comments` (e.g. own only). |
| EDT-7 | P0 | **Shares:** create a share link for an item with name, role to act as, optional password, start/end dates, max uses, and times-used counter. Copy link, revoke. Share links grant read-only access to that item via a minimal public viewer. |
| EDT-8 | P1 | **Content versions:** create named versions of an item, edit them without touching the main item, compare to main, and promote (with field-level selection). Requires collection versioning (MOD-3). |
| EDT-9 | P1 | **Collaborative editing:** presence avatars per item and per field, soft field locking while another user is focused, live updates of saved changes over WebSockets. A project switch turns it off. |
| EDT-10 | P0 | **Concurrency safety:** saves send the item's last-known `date_updated` or revision. A stale save returns `409` with the current values, and the editor shows a per-field merge (keep mine / take theirs) without losing local input. This carries over from v1 and goes beyond the reference. |

### 3.6 File library and assets (AST)

| ID | P | Requirement and acceptance |
|---|---|---|
| AST-1 | P0 | **Library module:** nested folders (create, rename, move, delete when empty), All Files / My Files / Recent Files, cards and table layouts, search and filter, upload by drag and drop, multi-file, or import from URL; resumable chunked uploads (tus) for large files. |
| AST-2 | P0 | **File detail:** preview, replace file (keeps the ID), title, description, tags, location, storage (read-only), focal point X/Y, filename on disk and download filename, dimensions, duration, size, type, uploaded by/on, modified by/on, embedded metadata (EXIF/IPTC), download. Revisions and comments sidebars like items. |
| AST-3 | P0 | **Image editor:** crop with free and preset aspect ratios (project-defined custom ratios), rotate, flip. Saves as a replacement. |
| AST-4 | P0 | **Asset delivery** (transforms use libvips with shrink-on-load in every build, per the step 1 spike) `/assets/{id}` and `/assets/{id}/{filename}` with transforms: width, height, fit (cover, contain, inside, outside), quality, format (auto, jpg, png, webp, avif, tiff), without enlargement, focal-point-aware crop. Project policy: allow all transforms, presets only, or none. Named transformation presets. Range requests, ETags, `Content-Disposition` on `?download`. |
| AST-5 | P0 | **Storage adapters:** local disk and S3-compatible (AWS S3, Cloudflare R2, MinIO) at P0; GCS and Azure P1. Multiple locations, with a default chosen per upload. MIME allow-list and maximum size. |
| AST-6 | P0 | **Permissions apply to files** like any collection, including folder-scoped rules for Public (the reference grants Public read only on selected upload folders). |

### 3.7 Users, roles and access policies (ACL)

| ID | P | Requirement and acceptance |
|---|---|---|
| ACL-1 | P0 | **User directory:** role-filtered navigation, cards/table layouts, invite, create, and a user detail with profile (first/last name, email, password, avatar, location, title, description, tags), preferences (language, text direction, 2FA, email notifications, appearance, light/dark theme and per-user overrides) and admin options (status: draft, invited, unverified, active, suspended, archived; role; extra policies; personal access tokens, TOK-1; provider; external identifier; last access; last page). |
| ACL-2 | P0 | **Roles:** name, icon, description, parent role (nesting; children inherit parent policies), user count. A built-in **Public** role represents unauthenticated callers. |
| ACL-3 | P0 | **Policies:** name, icon, description, admin access (bypass), app access (may sign in to the studio), IP allow-list (CIDR), enforce 2FA, assigned to roles and/or individual users. A user's effective access is the union of all policies from their roles, parent roles and direct assignment. |
| ACL-4 | P0 | **Permission matrix:** per collection × action (create, read, update, delete, share), each set to none, all, or custom. Custom opens a drawer with **Item permissions** (filter rule with dynamic variables), **Field permissions** (allow-list per action), **Field validation** (filter that payloads must match), and **Field presets** (default values injected on create/update, e.g. `status: pending`). System collections are listed separately with "reset to App Access Minimum / Recommended Defaults". |
| ACL-5 | P0 | **Enforcement:** every API path (REST, GraphQL, WebSocket, export, import, flows run as a user, asset delivery, relational expansion, aggregates, search) evaluates the same compiled permission set. Hidden fields cannot be filtered, sorted, searched, aggregated or expanded. Counts include only permitted rows. Hiding a UI control is never enforcement. |
| ACL-6 | P1 | **Access inspector:** "what can this user/role/policy do on this collection, field by field", and an "impersonate (read-only)" preview for admins. |

### 3.8 Automation: Flows (FLW)

| ID | P | Requirement and acceptance |
|---|---|---|
| FLW-1 | P0 | **Flow editor:** a canvas with a trigger and an operation graph (each operation has resolve and reject paths). Name, icon, color, description, status (active/inactive), accountability (log everything / activity only / none). |
| FLW-2 | P0 | **Triggers:** Event hook (action, non-blocking; filter, blocking with the ability to modify or cancel the payload) on item and system events per collection; Webhook (GET/POST, async or wait for result, return value); Schedule (cron); Another Flow; Manual (a button on collection/item pages with optional confirmation dialog and input fields). |
| FLW-3 | P0 | **Operations:** Condition, Run Script (sandboxed JS with time and memory limits), Create/Read/Update/Delete Data (with permission mode: full, from trigger, or a specific role), Send Email (Markdown/HTML/template), Send Notification, Webhook/Request URL, Transform Payload (JSON with `{{ }}` templating), Trigger Flow, Sleep, Log to Console, JSON Web Token (sign/verify/decode), Throw Error. |
| FLW-4 | P0 | **Run logs** per flow: trigger payload, each operation's input/output, duration and errors, with retention settings and secrets redacted. |

### 3.9 Insights (INS)

| ID | P | Requirement and acceptance |
|---|---|---|
| INS-1 | P1 | Dashboards (name, icon, color, note) with a free-placement grid of panels: Metric, List, Label, Time Series, Bar, Line, Pie/Donut, Meter, Global Variable, Global Relational Variable. Each data panel has collection, aggregate function, group by, filter (may reference variables), and display options. Auto refresh. Import/export dashboards as JSON. Permissions respected per viewer. |

### 3.10 Settings and platform (SET)

| ID | P | Requirement and acceptance |
|---|---|---|
| SET-1 | P0 | **Project:** name, descriptor, URL, default language, owner email. **Module bar:** reorder, enable/disable modules (Content, Visual Editor, User Directory, File Library, Insights, Deployments, Settings — Settings is locked on), and add custom links (name, icon, URL). |
| SET-2 | P0 | **Security:** password policy, login attempts, public registration (role, verify email, email filter). |
| SET-3 | P0 | **Files & storage:** allowed transformations, default upload folder, transformation presets. **Image editor:** custom aspect ratios. **Mapping:** Mapbox token, custom basemaps. **Reporting:** bug, feature and error report URLs. **Collaborative editing:** on/off (needs WebSockets). |
| SET-4 | P0 | **Appearance:** project color, logo, public foreground, public background, favicon, public note, default appearance (auto/light/dark), default light and dark themes, per-area theme overrides (globals, fonts, navigation, header, form, sidebar, public, popover, banner) and custom CSS, all per BRAND.md. |
| SET-5 | P0 | **Translations:** the Settings → Translations screen and the rest of the translation system are specified in §3.12 (L10N-1..7). |
| SET-6 | P1 | **AI settings screen** for the providers and features in AI-1..6 (§3.13). |
| SET-7 | P1 | **MCP settings** for the server in MCP-1..5 (§3.13): enable switch, "allow deletes" (off by default), prompts collection, default/custom system prompt. |
| SET-8 | P1 | **Extensions:** install from a registry, enable/disable, and a clear *Missing* state (see §2 gaps). Types: interface, display, layout, module, panel, operation, hook, endpoint, theme, bundle. Sandboxed server extensions with declared capabilities. |
| SET-9 | P0 | **System logs:** live stream for admins with level filter, instance filter, search, pause and clear. |
| SET-10 | P0 | **Activity log:** every create, update, delete, login, logout, comment, run and share-use with user, time, IP, user agent, origin and item link. Filterable and exportable. Retention configurable. |
| SET-11 | P0 | **Notifications:** an in-app drawer (inbox/archive, mark read) fed by mentions, flows and completed exports. Email delivery per the user's preference. |

### 3.11 API (API)

| ID | P | Requirement and acceptance |
|---|---|---|
| API-1 | P0 | **REST:** `/items/{collection}[/{id}]` (CRUD, batch create/update/delete, singleton), and system endpoints for collections, fields, relations, files, folders, assets, users, roles, policies, permissions, presets, revisions, activity, comments, shares, versions, flows, operations, dashboards, panels, notifications, settings, translations, extensions, schema, server (`/server/info`, `/server/health`, `/server/specs/oas`, `/server/specs/graphql`) and utils (hash, random string, sort, import, export, clear cache). |
| API-2 | P0 | **Query language:** `fields` (with `*` and relational paths `a.b.*`), `filter` (JSON operators `_eq`, `_neq`, `_lt`, `_lte`, `_gt`, `_gte`, `_in`, `_nin`, `_between`, `_nbetween`, `_contains`, `_icontains`, `_ncontains`, `_starts_with`, `_istarts_with`, `_ends_with`, `_iends_with`, `_null`, `_nnull`, `_empty`, `_nempty`, `_intersects`, `_some`, `_none`, logical `_and`/`_or`), `search`, `sort`, `limit` (`-1` gated by config), `offset`, `page`, `aggregate` (count, countDistinct, sum, avg, min, max…), `groupBy` (including date functions `year(field)` etc.), `deep` (nested query per relation), `alias`, `meta` (`total_count`, `filter_count`), `version`, `export`. Default limit 100, configurable max. |
| API-3 | P0 | **GraphQL** at `/graphql` (items) and `/graphql/system`, generated from the caller's permitted schema. Queries, mutations, aggregates and subscriptions. |
| API-4 | P0 | **WebSockets** at `/websocket`: handshake/public/strict auth modes, heartbeat, subscribe to collection or item changes with a query, and CRUD over the socket. Permission-filtered events. |
| API-5 | P0 | **OpenAPI 3.1** per caller (only permitted operations and fields), generated with Fuego plus a runtime collection generator (§5), and a **typed SDK** (TypeScript) plus a "generate types" action in the studio. |
| API-8 | P0 | **Reference CMS API compatibility, Tsuzuri envelope (D1).** The reference CMS's endpoint paths and query parameters (API-2), mounted under the `/api/v1` base (the reference SDK accepts a base URL with a path, so clients pass `https://host/api/v1` as the base URL). The studio lives under `/admin`. **REST JSON responses keep the v1 envelope:** every response has exactly `meta`, `data` and `error`. `meta.requestId` matches `X-Request-ID`. Success has typed `data` and `error: null`. Errors have `data: null` and `error: {code, message, details?}` with v1 snake_case codes (e.g. `forbidden`, `not_found`, `validation_failed`, `revision_conflict`) and meaningful HTTP statuses. Missing and policy-hidden items both return `404`. Collection reads always include `meta.pagination: {limit, offset, nextCursor, hasMore}`; the reference CMS's `meta=filter_count` adds `total` (authorized matching rows) and `meta=total_count` adds `collectionTotal` (authorized rows without the filter). `cursor` keyset pagination works alongside `limit`/`offset`/`page`. GraphQL responses follow the GraphQL spec (`data`/`errors`), and WebSocket messages follow the reference CMS's realtime protocol, because their clients depend on those shapes. Raw asset bytes, the OpenAPI document and health probes keep their native formats. Auth endpoints follow the reference CMS: `/auth/login` (modes `json`, `cookie`, `session`), `/auth/refresh`, `/auth/logout`, `/auth/password/request`, `/auth/password/reset`, `/auth/login/{provider}` (OIDC redirect and callback), `GET /auth` (enabled providers and `disableDefault`), `/users/me`, `/users/invite`, `/users/register`, `/users/me/tfa/*`. `409 revision_conflict` stale-save detection applies when a client sends the expected revision. **SDK behavior (checked against the reference SDK's `extractData` and `request`, 30 November 2026):** the SDK returns `result.data` for any successful JSON response, so reads and writes work unmodified. On errors the SDK looks for an `errors` array, so with our envelope it raises a `RequestError` with an empty message and the whole envelope in `.errors`. Code that reads `errors[0].extensions.code` breaks. Tsuzuri ships a small `tsuzuriFetch` adapter (passed through the SDK's `globals.fetch` option) that converts `error` into the reference CMS's `errors[]` shape, and documents the mapping of our codes to its codes. The SDK also discards `meta`, so pagination metadata needs a direct request or our typed client. **Acceptance:** the reference SDK's REST (with and without the adapter), GraphQL and realtime clients, plus the frontend-style requests in the parity corpus (`test/parity`), run against Tsuzuri in CI. `data` payloads are compared field by field with the reference CMS's responses for the reference dataset, and every remaining difference is listed in a published compatibility matrix. |
| API-6 | P0 | **Rate limiting** (per IP and global, configurable), CORS, a configurable request body limit, and query depth and complexity limits for GraphQL and `deep`. |
| API-7 | P0 | **Caching:** optional response cache (memory or Redis) with auto-purge on writes, cache-control headers configurable per route, `Cache-Control: no-store` for authenticated responses by default. |

### 3.12 Localization (L10N)

The reference CMS has four separate translation layers, and Tsuzuri needs all of them. What Harbor Commons uses: content translations on 6 collections in `en-US` and `id-ID`, with both languages filled for every row (for example 200/200 clubs, 65/65 news posts, 46/46 help articles). It has no custom translation strings and no collection or field name translations. `$t:` keys appear only in built-in labels (the `event_sessions.status` choices, the Public policy and the Administrator role).

| ID | P | Requirement and acceptance |
|---|---|---|
| L10N-1 | P0 | **Studio UI language.** Each user picks a language in their preferences. Otherwise the project default language (SET-1) applies, then the browser language. Text direction is auto, LTR or RTL per user. Dates and numbers follow the locale. The reference CMS ships about 65 UI locales (`available-languages.yaml`). Tsuzuri v2 ships `en-US` and `id-ID`; other locales are P2, through community translation files in the same key format. |
| L10N-2 | P0 | **`$t:` keys everywhere metadata shows text.** Collection and field names, notes, placeholders, choice labels, divider and header titles, notice text, button labels, validation messages and bookmark names accept either plain text or a `$t:key`. Keys resolve against built-in strings, then custom translations, for the viewer's language, with a fallback to the project default and then to the raw key. Every translatable input shows a translate icon. Its menu lists existing custom keys and offers "New custom translation", which opens the create form prefilled. |
| L10N-3 | P0 | **Custom translations (Settings → Translations).** Stored in `tsuzuri_translations` (`id` uuid, `key`, `language`, `value`). The screen uses the standard collection layouts, search and import/export. The form is Key, Language (picker over the UI locales) and Value. Changes apply on the next metadata load, with no redeploy. |
| L10N-4 | P0 | **Collection and field name translations.** A collection has a list of per-language entries (`language`, `translation`, `singular`, `plural`), used in navigation, headers and counts ("1 klub" / "25 klub"). A field has per-language `translation` entries for its label. These are separate from `$t:` keys: they're per-object overrides edited in the collection settings and the field drawer's Field tab. |
| L10N-5 | P0 | **Content translations.** A `languages` collection (`code` string primary key, `name`, `direction` ltr/rtl), the translations relation (MOD-7) creating `<collection>_translations` with integer id, parent foreign key and `languages_code`, the translations interface and display (Appendix B options), and API support: `fields=translations.*`, `deep[translations][_filter][languages_code][_eq]=id-ID`, and filtering, sorting and search through `translations.<field>`. The translations interface shows per-language completion and required-field errors per language. |
| L10N-6 | P1 | **Enable-translations wizard** (the reference CMS's `main` branch, not in the pinned version). From collection settings, choose which existing fields to translate. Tsuzuri previews the new collection, fields and relations, creates the translations table, copies current values into the default language, and removes or keeps the originals as chosen. Advanced options name the translations table, the languages collection and keys. "Manage translation fields" adds fields later. It refuses primary keys, auto-increment, generated and relational fields. |
| L10N-7 | P2 | **AI translation** (the reference CMS's `main` branch only): default model, glossary (term, translation, note) and style guide, used to suggest translations in the translations interface. Suggestions are never saved without an editor's confirmation. Depends on SET-6. |

### 3.13 Tokens, MCP and AI (TOK, MCP, AI)

**Personal access tokens.** The reference CMS gives each user one static token with no expiry, name or scope. Tsuzuri replaces it with GitHub-style personal access tokens. This extends v1's read tokens, which already had a name, collection limits and `expiresAt`.

| ID | P | Requirement and acceptance |
|---|---|---|
| TOK-1 | P0 | **Many named tokens per user**, managed in the user's profile (Tokens tab) and by admins for any user. Fields: name, note, expiry, scopes, created at, last used at (and last IP), status. A token is shown **once** at creation (format `tsz_<id>_<secret>`, so leaked tokens can be spotted by secret scanners), then only its prefix. Stored as a SHA-256 hash of the secret, as in v1. |
| TOK-2 | P0 | **Expiry like GitHub:** 7, 30, 60 or 90 days, a custom date (up to a project maximum, default 1 year), or no expiry. "No expiry" can be disabled by the project and always shows a warning. Expired tokens return `401 token_expired`. Users get an in-app and email notification 7 days and 1 day before expiry. Admins can require a maximum lifetime per policy. |
| TOK-3 | P0 | **Scopes narrow, never widen.** A token acts as its owner with the owner's current policies, intersected with its scopes: surfaces (`api`, `graphql`, `realtime`, `mcp`), access level (read-only or read-write), and optionally a list of collections. A token can never do more than its owner can do right now; demoting or suspending the owner limits or disables the token on the next request. |
| TOK-4 | P0 | **Lifecycle:** revoke, regenerate (new secret, same name, scopes and a new expiry), and "revoke all my tokens". Admins can list and revoke tokens across users without seeing secrets. Every create, use from a new IP, regenerate and revoke goes to the activity log. |
| TOK-5 | P0 | **Service accounts:** a user with no password and no sign-in method, used only to own tokens (like the "Photo Intake API" and "Poll Ballots API" policies in the reference project). Created by admins, shown in the user directory with a badge. |
| TOK-6 | P1 | **Reference CMS compatibility:** a token passed as `Authorization: Bearer` or `?access_token=` works exactly where the reference CMS's static token would, so the reference SDK's `staticToken()` works unchanged. Imports from the reference CMS (MOD-14) turn each existing static token into a personal access token with no expiry, flagged for review. |

**MCP server.** The reference CMS already has one: its Settings → AI page shows an MCP server at `/mcp` with an "allow deletes" switch. It authenticates with the same tokens as the REST API. Tsuzuri keeps that model and makes MCP a first-class, token-scoped surface.

| ID | P | Requirement and acceptance |
|---|---|---|
| MCP-1 | P1 | **`/mcp` (streamable HTTP)** authenticated with a personal access token that has the `mcp` scope, or with the user's session for the in-app assistant. One permission engine serves REST, GraphQL, realtime and MCP (ACL-5); an MCP tool call can never reach data the same token can't reach over REST. |
| MCP-2 | P1 | **Tools:** describe the schema (collections, fields, relations, translations; only what the caller may read), read and search items with the full query language, create and update items, upload and read files, list and trigger manual flows, read revisions. Deletes, schema changes and permission changes are separate tools that stay off unless "allow deletes" / "allow schema changes" are on **and** the token is read-write. |
| MCP-3 | P1 | **Resources and prompts:** the permitted schema as a resource (so clients load it without a tool call), and reusable prompts from the configured prompts collection. |
| MCP-4 | P1 | **OAuth sign-in for MCP clients** (MCP authorization spec, OAuth 2.1 with PKCE): Claude, ChatGPT and IDE clients can connect by signing in instead of pasting a token. Each grant appears in the user's Tokens tab with its expiry and scopes and can be revoked there. |
| MCP-5 | P1 | **Audit and limits:** each tool call is logged with token, tool and target, and is rate-limited per token. Write calls carry an origin of `mcp` in activity and revisions so editors can see what an AI changed. |

**AI providers and features.** Recommendation on the proposed direction: yes to connecting providers and to AI translation. For "RAG on the schema", the schema itself doesn't need RAG: even large projects fit in a model's context, so the MCP schema resource (MCP-3) is simpler and always current. Retrieval (embeddings) pays off for **content** — searching thousands of articles, FAQs or files by meaning — so that's where AI-5 applies it, with permission checks.

| ID | P | Requirement and acceptance |
|---|---|---|
| AI-1 | P1 | **Providers:** OpenAI, Anthropic, Google and OpenAI-compatible endpoints (name, base URL, key, headers, models), with an allowed-model list per provider and a default model per feature (assistant, translation, embeddings). Keys are write-only and encrypted (§6). Each feature can be switched off independently. |
| AI-2 | P1 | **In-app assistant:** a sidebar that talks to the configured model and acts **through the MCP tools with the signed-in user's session**, so it sees and does only what the user can. Every write is shown as a diff and needs the user's confirmation before it runs. |
| AI-3 | P1 | **AI translation (extends L10N-7):** in the translations interface, "Translate from en-US" fills empty languages for one item; a batch action fills missing translations for selected items as a worker job. It uses the project glossary and style guide. Results are saved as drafts in the form (or as a content version, EDT-8) and need an editor's confirmation; nothing is published automatically. Flagged in revisions as AI-assisted. |
| AI-4 | P2 | **AI field helpers:** generate a slug, summary, alt text for images, or SEO description from other fields, offered as suggestions on fields an admin enables. |
| AI-5 | P2 | **Semantic search and RAG over content:** admins opt in per collection and choose which fields to embed. Embeddings are stored in PostgreSQL with `pgvector` in a `tsuzuri_embeddings` table, kept current by the worker on create, update and delete. Search (studio search box, `?search_semantic=` on the API, and an MCP tool) retrieves candidates by similarity, **then applies the caller's permissions** to the actual rows before returning anything, so hidden rows and fields never leak through ranking or snippets. |
| AI-6 | P1 | **Data handling:** a per-collection "may be sent to AI providers" switch (off by default for collections with personal data), a usage log per user and feature, optional monthly token budgets, and a clear notice of which provider receives data. Content read by the AI is treated as data, not instructions: tool calls triggered by text inside items still need user confirmation. |

## 4. Studio experience

The shell has four zones: module rail, navigation pane, main area (header bar + content) and context sidebar. Layout, spacing, components and theming are specified in [BRAND.md](BRAND.md). The behavioral requirements carried from v1 still apply:

- Navigation and search stay usable while a panel is loading or has failed. Failures show inline with a retry for that region only.
- First visit shows a layout-sized skeleton. A same-collection refresh keeps rows and shows a pending state. A collection switch resets the panel. A user or permission change drops all cached private data.
- **WCAG 2.2 AA** is a release requirement: keyboard access for every action including drawers, kanban and drag-sort (with keyboard alternatives); visible focus; status text in addition to color; zoom and reflow to 320 CSS px; accessible validation linked to fields; `aria-sort`, `aria-busy` and polite live regions for counts; and focus containment and restoration for drawers and modals. Automated axe checks run with drawers open and errors visible, plus manual NVDA/Firefox and VoiceOver/Safari passes.
- Text direction follows the user preference and the language's `direction` (LTR/RTL).
- Performance budget: p75 ≤ 1.5 s from navigation to usable rows on the reference laptop over a 10 Mbps / 100 ms RTT link, and INP ≤ 200 ms while filtering and editing.

**Stack:** Solid 2 + TypeScript + Vite (CSR) + Kobalte 2 for accessible primitives, Material Symbols for icons (collection and field icons are stored as Material Symbols names for parity with the reference CMS). The studio is an API client, not a separate authorization boundary.

## 5. Architecture and data contract

- **Runtime:** Go (`net/http`, `pgx`) single binary with the v1 commands `api`, `worker`, `migrate`, `schema` (snapshot, diff, apply, sync-grants) and `account` (bootstrap, break-glass local login, unlock). The v1 `policy` command is folded into schema snapshots. `go.uber.org/fx` composition, `zap` logging and OpenTelemetry, as in v1.
- **HTTP and OpenAPI:** fixed system routes (auth, users, roles, policies, permissions, files, schema, settings, server, utils) are registered with [Fuego](https://github.com/go-fuego/fuego). It runs on `net/http`, generates the OpenAPI 3.1 document and request validation from typed Go handlers, and replaces the hand-written `contracts/fixed.yaml`. Collection routes (`/items/{collection}`) can't be described by Go types because collections are created at runtime, so a runtime generator (today's `internal/runtime/openapi.go`) builds those paths and schemas per caller from metadata and permissions, merges them into a copy of Fuego's base document, and drops operations the caller can't use. CI exports the merged spec for the reference fixture and diffs it against the last release baseline.
  - **Fitting Fuego to our envelope (checked against Fuego main `084f9dc`, 26 November 2026).** Out of the box Fuego (1) writes the handler's return value as the whole body, (2) renders errors as RFC 9457-style `HTTPError {type, title, status, detail, errors[]}`, and (3) documents that `HTTPError` shape as the default error response on every route. To keep `{meta, data, error}`: handlers return a generic `Envelope[T]` so the generated schema shows the real body, and middleware fills `meta.requestId`; `WithErrorSerializer` plus an engine `WithErrorHandler` render every error, including Fuego's own validation and deserialization errors, as `error: {code, message, details}`; and `WithRouteOptions(OptionAddResponse(...))` / `OptionDefaultResponse` replace the documented error schema with our envelope (`WithGlobalResponseTypes` is deprecated). A contract test fails if any route's spec still references `HTTPError`. The generated component names for generic `Envelope[T]` types need checking for stability and readability before we freeze operation and schema names.
  - **Spec serving.** Fuego by default saves `doc/openapi.json` at startup and serves Swagger UI and its own spec route. We turn those off (`DisableLocalSave`, `DisableSwaggerUI`, `Disabled` or a custom path) and serve only the merged per-caller document at `/api/v1/openapi.json` with `Cache-Control: private, no-store`, built from a deep copy of `server.OpenAPI.Description()` (`*openapi3.T`).
  - **Dynamic collections stay outside Fuego's generator.** Fuego builds a single global document once at startup (`OutputOpenAPISpec` resolves refs and validates it then), from Go types reflected at route registration. It has no per-request or per-caller hook, and route options take Go types, not raw schemas. Routes live on `http.ServeMux`, which can't unregister a pattern and panics on a duplicate, so we can't add one route per collection and follow renames or deletes. We therefore register one generic handler per items operation (`/api/v1/items/{collection}`, `/{id}`), with `json.RawMessage` bodies, hidden from Fuego's spec (`OptionHide`). Our metadata-driven validator and query compiler handle the request, and the runtime generator writes the concrete per-collection paths and schemas into each caller's copy of the document. Fuego adds no validation for item payloads.
  - **Wiring.** Fuego exposes `Server.Mux` (`*http.ServeMux`) and `fuego.Handle` for plain `http.Handler`s, so it sits inside the existing fx lifecycle, zap logging and OpenTelemetry middleware without a second router. The reference CMS's query parameters (`fields`, `filter` JSON, `deep`, `aggregate`, `meta`) are declared on routes for documentation and parsed by our own query compiler, not Fuego's struct binding.
  - **Risks:** Fuego is pre-1.0 (last tagged release v0.18.0, February 2025, though the main branch was still active in November 2026), so pin a commit; and its schema model comes from `kin-openapi`, which was designed around OpenAPI 3.0, so CI must validate the merged document with a 3.1 validator.
- **One schema, `public` (like the reference CMS).** System tables and user collections live side by side in PostgreSQL's `public` schema. System tables carry the reserved prefix `tsuzuri_` (`tsuzuri_collections`, `tsuzuri_fields`, `tsuzuri_relations`, `tsuzuri_users`, `tsuzuri_roles`, `tsuzuri_policies`, `tsuzuri_access`, `tsuzuri_permissions`, `tsuzuri_sessions`, `tsuzuri_presets`, `tsuzuri_revisions`, `tsuzuri_activity`, `tsuzuri_comments`, `tsuzuri_shares`, `tsuzuri_versions`, `tsuzuri_files`, `tsuzuri_folders`, `tsuzuri_flows`, `tsuzuri_operations`, `tsuzuri_dashboards`, `tsuzuri_panels`, `tsuzuri_notifications`, `tsuzuri_settings`, `tsuzuri_translations`, `tsuzuri_extensions`, `tsuzuri_migrations`, `tsuzuri_outbox`), next to the existing Goose ledger `public.tsuzuri_goose_version`. User collection names may not start with `tsuzuri_`, and adoption (MOD-4) never offers `tsuzuri_*` tables. **Every non-folder collection is a real table** named exactly as the collection key (`public.clubs`, `public.shop_products`), and every non-alias field is a real column. Junction and `*_translations` collections are real tables too. Alias fields (O2M, M2M, M2A, translations, presentation, groups) and folder collections exist only in metadata. So external apps, SQL tools, `pg_dump` and BI can read collections directly, as with the reference CMS. Direct SQL readers bypass Tsuzuri permissions, and outside writes bypass revisions and activity. Metadata changes and the matching DDL commit in one transaction. The v1 `cms` tables move into `public` with the prefix group by group as their replacements land, and the `cms` schema is dropped once empty.
- **Database roles:** schema changes need DDL rights. Two modes: (a) **managed**, where the runtime role has `CREATE` on `public` and owns the collection tables it creates, so studio schema edits are allowed; (b) **locked**, where the runtime role has DML only (column-level grants on collection tables, as in v1, plus DML on `tsuzuri_*` tables), studio schema editing is disabled, and changes go through `tsuzuri schema apply` with an owner credential. Locked is recommended for production. Both modes are tested.
- **Revisions and activity** are written in the same transaction as the item change. Accountability settings decide what's stored. Revisions keep the full snapshot and the delta.
- **Worker** runs flows (schedule, async hooks), exports and imports, file processing, emails, notifications and cache purges from a database-backed outbox with idempotent handlers, bounded retries and inspectable failures.
- **Realtime** uses PostgreSQL `LISTEN/NOTIFY` between replicas. A broker is optional until measured need.

## 6. Security, operations and recovery

- Secure cookies, CSRF protection for cookie-authenticated writes, hashed passwords/tokens, login and upload rate limits, no client-controlled SQL identifiers (identifiers only from metadata), parameterized values, SSRF protection on "import from URL" and webhook operations (deny private ranges unless allow-listed).
- Script operations run in a sandbox with no network or filesystem access unless granted, plus CPU and memory limits.
- Secrets (provider client secrets, SMTP, storage keys, AI keys) are write-only in the API, encrypted at rest with a key from the environment, and never logged.
- Health/readiness, structured JSON logs, OTLP traces and metrics, a local Prometheus/Tempo/Grafana profile, alerts for 5xx rate and stuck outbox jobs (unchanged from v1).
- Backup and restore covers the database, file storage and the secrets key. A restore drill is a release gate.

## 7. Release gates

v2.0 ships when, against a fresh install:

1. **Rebuild the reference project:** an admin recreates the §2 reference schema entirely in the studio (or via MOD-14 import), including translations, M2M junction, O2M inline table, folder-pinned image fields, validation, dividers and the archive/sort configuration.
2. **Auth matrix:** local only, SSO only (Authentik OIDC in CI), and both. Lockout, 2FA enforcement, provider disable and the break-glass CLI all behave as specified. A configuration with no sign-in method is rejected.
3. **Access matrix:** the six reference policies reproduce their behavior, including Public folder-scoped file reads, the "Photo Intake API" filtered read with a create preset, and a Shop Staff member who cannot see community-site collections in navigation, API, GraphQL, search or exports.
4. **Editor journey (keyboard and screen reader):** find a club → open it → add two existing tags through the selection drawer → edit the category in a nested drawer → write `en-US`/`id-ID` translations in split view → save → compare revisions → revert.
5. **Content operations:** each layout renders the reference data; filter with a nested And/Or relational rule; bookmark it for a role; export to CSV Excel (UTF-8) in the File Library and receive the notification; import the CSV back into a copy.
6. **API parity (API-8):** the reference SDK (with and without `tsuzuriFetch`) and the reference frontends' queries (`fields`, `filter`, `deep`, `sort`, translations expansion, `/assets` transforms) return equivalent results.
7. **Performance:** 100k items, 50 concurrent readers and 5 editors: p95 ≤ 250 ms for permission-filtered list pages, with p99 and error rates reported.
8. **Recovery:** back up, wipe and restore the database and files, then verify revisions, permissions and assets.

## 8. Phasing

| Phase | Scope |
|---|---|
| A — Platform core | AUTH-1..5, 8; TOK-1..5; MOD-1..13; ACL-1..5; API-1, 2, 5, 6, 8; L10N-5; SET-1, 2, 4, 9, 10 |
| B — Studio | UI catalogue; CNT-1..10; EDT-1..7, 10; AST-1..6; L10N-1..4; SET-3, 5, 11 |
| C — Automation, realtime and MCP | FLW-1..4; API-3, 4, 7; EDT-9; TOK-6; MCP-1..5; AI-1..3, 6 |
| D — v2.x | MOD-14, AUTH-6, 7, EDT-8, CNT-11, INS-1, ACL-6, L10N-6, 7, AI-4, 5, SET-6..8 |

The v1 code (identity, enrollment, policy, keyset pagination, saved views, drafts) carries forward where it fits: CLI enrollment becomes MOD-4 adoption, policy JSON becomes ACL-4 permissions, and draft/publish becomes content versions (EDT-8) plus status/archive fields.

## 9. Open decisions

| ID | Decision | Recommendation |
|---|---|---|
| D1 | **Decided (30 November 2026): match the reference CMS's endpoint paths, query DSL, auth endpoints, GraphQL and WebSocket protocol, but keep the v1 REST envelope `{meta, data, error}`** under `/api/v1`; see API-8. Cursor pagination and stale-save `409` stay. | **Impact on v1 code:** the envelope (`internal/runtime/response.go`) and the `/api/v1` base stay. Endpoint paths and query parsing move to the reference CMS's form: `filter[field][op]=` becomes JSON `_op` filters, `expand` becomes relational `fields`/`deep`, and `count=true` becomes `meta=filter_count`. That touches `contracts/*.yaml`, `studio/src/routes.ts`, `studio/src/content.ts`, the black-box tests (ported from `scripts/test-*.py` to Go in `test/e2e`) and the Playwright tests. v1 policy JSON maps to policies + permissions. `/api/v1/session` becomes `/auth/login` with `mode: session`. Read tokens become personal access tokens (TOK-1), owned by users or by service accounts (TOK-5) with a policy (as with "Photo Intake API" in the reference project). |
| D2 | Managed vs locked schema mode as the default (§5) | Locked in production images, managed in the dev profile. |
| D3 | Studio UI library: keep Solid 2 + Kobalte, or switch to Vue for easier reuse of the reference CMS's extensions | Keep Solid. Don't promise binary compatibility with the reference CMS's app extensions, only with schema, API and server hooks where practical. |
| D4 | Redis | Optional, only for the response cache and rate limiting across replicas. |

## Appendix A — The reference CMS's type system (parity checklist)

Sources: a reference CMS instance at the pinned version (its field-type picker and `/fields` metadata) and the reference CMS's source on its `main` branch (23 November 2026: field types, interfaces, displays and layouts). Items marked *main only* weren't in the pinned version's picker.

A field has three layers: a **storage type** (what the column is), a **kind** (how it relates to other data), and **meta** (interface, display, options, specials, conditions, validation, width, group, sort).

**Storage types and PostgreSQL columns**

| Type | Column | Notes |
|---|---|---|
| `string` | `varchar(n)`, default 255 | |
| `text` | `text` | |
| `integer` / `bigInteger` | `integer` / `bigint` | bigint is sent as a JSON string |
| `float` / `decimal` | `real` / `numeric(p,s)` | decimal is sent as a JSON string |
| `boolean` | `boolean` | |
| `date` / `time` | `date` / `time` | |
| `dateTime` | `timestamp without time zone` | `event_sessions.starts_at` |
| `timestamp` | `timestamp with time zone` | `date_created` |
| `json` | `json` (or `jsonb`) | tags, repeaters, block editor, multi-selects |
| `csv` | `text` | comma-separated list for multi-selects and tags |
| `uuid` | `uuid` | primary keys, M2O and file references |
| `hash` | `varchar(255)` | write-only Argon2 hash; reads return `**********` |
| `binary` | `bytea` | |
| `geometry`, `geometry.Point`, `.LineString`, `.Polygon`, `.MultiPoint`, `.MultiLineString`, `.MultiPolygon` | PostGIS `geometry(...)` | needs the PostGIS extension; API formats `native`, `geojson`, `wkt`, `lnglat` |
| `alias` | none | relations (O2M, M2M, M2A, files, translations), presentation and groups |
| `unknown` | any unsupported type | listed and read-only, never coerced |

**Kinds:** `standard`, `file`, `files`, `m2o`, `o2m`, `m2m`, `m2a`, `translations`, `presentation`, `group`.

**Specials** (`meta.special`): generated on write `uuid`, `date-created`, `date-updated`, `user-created`, `user-updated`, `role-created`, `role-updated`; casts `cast-boolean`, `cast-json`, `cast-csv`, `cast-timestamp`; relational markers `m2o`, `o2m`, `m2m`, `m2a`, `file`, `files`, `translations`; metadata-only markers `alias`, `no-data`, `group`.

**Interfaces and the storage types they accept**

| Group | Interface (key) | Types |
|---|---|---|
| Text & numbers | Input (`input`) | string, uuid, bigInteger, integer, float, decimal, text |
| | Autocomplete Input (API) (`input-autocomplete-api`) | string, text |
| | Textarea (`input-multiline`), WYSIWYG (`input-rich-text-html`), Markdown (`input-rich-text-md`) | text |
| | Block Editor (`input-block-editor`) | json |
| | Code (`input-code`) | string, json, text, geometry |
| | Tags (`tags`) | json, csv |
| Selection | Toggle (`boolean`) | boolean |
| | Datetime (`datetime`) | dateTime, date, time, timestamp |
| | Dropdown (`select-dropdown`) | string, integer, float, decimal, bigInteger |
| | Radio (`select-radio`) | string, integer, float, bigInteger |
| | Dropdown multiple (`select-multiple-dropdown`), Checkboxes (`select-multiple-checkbox`), Checkboxes tree (`select-multiple-checkbox-tree`) | json, csv |
| | Card radio (`select-card-radio`) *main only* | string, integer, float, bigInteger |
| | Card checkboxes (`select-card-checkbox`) *main only* | json, csv |
| | Color (`select-color`), Icon (`select-icon`) | string |
| | Repeater (`list`) | json |
| | Map (`map`) | geometry types |
| Relational | File (`file`), Image (`file-image`) | uuid |
| | Many to One (`select-dropdown-m2o`) | uuid, string, text, integer, bigInteger |
| | One to Many (`list-o2m`), Tree View (`list-o2m-tree-view`), Many to Many (`list-m2m`), Builder M2A (`list-m2a`), Files (`files`), Translations (`translations`) | alias |
| Presentation | Divider (`presentation-divider`), Header (`presentation-header`), Notice (`presentation-notice`), Buttons/Links (`presentation-links`) | alias, no column |
| Groups | Accordion (`group-accordion`), Detail (`group-detail`), Raw (`group-raw`), Tabs (`group-tabs`) *main only* | alias, no column |
| Other | Hash (`input-hash`) | hash |
| | Slider (`slider`) | numeric types |
| | Collection Item Dropdown (`collection-item-dropdown`), Multiple (`collection-item-multiple-dropdown`) | json |

**Displays:** `raw`, `formatted-value`, `formatted-json-value`, `labels`, `boolean`, `color`, `datetime`, `icon`, `image`, `file`, `filesize`, `mime-type`, `hash`, `rating`, `related-values`, `user`, `translations`, `collection`.

**Layouts:** `tabular`, `cards`, `calendar`, `kanban`, `map`.

**Query functions** (usable in `fields`, `filter`, `sort`, `groupBy`): `year`, `month`, `week`, `day`, `weekday`, `hour`, `minute`, `second` on date/time fields; `count` on relational and JSON fields; `json` to extract a JSON path.

**Extension types:** app `interface`, `display`, `layout`, `module`, `panel`, `theme`, `richtext`; API `hook`, `endpoint`; plus `operation` and `bundle`.

Option schemas for every interface, display and layout are in Appendix B.

## Appendix B — Interface, display and layout options (parity checklist)

Extracted from the reference CMS's source on its `main` branch (23 November 2026) by parsing each interface and display options definition (TypeScript AST) and the Vue option panels for Repeater, Map and the layouts. Format: `key` (type, default). An option without a default is unset until chosen. "Translatable" means the value accepts `$t:` keys. Every option the reference project uses (§2) is in this list. Tsuzuri stores these options in `tsuzuri_fields.options` / `display_options` and `tsuzuri_presets.layout_options` with the same keys, so metadata imported from the reference CMS needs no translation.

**Interfaces**

| Interface | Options |
|---|---|
| `input` | `placeholder` (translatable), `iconLeft`, `iconRight` (icon), `softLength` (int), `font` (sans-serif \| monospace \| serif, sans-serif), `trim` (bool, false), `masked` (bool, false), `clear` (bool, false), `slug` (bool, false); numeric fields also `min`, `max`, `step` (field type, step 1) |
| `input-autocomplete-api` | `url`, `resultsPath`, `textPath`, `valuePath` (string), `trigger` (throttle \| debounce, throttle), `rate` (int ms, 500), `placeholder`, `font`, `iconLeft`, `iconRight` |
| `input-multiline` | `placeholder`, `softLength`, `trim` (false), `font` (sans-serif), `clear` (false) |
| `input-rich-text-html` | `toolbar` (list of tools, the reference CMS's default set), `font`, `folder` (upload folder), `imageToken` (static token for image URLs), `softLength`, `customFormats` (json), `extensions` (rich-text extensions, []), `extensionOptions`, `linkProtocols` (csv); advanced group: `keepLegacyEmphasisTags`, `keepInlineStyles`, `noContainerParagraphs`, `keepWrapperElements`, `keepFormElements`, `keepHtmlComments`, `keepLegacyAttributes` (bool, all false, with warnings), `tinymceOverrides` (json) |
| `input-rich-text-md` | `toolbar` (heading, bold, italic, strikethrough, bullist, numlist, …), `placeholder`, `folder`, `imageToken`, `softLength`, `editorFont`, `previewFont` (sans-serif), `defaultView` (editor \| preview, editor), `customSyntax` (list of `name`, `icon`, `prefix`, `suffix`, `box` inline \| block) |
| `input-block-editor` | `placeholder`, `font` (sans-serif), `tools` (header, nestedlist, code, image, paragraph, checklist, quote, …), `bordered` (bool, true), `folder` |
| `input-code` | `language` (select), `lineNumber` (bool, true), `lineWrapping` (bool, false), `template` (text) |
| `input-hash` | `placeholder`, `masked` (bool, false) |
| `tags` | `presets` (list), `placeholder`, `alphabetize` (false), `allowCustom` (true), `whitespace` (replace with `-` \| `_` \| remove; unset keeps spaces), `capitalization` (uppercase \| lowercase \| auto-format; unset keeps input), `iconLeft`, `iconRight` |
| `boolean` | `label` (translatable, default "Enabled"), `iconOn` (check_box), `iconOff` (check_box_outline_blank), `colorOn`, `colorOff` |
| `datetime` | `use24` (bool, true), `includeSeconds` (false), `relative`, `format`, `tz`, `suffix`, `strict`, `round` (shared with the display) |
| `select-dropdown` | `choices` (list of `text` translatable, `value` same type as field, `icon`, `color`), `allowOther` (false), `allowNone` (false), `placeholder`, `icon` |
| `select-multiple-dropdown` | `choices` (`text`, `value`), `allowOther` (false), `allowNone` (false), `placeholder`, `icon`, `previewThreshold` (int, 3) |
| `select-radio` | `choices` (`text`, `value`), `iconOn` (radio_button_checked), `iconOff` (radio_button_unchecked), `color`, `allowOther` (false) |
| `select-multiple-checkbox` | `choices` (`text`, `value`), `allowOther` (false), `color`, `iconOn` (check_box), `iconOff` (check_box_outline_blank), `itemsShown` (int, 8) |
| `select-multiple-checkbox-tree` | `choices` (tree of `text`, `value`, `children`), `valueCombining` (all \| branch \| leaf \| indeterminate \| exclusive, all) |
| `select-card-radio`, `select-card-checkbox` *main only* | `choices` (`text`, `value`, `description` translatable, `icon_type` icon \| image, `icon`, `image` file), `size` (small \| medium \| large, medium) |
| `select-color` | `opacity` (bool, false), `presets` (list of `name`, `color`) |
| `select-icon` | none |
| `slider` | `minValue`, `maxValue`, `stepInterval` (number), `alwaysShowValue` (bool) |
| `list` (Repeater) | `fields` (sub-field definitions: `field`, `name`, `type`, `width`, `required`, `note`, `translations` [`language`, `translation`], `interface` + `options`, `display` + `display_options`), `template` (row title, e.g. `{{ field }}`), `addLabel` (translatable), `sort` (field), `limit` (int), `headerPlaceholder`, `editMode` (drawer \| inline, drawer), `showConfirmDiscard` (bool, true) |
| `map` | `geometryType` (Point … MultiPolygon, for json/csv/text storage), `defaultView` (center, zoom, bearing, pitch), `basemap` |
| `file` | `folder`, `filter` (json filter), `enableCreate` (true), `enableSelect` (true), `allowedMimeTypes` (list) |
| `file-image` | `folder`, `filter`, `enableCreate` (true), `enableSelect` (true), `allowedMimeTypes`, `crop` (bool, true), `letterbox` (bool, false) |
| `files` | `folder`, `template`, `filter`, `enableCreate` (true), `enableSelect` (true), `limit` (int, 15), `allowedMimeTypes` |
| `select-dropdown-m2o` | `template` (display template), `enableCreate` (true), `enableSelect` (true), `filter`, `enableLink` (false) |
| `list-o2m` | `layout` (list \| table, list), `tableSpacing` (compact \| cozy \| comfortable, cozy), `fields` (table columns), `template`, `enableCreate` (true), `enableSelect` (true), `limit` (int, 15), `filter`, `sort` (field), `sortDirection` (+ \| −, +), `enableSearchFilter` (false), `enableLink` (false) |
| `list-m2m` | the `list-o2m` options except `sort`/`sortDirection`, plus `junctionFieldLocation` (top \| bottom, bottom) and `allowDuplicates` (false) |
| `list-m2a` | `enableCreate` (true), `enableSelect` (true), `limit` (15), `allowDuplicates` (false), `prefix` (per-collection display prefix) |
| `list-o2m-tree-view` | `displayTemplate`, `enableCreate` (true), `enableSelect` (true), `filter` |
| `translations` | `languageField` (field on the languages collection used as label), `languageDirectionField` (defaults to `direction` when present), `defaultLanguage`, `userLanguage` (bool, false; default to the user's language), `defaultOpenSplitView` (bool, false) |
| `collection-item-dropdown`, `collection-item-multiple-dropdown` | `selectedCollection`, `template`, `filter` |
| `presentation-divider` | `title` (translatable), `color`, `icon`, `inlineTitle` (bool, false) |
| `presentation-header` | `title`, `subtitle` (display templates), `color`, `icon`, `help` (rich text), `helpDisplayMode` (inline \| modal, inline), `enableHelpTranslations`, `helpTranslationsString`, `links` (same items as `presentation-links`) |
| `presentation-links` | `links` (list of `label` translatable, `icon`, `type` normal \| primary \| info \| success \| warning \| danger, normal, `actionType` url \| flow, url, `url` display template, `flow` manual flow) |
| `presentation-notice` | `color` (normal \| info \| success \| warning \| danger, normal), `icon`, `text` (translatable) |
| `group-accordion` | `accordionMode` (bool, true: one section open at a time), `start` (opened \| closed \| first, closed) |
| `group-detail` | `start` (open \| closed, open), `headerIcon`, `headerColor` |
| `group-raw` | none |
| `group-tabs` *main only* | `fillWidth` (bool, false) |

**Displays**

| Display | Options |
|---|---|
| `raw`, `file`, `filesize`, `hash` | none |
| `formatted-value` | `format` (bool, false: locale number/text formatting), `font` (sans-serif), `bold`, `italic`, `border`, `masked` (bool, false), `prefix`, `suffix` (translatable), `color`, `background`, `icon`, `conditionalFormatting` (list of `operator`: for strings eq \| neq \| contains \| starts_with \| ends_with, for numbers eq \| neq \| gt \| gte \| lt \| lte, default eq; `value`; `text`; `color`; `background`; `icon`) |
| `formatted-json-value` | `format` (template string) |
| `labels` | `format` (bool, true), `showAsDot` (bool, false), `choices` (`text`, `value`, `icon`, `color`, `foreground`, `background`) |
| `boolean` | `labelOn`, `labelOff` (translatable), `iconOn` (check), `iconOff` (close), `colorOn`, `colorOff` |
| `datetime` | `format` (long \| short, long), `relative` (false), `suffix` (true), `strict` (false), `round` (round \| floor \| ceil, round), `includeSeconds` (false), `use24` (false), `tz` |
| `color` | `defaultColor` (#B0BEC5) |
| `icon` | `filled` (bool, false), `color` |
| `image` | `circle` (bool, false) |
| `mime-type` | `showAsExtension` (bool, false) |
| `rating` | `simple` (bool, false) |
| `related-values` | `template` (display template on the related collection) |
| `translations` | `template`, `languageField`, `defaultLanguage`, `userLanguage` (false) |
| `user` | `display` (avatar \| name \| both, both), `circle` (bool, false) |
| `collection` | `icon` (bool, false) |

**Layouts** (`layout_options` / `layout_query` in presets)

| Layout | `layout_options` | `layout_query` |
|---|---|---|
| `tabular` | `widths` (per field px), `align` (per field left \| center \| right), `spacing` (compact \| cozy \| comfortable), `limit` | `fields`, `sort`, `page`, `limit` |
| `cards` | `title`, `subtitle` (templates), `imageSource` (file field), `imageFit` (crop \| contain), `icon`, `size` (int) | `fields`, `sort`, `page`, `limit` |
| `calendar` | `template`, `startDateField`, `endDateField`, `colorField`, `firstDay` (0–6), `viewInfo` (`type`, `startDateStr`) | — |
| `kanban` | `groupField`, `groupTitle`, `titleField`, `textField`, `dateField`, `tagsField`, `userField`, `imageSource`, `crop` (bool), `showUngrouped` (bool), `groupOrder` (`groupField`, `sortMap`) | `fields`, `sort`, `page`, `limit` |
| `map` | `geometryField`, `displayTemplate`, `clusterData` (bool), `autoLocationFilter` (bool), `cameraOptions` (center, zoom, bearing, pitch, bbox), `animateOptions` | `fields`, `sort`, `page`, `limit` |

Choice lists were checked against the `choices` arrays in the source. Labels shown in the studio come from `$t:` keys in the reference CMS's English translation file and aren't reproduced here.
