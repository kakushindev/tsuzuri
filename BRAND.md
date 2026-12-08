# Tsuzuri — brand and design guidelines

Companion to the [PRD](PRD.md). This guide covers the Tsuzuri brand (product name, mark, default palette, voice) and the studio design system (tokens, layout, components, theming), which every project can re-skin within accessibility limits.

Status: v2 draft, 6 December 2026. All contrast ratios below were computed with the WCAG 2.x relative-luminance formula.

## 1. Brand essence

**Tsuzuri (綴り)** means "spelling" or "binding together", from *tsuzuru* (綴る): to write, compose, or stitch pages into a book. The product binds a raw database into something people can read, shape and publish. The idea of a thread and a binding drives the mark and the accent use. The visual tone is calm, precise and quietly crafted: a tool you work in all day, not a billboard.

| Attribute | We are | We are not |
|---|---|---|
| Character | Precise, calm, trustworthy | Playful, loud, decorative |
| Craft | Considered details, consistent rhythm | Ornament for its own sake |
| Voice | Plain, direct, helpful | Jargon-heavy, cute, apologetic |

**Naming.** Full name "Tsuzuri by KakushinDev" (first mention, about pages, login footer). Short name "Tsuzuri". Surfaces: **Tsuzuri Studio** (the web app), **Tsuzuri API**, and `tsuzuri` (CLI, lowercase, in code font). Never "TSUZURI", "Tsuzuri CMS" or "Tsuzuri.io".

## 2. Mark and wordmark

- **Mark:** a rounded square (radius 22% of its side) holding a "T" drawn as one thread: the crossbar, a stem that curls into an open loop, and a short Thread Amber stitch where the loop ends. The tile is Ink (`#18181B`) with a white thread; on dark surfaces the tile is white with an Ink thread. One-color version: the thread alone in `currentColor`. Files: `studio/public/brand/tsuzuri-mark.svg`, `tsuzuri-mark-light.svg`, `tsuzuri-mark-mono.svg`, and `studio/public/favicon.svg`; in the studio it is the `Mark` component (`studio/src/components/Logo.tsx`).
- **Wordmark:** "Tsuzuri" set in Geist SemiBold, tracking −1%. The "by KakushinDev" lockup sits in Geist Regular at 45% of the wordmark's cap height, in Foreground Subdued.
- **Clear space:** the height of the mark's inner stroke (about 25% of the mark) on every side. **Minimum size:** 16 px mark (favicon), 20 px for UI, 96 px wide for the wordmark lockup.
- **Don't** recolor the mark outside the palette, add effects (shadows, gradients, outlines), place the blue mark on blue or busy photos, or rotate or squash it.
- **Inside a project** the project's own logo (SET-4) replaces the Tsuzuri mark in the module rail and on the login page. "Powered by Tsuzuri" appears only in the login footer, at Foreground Subdued, and can be hidden on self-hosted installs.

## 3. Two-layer theming model

1. **Tsuzuri brand layer:** the defaults in this guide. Used on docs, the marketing site, installer and setup screens, error pages before a project loads, and every project that hasn't customized its appearance.
2. **Project layer:** what admins configure in Settings → Appearance: project color, logo, login foreground/background, favicon, public note, default appearance (auto/light/dark), light and dark theme choice, per-area overrides, and custom CSS. Users can also choose their own theme and overrides in their preferences (ACL-1).

Overrides are grouped by area, and the token names follow the same grouping (see §12): **globals, fonts, navigation, header, form, sidebar, public, popover, banner**. The structure is deliberately close to the reference CMS's theme schema so its imported themes map one-to-one (PRD MOD-14), but the default values are ours.

Built-in themes: **Tsuzuri Light** (default), **Tsuzuri Dark** (default dark), **Tsuzuri Minimal** (no tinted surfaces, hairline borders), **Tsuzuri Color Match** (navigation and header tinted from the project color).

## 4. Color

### 4.1 Brand palette

| Name | Hex | Use |
|---|---|---|
| Kakushin Blue | `#2F5BEA` | Primary actions, links, focus, selection. 5.52:1 on white, and white text on it is 5.52:1. |
| Kakushin Blue Deep | `#2448C2` | Hover/pressed states and primary text on tinted backgrounds. 7.55:1 on white. |
| Kakushin Blue Light | `#6E8CFF` | Primary in dark mode. 5.86:1 on Ink Night. |
| Ink | `#121B2B` | Headings and strong text. 17.25:1 on white. |
| Ink Night | `#0F1726` | Module rail; dark-mode background. |
| Thread Amber | `#F2A93B` | Decorative accent only (illustration, the login art thread, highlights on dark). 8.64:1 on Ink but only 2.0:1 on white, so **never** use it as text or a sole indicator on light surfaces. |

### 4.2 Semantic tokens

Light (Tsuzuri Light):

| Token | Value | Contrast and notes |
|---|---|---|
| `primary` | `#2F5BEA` | 5.52:1 on `background` |
| `primary-accent` | `#284BBA` (derived: 25% Ink mix) | hover/pressed, 7.48:1 |
| `primary-background` | `#EAEFFD` (derived: 10% mix) | selected rows, active chips. `primary` text on it is 4.8:1 |
| `primary-subdued` | `#9DB2F5` | disabled primary (paired with a non-color cue) |
| `secondary` | `#F2A93B` | decorative only |
| `foreground` | `#3D4A5C` | body text, 9.0:1 |
| `foreground-accent` | `#121B2B` | headings, labels, 17.25:1 |
| `foreground-subdued` | `#5F6E84` | helper text, metadata: 5.19:1 on white, 4.7:1 on `background-normal`, 4.33:1 on `background-accent` (so on accent surfaces use `foreground`) |
| `background` | `#FFFFFF` | main area, inputs |
| `background-subdued` | `#F7F9FC` | zebra rows, read-only inputs |
| `background-normal` | `#F1F4F9` | navigation pane, sidebar |
| `background-accent` | `#E6EBF2` | hover, active navigation item. `foreground` on it is 7.52:1 |
| `border-color-subdued` | `#EDF1F6` | decorative dividers only |
| `border-color` | `#DCE3EC` | decorative card borders and table dividers (not a component boundary) |
| `border-color-accent` | `#7D8BA0` | input and control boundaries, 3.46:1 against white (meets 1.4.11) |
| `success` | `#12805C` | 4.92:1 |
| `warning` | `#A15C00` | 5.19:1 |
| `danger` | `#C8283F` | 5.48:1; white text on it is 5.48:1; on `danger-background` `#FDECEE` it's 4.81:1 |
| `focus` | `#2F5BEA` | 3 px ring, 2 px offset |

Dark (Tsuzuri Dark):

| Token | Value | Contrast and notes |
|---|---|---|
| `background` | `#0F1726` | |
| `background-normal` | `#172033` | |
| `background-accent` | `#1F2A40` | |
| `background-subdued` | `#131C2D` | |
| `foreground` | `#C5CEDB` | 11.3:1 on `background`, 10.25:1 on `background-normal` |
| `foreground-accent` | `#F1F4F9` | |
| `foreground-subdued` | `#8593A8` | 5.75:1 on `background`, 5.22:1 on `background-normal` |
| `primary` | `#6E8CFF` | 5.86:1. Text on primary fills uses `#0F1726` (5.86:1). |
| `border-color-accent` | `#64748F` | input boundaries, 3.79:1 |
| `success` / `warning` / `danger` | `#3DD6A3` / `#FFB84D` / `#FF6B7F` | 9.69 / 10.43 / 6.54 on `background` |

Each status color also has `-background` (10% mix with background), `-subdued` (50% mix) and `-accent` (25% mix with Ink) variants, generated with `color-mix(in srgb, …)` like the primary.

### 4.3 Project color and the contrast guard

Admins pick any project color. The studio derives the primary family from it, then **guards contrast**:

1. **Fills:** if white on the project color is below 4.5:1, use the project color for large fills and icons and darken it in OKLCH (lightness steps of 2% at the same hue and chroma) until white text passes for button fills.
2. **Text and links:** if the project color on `background` is below 4.5:1, use a darkened shade for text, with the same method.
3. **Focus ring:** must reach 3:1 against both `background` and `background-normal`; if not, fall back to `foreground-accent`.
4. **Dark mode** repeats the checks against dark surfaces and lightens instead of darkening.

The worked example is a mid red, `#E5383B`: 4.23:1 on white, so it keeps brand fills for icons and indicators, while button fills and link text use the first OKLCH step that passes, `#DE3035` (4.59:1 against white, same hue; `studio/src/theme/contrast.ts` computes it and its tests pin it). The Appearance screen previews the derived shades and shows which ones were adjusted. An admin may switch the guard off per project, but only after a warning that names the failing pairs. The guard applies to theme overrides and custom CSS variables too; custom CSS selectors are the admin's responsibility and are flagged in the accessibility notes on the Appearance screen.

## 5. Typography

| Role | Family | Default weight |
|---|---|---|
| Sans (UI and body) | Geist, system-ui fallback | 400 body, 500 UI |
| Display (titles, banners) | Geist | 600 |
| Monospace (keys, code, IDs, logs) | Geist Mono | 400 |
| Serif (optional reading surfaces, WYSIWYG preview) | Source Serif 4 | 400 |

All four are theme tokens (`fonts.sans`, `fonts.display`, `fonts.monospace`, `fonts.serif`) and can be overridden per project.

| Style | Size / line height | Weight | Use |
|---|---|---|---|
| Header title | 20 / 28 | 700 | Page title in the header bar |
| Header breadcrumb | 12 / 16 | 500 | Above the title ("Content", "Settings › Data Model"), `foreground-subdued` |
| Section heading | 16 / 24 | 600 | Sidebar sections, form groups, divider titles |
| Field label | 14 / 20 | 600 | Form labels, `foreground-accent`. A required marker `*` follows the label in `danger`. |
| Body / input | 14 / 20 | 400 | Inputs, table cells, paragraphs |
| Small / meta | 12 / 16 | 500 | Counts, helper text, timestamps |
| Code | 13 / 20 | 500 | Field keys, slugs, logs, collection keys in Data Model |

Use sentence case for UI text, tabular numerals in tables and counts, and never go below 12 px.

## 6. Layout

### 6.0 Studio look (December 2026 rework)

The studio is quiet and neutral: a white page, a barely tinted chrome, hairlines for structure. Colour is kept for the primary action, focus and status. It should read as its own product, not as a re-skin of another CMS.

- **Names.** Modules are Content, Users, Files and Settings. Settings pages are Project, Appearance, Schema, Access policies, Translations, Automations, AI, MCP, Activity and System logs. The right-hand panel is "Details".
- **Frame.** Rail, navigation pane, page and details panel sit edge to edge, divided by 1 px `border-color` hairlines. Nothing in the frame has a shadow; shadows belong to things that float over the page (menus, drawers, dialogs).
- **Neutrals** (§4.2) have no hue: page `#FFFFFF`, chrome `background-subdued` `#FAFAFA`, hover and current rows `background-accent` `#EBEBEE`, text `#3F3F46` / `#18181B` / `#62626B`. Dark: page `#0E0E10`, chrome `#121214`. Input borders are `#8C8C96` (3.3:1 on white).
- **Rail** (52 px) shares the chrome colour. Module buttons are 36 px with an 8 px radius; the current one gets a `background-accent` tile and a filled icon. The logo is the 28 px mark, or the project's own logo.
- **Navigation:** rows are 30 px, 13 px text, 6 px radius. The current row is `background-accent` with accent text at 500 weight; icons stay neutral. Children sit along a 1 px guide line. The search field sticks to the top while the tree scrolls; the project name stays fixed above it. The pane is resizable from 200 to 440 px by dragging its edge or with the arrow keys on the separator (Shift for bigger steps); double-click resets it. Width and scroll position are remembered.
- **Users** navigation lists all users, then roles (with user counts and "No role") and policies; choosing one filters the list.
- **Header:** 48 px, solid, with a hairline under it. Breadcrumb and title share one line ("Content / Articles"), 14 px, the title semibold. The primary action is the only filled button; under 600 px it shows its icon only and keeps its accessible name.
- **Controls:** buttons 32 px high (13 px, 500 weight, 6 px radius). Secondary buttons are white with a hairline border and an extra-small shadow. Inputs are 36 px (32 compact) with a 1 px border and a 3 px focus halo in the project color, plus the focus outline for keyboards. Checkboxes and radios are 16 px and drawn by the studio. On touch devices (`pointer: coarse`) buttons, inputs and navigation rows grow to 44 px and checkboxes to 20 px.
- **Selects** are drawn by the studio, not the browser: a field-styled button with the chosen option and a chevron, and a listbox popover with a check on the selected option. Keyboard, typeahead and positioning come from Kobalte.
- **Tables and chips.** Cards have an 8 px radius and no shadow. Table headers are 12 px on `background-subdued`; rows are divided by `border-color-subdued` hairlines and the row's title is a 500-weight link. Status chips are a white pill with a dot in the choice's colour and the text always shown.
- **Settings pages.** Root is `.settings` (792 px; `.settings.wide` 1000 px for pages with tables). Content sits in titled groups (`Section` component / `.settings-section`): a 15 px title, one optional line about it, an optional secondary action at the end of the title row; groups are divided by a hairline with 32 px above. Checkboxes use `.check-row` with the hint under the label. Each group is a card: a subdued header strip (title, optional secondary action, description on its own line under the title) and its fields below; tables and lists run flush inside the card. The column is centred. **Page actions live in the header**, as on content pages: `SaveBar` puts a round Save there (secondary and disabled until something changed, then primary; confirmed by a toast) and list pages put Create there with `HeaderActions`. Values to copy (URLs, snippets) use `CopyField`. A setup sequence uses `.steps`; destinations use `.link-list`.
- **Reordering.** Anything with an order is dragged by a grip at the start of its row (`SortHandle`, row marked `data-sort-item`): the row lifts, neighbours slide, Escape cancels. The grip is also the keyboard control (arrow keys move one step), so there are no separate up/down buttons. Used for fields, the schema tree (within siblings) and manually sorted tables. Board cards drag between columns; the card's select stays for keyboard and touch.
- **File picking.** Choosing a file opens a gallery, not a list: square thumbnails (a type icon when there is no preview) with title and "EXT · W×H · size", newest first, and a type filter (All, Images, Videos, Audio, Documents) beside the search. One click picks a single file; several are ticked and confirmed.
- **Previews and lightbox.** `FilePreview` asks the server for the box size times screen density (at most 2×, in 160 px steps, never above the original), falls back to the original and then to the type icon. The file drawer shows the whole image at its own shape on a checkerboard; clicking it, or a tile's view button, opens `Lightbox`: opaque stage, arrow keys or swipe to browse, click or the zoom button for 100%, a thumbnail strip, neighbours fetched ahead, Escape closes only the viewer.
- **Data types.** Type names, descriptions, filter operators and value previews come from `studio/src/lib/types.ts`; pages never compare type strings themselves. Geometry is GeoJSON in WGS 84 both ways; a point is edited as latitude and longitude.
- **Table sizing.** Every table sits in an `overflow-x-auto card` and is sized by its content: headers stay on one line, a cell wraps only once it reaches 360 px, and the card scrolls sideways on narrow screens. First and last cells get 16 px outer padding. Style comes from `.card table`, never per page.
- **List toolbar.** Every list starts with one `.table-toolbar` row: a `.search-field` (icon inside, 320 px max, full width under 600 px), then Filter, then Columns, with the page action or selection actions at the end. Search lives here, not in the header. Filter is a toggle button with a count badge; its panel takes its own row under the toolbar. Columns is a menu of checkable fields that stays open while toggling, plus "Reset columns".
- **List cells.** Formatted text (Markdown, HTML) is listed as plain words. Empty values are an em dash in subdued text. Yes/No carries a 16 px icon on the text line; "No" is subdued.
- **Pagination.** `.pager` is one 28 px row at every width: the range ("1–25 of 120 items") on the left; a borderless "25 per page" select and one bordered previous / "1 / 5" / next group on the right. No first/last buttons, no visible "Per page" label.
- **Relations.** In a list, a related item's name is a quiet button that opens a 480 px read-only sheet with its data and an "Open item" link. A many-to-one field is one field-shaped row that opens the picker; clear and open-link sit at its end, "Create new" under it. In the picker, one click picks a single item; several are ticked and confirmed with "Add n selected". Relation actions are secondary buttons.
- **Loading** shows a placeholder in the shape of what is coming (`Loading` in `components/Notice.tsx`): rows for lists, label-and-field pairs for forms. The first load shows the mark.
- **Text editors.** Markdown and WYSIWYG share one frame: a toolbar over the writing area. Markdown has Write and Preview; the preview is rendered by `lib/markdown.ts` (source HTML is escaped) and passed through the sanitizer. Ctrl/Cmd+B, I and K format the selection.
- **Drawers** are flush with the right edge, full height, over a 40% scrim; under 600 px they fill the screen. Confirmations are centered dialogs.
- **Small screens.** Below 1260 the details panel opens over the page from the header button. 600–959: the navigation pane opens over the page from the header's menu button. Under 600: the rail is a bottom bar and header actions wrap to a second row so the title stays readable. Overlays dim the page with a scrim and close on Escape or a click outside.
- **Page pattern.** Every page is the header title, an optional one-line description (`Shell`'s `description`), then sections with 15 px headings. Pages do not add their own intro paragraph.
- **Feedback.** A finished action is confirmed in a toast (`components/Toast.tsx`): bottom right, above the bottom bar on phones, gone after 4 s (errors 8 s), paused while hovered or focused. Save on an item is a secondary button until something changes; then it turns primary and the header shows "Unsaved changes".
- **Touch and platform.** On touch devices every control is at least 44 × 44 px. Buttons give under a press. The header, details header, menus and the phone bottom bar are translucent with a blur, and fall back to solid under `prefers-reduced-transparency` or `prefers-contrast: more`. The shell, drawers and toasts respect safe-area insets (`viewport-fit=cover`).

### 6.1 Studio shell

```
┌────┬──────────────┬───────────────────────────────────┬──────────────┐
│ R  │ Navigation   │ Header bar (60px)                 │ Context      │
│ a  │ pane         ├───────────────────────────────────┤ sidebar      │
│ i  │ (project,    │ Main content                      │ (accordion   │
│ l  │  search,     │ (layout / form)                   │  sections,   │
│    │  tree)       │                                   │  AI at foot) │
└────┴──────────────┴───────────────────────────────────┴──────────────┘
 60px  200–440px      fluid, form max 2 × 380px + 32px gap   284px
```

- **Module rail** (60 px, Ink Night): project logo tile on top (60×60, project color fill); module icons (Content, Users, Files, Insights, custom links, Settings); notifications bell and the current user's avatar at the bottom. Active module: `background-normal` tile with `foreground-accent` icon. Inactive: `#9AA8BC` (7.43:1); hover turns it white.
- **Navigation pane** (default 260 px, resizable 200–440, collapsible): project name + descriptor block, a "Search collection…" field, then the collection tree. Folders show a folder icon and chevron; collections show their icon in the project color. Truncated names get a tooltip and the full name in the header breadcrumb (PRD §2 gaps).
- **Header bar** (60 px, sticky, soft bottom shadow on scroll): back button (round, 44 px target), breadcrumb + title, bookmark toggle, then right-aligned actions: count "1–25 of 200 items", search/filter pill, primary round action (`+` create or `✓` save), and a sidebar toggle.
- **Details panel** (280 px, labelled "Details"): accordion sections whose content changes by page. Collection page: Layout options, Bookmarks, Auto refresh, Import and export, Automations. Item page: Revisions, Comments, Shares, Automations, Information. It opens and closes from a header button; closed, it takes no space (there is no icon strip).
- **Breakpoints:** ≥1260 the details panel is a column beside the page; below 1260 it opens over the page; 600–959 navigation becomes an overlay; <600 the rail becomes a bottom bar and drawers go full-screen. Reflow, never horizontal scrolling, down to 320 px.

### 6.2 Spacing, radius and elevation

- Spacing scale (4 px base): 4, 8, 12, 16, 20, 24, 32, 40, 48, 64. Page padding is 32 px (desktop) and 16 px (mobile).
- Form grid: two columns, column gap 32, row gap 40, column width 300 (220–380). Field widths are half, full or fill.
- Radius: 6 px for controls, cards, popovers and drawers' inner elements; 12 px for large media and the login card; round for icon buttons and avatars.
- Borders: 2 px for input boundaries (so focus and hover changes are visible), 1 px hairlines for table rows and dividers.
- Elevation: header shadow `0 4px 7px -4px rgb(18 27 43 / .2)`; popover `0 0 6px rgb(18 27 43 / .2), 0 0 12px 2px rgb(18 27 43 / .05)`; drawer `-4px 0 16px rgb(18 27 43 / .16)` with a scrim of Ink at 50%.

## 7. Components

| Component | Spec |
|---|---|
| **Buttons** | Primary (filled `primary`, white text, 44 px high, 6 px radius, 600 weight), Secondary (`background-accent` fill, `foreground-accent` text), Danger (filled `danger`), Outline/Ghost (2 px `border-color-accent`), and Round icon buttons (44 px; primary round for create/save). Disabled keeps its label and gets `aria-disabled` and a tooltip explaining why. Loading replaces the label with a spinner but keeps the width. |
| **Inputs** | 52–60 px high (52 inside the sidebar), 16 px padding, 2 px `border-color-accent`. Hover darkens the border; focus uses a `primary` border plus the focus ring. Optional left/right icons in `foreground-subdued`. Character counter bottom right. Read-only inputs use `background-subdued`. Errors: `danger` border, an icon + message under the field linked by `aria-describedby`, and the label stays the same color. |
| **Selects and dropdowns** | Native `select` for ≤ 7 static options; Kobalte combobox for searchable or relational choices. Menu items 40 px with an optional leading icon (the layout picker shows Calendar, Cards, Kanban, Map, Table with icons). |
| **Choice chips (Labels display)** | Pill, 24 px high, 12 px text, a 10% fill of the choice color with text darkened by the contrast guard, and an optional leading icon. Color is never the only signal: the label text is always shown. |
| **Tables** | Sticky header with sortable header buttons and `aria-sort`; columns are chosen from the toolbar's Columns menu. Row heights: compact 32, cozy 48 (default), comfortable 64. Leading checkbox column for selection. Empty cells show `--` in `foreground-subdued`. Truncated cell values get a tooltip. |
| **Cards layout** | Grid of 1:1 media tiles (sizes S/M/L), title + subtitle templates under the image, and a placeholder icon when there's no image (avatar for users, file-type icon for files). |
| **Kanban** | Columns per group value with title + count, 8 px gap cards showing title, text, image, date, user and tags. Keyboard move: select a card, press Space, use arrow keys, press Enter. |
| **Calendar / Map** | Month/week/day/list views with event chips in the project color; map pins with clustering and a selected-item card. |
| **Relational list (O2M/M2M)** | Bordered rows (52 px) rendered from the display template, with drag handle (if sortable), edit pencil, and remove (trash or ×). Below the list: **Create New** (primary) and **Add Existing** (primary outline) side by side. Empty state: notice row "No items". |
| **Selection drawer** | Right drawer, 856 px max (full width under 960). Header: collection breadcrumb, "Select Item", count, search/filter pill, confirm `✓`. Body: the same table component with checkboxes (multi) or radios (single), and a `+` column picker. The parent context is dimmed and stays visible on the left. Drawers stack with a 16 px offset per level, a close (×) button and `Esc` per level, and focus returns to the control that opened them. |
| **Drawers (item/field config)** | Same container. Field config uses a left tab list (Schema, Relationship, Field, Interface, Display, Validation, Conditions) and a content column. |
| **Modals** | For comparison and confirmation only: revision compare (two equal columns, a dashed divider, "Comparing to [Previous ⇄]" toggle in the footer, Cancel + Apply), and destructive confirms (title, consequence sentence, typed confirmation for collection delete). |
| **Notices** | 4 px left border in the status color, a 10% tinted background, a leading icon, and 14 px text. Variants: info (primary), success, warning, danger. Never color alone. |
| **Timeline (revisions/activity)** | Grouped by day with a sticky date label; 8 px dot in the project color; action in `foreground-accent` 600; time + user in `foreground-subdued`. |
| **Badges** | Count badge on icons (revisions, filters, notifications): 16 px circle in `danger` or `primary` with white 11 px bold text, plus an accessible label ("5 revisions"). |
| **Presentation divider** | Optional icon + title in the configured color (contrast-guarded), then a 2 px rule in that color at 40%. |
| **Empty states** | 64 px circle in `background-normal` with an outline icon, a 16/600 title, a one-line explanation, and one primary action ("Create Dashboard"). |
| **Loading** | Layout-sized skeletons (shimmer off under `prefers-reduced-motion`), `aria-busy` on the region, and a polite live region for the settled count. Inline "Loading…" text is only for sub-second states. |
| **Toasts** | Bottom-left, auto-dismiss 5 s (paused on hover/focus), never the only place an error is reported. |
| **Permission matrix** | Rows per collection; action chips Create/Read/Update/Delete/Share filled `primary` = all, half-tinted with a dot = custom, outline grey = none; hover shows a tooltip ("Full Read Access"); click opens All / None / Use Custom. Each chip's `aria-label` states its level. |

## 8. Iconography

- **Material Symbols Rounded**, weight 300, grade 0, optical size 20, filled variant only for the current module. Collection, field, role and policy icons are stored as Material Symbols names (e.g. `supervised_user_circle`).
- Sizes: 16 (rows, buttons, menus), 18 (default), 20 (rail and empty states).
- Icons that carry meaning have an accessible name; decorative icons are `aria-hidden`.

## 9. Public pages (login, invite, reset, share viewer)

- **Layout:** a split screen. On the left (min 420 px), a form column with the project logo (40×40 tile in the project color), project name and descriptor, then the sign-in options. On the right, the **public foreground** image over the **public background** (image or the default art). Under 960 px the art column becomes a 160 px header band.
- **Sign-in options order:** SSO provider buttons first (full-width, provider icon + "Sign in with Harbor ID"), then a divider "or", then the local email/password form, only if local login is enabled. If only local is enabled, no divider. If only one SSO provider is enabled and local is off, one large button (auto-redirect optional, PRD AUTH-3).
- **Errors:** inline above the form with a notice (danger), and provider-specific messages. Keep entered email on failure. Lockout states the retry path, never the attempt count.
- **Default art:** Ink Night background, a single Thread Amber line stitching across Kakushin Blue fields. Its animation respects `prefers-reduced-motion` and stops after 5 s.
- **Footer:** public note (Markdown, sanitized), language switcher, and "Powered by Tsuzuri" (hideable).

## 10. Motion

Motion is short, eased and only follows something the user did:

- **Hover and press:** 100–150 ms color changes.
- **Drawers:** in over 380 ms, sliding from the right with `cubic-bezier(.32,.72,0,1)`; out over 220 ms. The scrim fades in and out.
- **Dialogs, menus, popovers and tooltips:** fade and scale from their anchor, 140–200 ms in and 100–140 ms out. Exit animations run because Kobalte keeps closing content mounted until they finish.
- **Navigating:** page content appears at once. Collapsing the navigation or sidebar animates the grid columns. Sidebar accordions animate their height where the browser supports it (`::details-content`). Skeletons shimmer.
- **Reduced motion:** under `prefers-reduced-motion`, every animation and transition finishes at once. The browser tests run that way.

Nothing moves on its own except progress indicators and loading skeletons.

## 11. Accessibility checklist (release-blocking)

- WCAG 2.2 AA contrast for every token pair in §4 and every guarded project color.
- A visible 3 px focus ring on all interactive elements, never removed. Focus isn't obscured by the sticky header or sidebar (2.4.11).
- Targets at least 24×24 CSS px (44 px for primary actions and rail icons).
- Every drag interaction (sort, kanban, field reorder, dashboard panels) has a keyboard and single-pointer alternative (2.5.7).
- Drawers and modals trap focus, restore it on close, and have a labelled title. `Esc` closes one level.
- Status is never shown by color alone: chips have text, validation has icon + message, permission chips have labels.
- Supports RTL (text direction preference and language `direction`) with mirrored layout and logical CSS properties.
- 200% zoom and 320 px reflow with no loss of function.

## 12. Token reference

The CSS custom properties follow the theme areas. Every studio component reads these variables; hard-coded colors aren't allowed outside this file and the theme package.

```css
:root {
  /* globals */
  --theme--primary: #2F5BEA;
  --theme--primary-accent: color-mix(in srgb, var(--theme--primary), #121B2B 25%);
  --theme--primary-background: color-mix(in srgb, var(--theme--background), var(--theme--primary) 10%);
  --theme--primary-subdued: color-mix(in srgb, var(--theme--background), var(--theme--primary) 50%);
  --theme--secondary: #F2A93B;
  --theme--success: #12805C;
  --theme--warning: #A15C00;
  --theme--danger: #C8283F;
  --theme--foreground: #3D4A5C;
  --theme--foreground-accent: #121B2B;
  --theme--foreground-subdued: #5F6E84;
  --theme--background: #FFFFFF;
  --theme--background-subdued: #F7F9FC;
  --theme--background-normal: #F1F4F9;
  --theme--background-accent: #E6EBF2;
  --theme--border-color-subdued: #EDF1F6;
  --theme--border-color: #DCE3EC;
  --theme--border-color-accent: #7D8BA0;
  --theme--border-radius: 6px;
  --theme--border-width: 2px;
  --theme--focus: var(--theme--primary);

  /* fonts */
  --theme--fonts--sans--font-family: "Geist Variable", system-ui, sans-serif;
  --theme--fonts--display--font-family: "Geist Variable", system-ui, sans-serif;
  --theme--fonts--monospace--font-family: "Geist Mono Variable", ui-monospace, monospace;
  --theme--fonts--serif--font-family: "Source Serif 4", Georgia, serif;

  /* navigation */
  --theme--navigation--modules--background: #0F1726;
  --theme--navigation--modules--button--foreground: #9AA8BC;
  --theme--navigation--modules--button--foreground-hover: #FFFFFF;
  --theme--navigation--modules--button--background-active: var(--theme--background-normal);
  --theme--navigation--modules--button--foreground-active: var(--theme--foreground-accent);
  --theme--navigation--background: var(--theme--background-normal);
  --theme--navigation--project--background: var(--theme--background-accent);
  --theme--navigation--list--icon--foreground: var(--theme--primary);
  --theme--navigation--list--foreground: var(--theme--foreground-accent);
  --theme--navigation--list--background-hover: var(--theme--background-accent);
  --theme--navigation--list--background-active: var(--theme--background-accent);

  /* header */
  --theme--header--background: var(--theme--background);
  --theme--header--height: 60px;
  --theme--header--title--foreground: var(--theme--foreground-accent);
  --theme--header--headline--foreground: var(--theme--foreground-subdued);
  --theme--header--box-shadow: 0 4px 7px -4px rgb(18 27 43 / .2);

  /* form */
  --theme--form--column-gap: 32px;
  --theme--form--row-gap: 40px;
  --theme--form--field--label--foreground: var(--theme--foreground-accent);
  --theme--form--field--label--font-weight: 600;
  --theme--form--field--input--height: 60px;
  --theme--form--field--input--padding: 16px;
  --theme--form--field--input--background: var(--theme--background);
  --theme--form--field--input--border-color: var(--theme--border-color-accent);
  --theme--form--field--input--border-color-focus: var(--theme--primary);

  /* sidebar */
  --theme--sidebar--background: var(--theme--background-normal);
  --theme--sidebar--width: 284px;
  --theme--sidebar--section--toggle--background: var(--theme--background-accent);
  --theme--sidebar--section--form--field--input--height: 52px;

  /* popover */
  --theme--popover--menu--background: #FBFCFE;
  --theme--popover--menu--border-radius: 6px;
  --theme--popover--menu--box-shadow: 0 0 6px rgb(18 27 43 / .2), 0 0 12px 2px rgb(18 27 43 / .05);

  /* public */
  --theme--public--background: var(--theme--background);
  --theme--public--art--background: #0F1726;
  --theme--public--art--primary: var(--theme--primary);
  --theme--public--art--secondary: #F2A93B;

  /* banner (user and project header cards) */
  --theme--banner--background: #0F1726;
  --theme--banner--title--foreground: #FFFFFF;
  --theme--banner--subtitle--foreground: #9AA8BC;
  --theme--banner--border-radius: 6px;
}
```

Dark mode redefines the globals from §4.2 under `@media (prefers-color-scheme: dark)` when the appearance is `auto`, and under `[data-theme="dark"]` when it's forced. Area tokens inherit from the globals, so most of them need no dark-specific value.

**Implementation:** `studio/src/theme/tokens.css` holds these tokens (plus `--theme--primary-fill`, `--theme--primary-text` and `--theme--on-primary`, which the contrast guard sets at runtime) and maps them to Tailwind utilities; the v1 `studio.css` variables are gone.

## 13. Voice and microcopy

- Sentence case for buttons, titles and menus ("Create item", "Add existing", "Export items"). Buttons start with a verb.
- Counts are precise and scoped: "1–25 of 200 items", "5 revisions", "No items". Avoid "Oops", "Whoops" and exclamation marks.
- Errors say what happened and what to do next: "Couldn't save. Someone else changed *Name* since you opened this item. Review both versions." Never blame the user, and never expose stack traces in the UI.
- Destructive confirms name the object and the consequence: "Delete 3 items from Clubs? This can't be undone."
- The studio ships in English and Bahasa Indonesia. Source code uses the English text itself, `t("Sign in with {provider}")`; `npm run i18n` hashes each literal into `src/locales/en.json` and the other catalogs, which translators fill by hash. Database labels (collection and field names) use `$t:` keys. Write source strings without idioms so they translate cleanly. Dates and numbers follow the user's locale.

## 14. Do and don't

| Do | Don't |
|---|---|
| Let the project color lead inside a project, after the contrast guard | Hard-code Kakushin Blue in components |
| Use `foreground-subdued` only on white or `background-normal` | Put subdued text on `background-accent` or tinted chips |
| Keep one primary action per header | Stack several filled buttons side by side, except Create New / Add Existing |
| Use drawers for related data and configuration, and modals only for compare/confirm | Open full-page navigations for relation picking |
| Show a label next to every icon-only control's tooltip and `aria-label` | Rely on icon shape or color alone |
| Reuse the reference CMS's familiar structure (rail, nav, header, sidebar) for user familiarity | Copy the reference CMS's brand colors, logos or illustrations |
