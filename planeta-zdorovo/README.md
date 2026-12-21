# planeta-zdorovo

A Go CLI for the public [Planeta Zdorovo catalog](https://planetazdorovo.ru/), with JSON output and a configurable search city. Requires Go 1.27.3+ to build.

## Import browser clearance

```sh
go run . auth import --browser chrome
go run . config set city "<city-slug>"
go run . search магний хелат
```

Use your existing browser window. You do not need to sign out or create a pharmacy account. If saved clearance expires or is rejected, search, ID, and `auth status` renew it automatically through a hidden system web view and retry once; if renewal fails, run `go run . auth import --browser chrome` (or select your browser), then retry the command. If import fails, reload the site in that browser until the catalog appears and rerun import.

Import uses [Sweet Cookie](https://github.com/steipete/sweetcookie), following the browser-import approach in [spogo](https://github.com/openclaw/spogo). It reads the selected browser's local cookie store; importing itself does not launch a browser. macOS may show a Keychain prompt. `ardia` (macOS only) is read through the workspace's shared `ardia` module; its `--browser-profile` names an Ardia profile directory, default `Default`.

```sh
go run . auth import --browser firefox
go run . auth import --browser ardia --browser-profile "Profile 1"
go run . auth import --browser chrome --browser-profile "Profile 1"
go run . auth status
```

Other supported browser names include brave, edge, chromium, safari, arc, vivaldi, opera, helium, dia, comet, atlas, whale, zen, floorp, waterfox, and librewolf. Availability depends on the browser and operating system.

Only `qrator_jsid`, `qrator_jsid2`, `city_id`, `city_code`, and `region_id` for `planetazdorovo.ru` are imported. Account cookies are excluded. Import and status output cookie names, expiry, store location, and verification metadata, never values. Failed imports preserve the previous store.

The CLI manages `auth.json` automatically under `os.UserConfigDir()/planeta/`: on macOS, `~/Library/Application Support/planeta/auth.json`; on Linux, normally `~/.config/planeta/auth.json`. The file has owner-only permissions and atomic writes. Automatic renewal updates only `qrator_jsid`/`qrator_jsid2` clearance cookies and preserves imported city cookies. There is no manual cookie-file maintenance.

The renamed command retains the existing `planeta` config and cache directories and the `PLANETA_COOKIE_FILE` setting.

`auth import` checks the saved browser cookies and returns immediately with recovery instructions if none are usable. There is no polling or waiting for a browser refresh, in terminals or scripts.

For Chrome profile selection, open `chrome://version` in the working window and copy **Profile Path** into `--browser-profile`. A friendly name such as “Your Chrome” can differ from the profile directory, such as `Default`. New imports remember the actual cookie-store path in the auth metadata. Private-window cookies cannot be imported from disk.

Search, ID, and `auth status` reuse valid saved clearance. When clearance is missing, expired, or rejected, the CLI loads `https://planetazdorovo.ru/` in a hidden system web view ([mygo](https://github.com/egoist/mygo): WKWebView on macOS, WebView2 on Windows, WebKitGTK on Linux) with a fresh in-memory session. Qrator's own script runs there unmodified; the CLI never computes or forges the check. The web view is hidden, never opens or controls an interactive browser, and writes nothing to disk itself.

Qrator can set `qrator_jsid2` after a load without reporting a navigation start, so once that cookie exists and the challenge page is ready the web view loads the catalog once more and accepts the clearance cookies once that page commits or is DOM-ready, bounded by a 30-second timeout. Only fresh `qrator_jsid` and `qrator_jsid2` clearance cookies are saved; imported city cookies are preserved, while account cookies and challenge seeds such as `qrator_jsr` are ignored. The rejected request is then retried once. A command renews at most once and fails if the renewed cookie is rejected or renewal fails. Commands that are not challenged never start the web view, and renewal works under `go run`. If renewal fails, run `go run . auth import --browser chrome` (or your browser); browser imports happen only through `auth import`.

`go run . auth status` checks saved clearance with one protected catalog request (two when it renews through the web view). Its JSON adds `verified`, `checked_at`, and `http_requests`. Checking updates only clearance cookies and never changes imported city cookies. A failed online check still prints the local summary with warnings and exits nonzero.

The CLI also saves anonymous cookie renewals returned by successful HTTP requests, including the [expiry extensions supplied by Qrator](https://docs.qrator.net/technologies/tracking-cookie.html). Clearance can still expire after inactivity or a network change; automatic renewal or the human import flow handles that.

## User config

```sh
go run . config
go run . config set city "<city-slug>"
```

Replace `<city-slug>` with the city's URL segment from `https://planetazdorovo.ru/<city-slug>/`. `go run . config` prints the saved preferences as JSON. The only preference is `city`, which starts unset (`""`). Search and ID commands require either a saved city or an explicit `--city`; there is no built-in city default. `--city` overrides the saved value for one invocation. The config command trims whitespace and lowercases the slug before saving.

Preferences are saved in `os.UserConfigDir()/planeta/config.json`, beside `auth.json`: `~/Library/Application Support/planeta/config.json` on macOS, or `$XDG_CONFIG_HOME/planeta/config.json` (normally `~/.config/planeta/config.json`) on Linux. Writes are atomic with an owner-only file. The config contains only the city; timeout, authentication, and pagination remain command options.

Config commands are entirely local: they validate the slug's format without reading browser cookies, making HTTP requests, or maintaining a city lookup cache. Search and ID reuse the site's saved selection when `city_code` matches the requested slug and both numeric `city_id` and `region_id` are present. Otherwise they select the city first. A data response that changes the selected city is rejected. Invalid updates preserve the saved preference, and malformed config files are reported instead of silently ignored.

## Search

```sh
go run . search магний хелат
go run . search --page 2 магний
go run . search --city "<city-slug>" "магний & B6"
```

Each invocation returns **one page** in the website's default order:

- `total`: all matches reported by the website.
- `count`: products returned on this page.
- `page`, `total_pages`, `has_more`, `next_page`, `next_url`: explicit pagination metadata.
- `results`: product IDs, canonical URLs, names, manufacturer, brand, category, price, old price, currency, image URL, availability text, numeric `pharmacy_counts`, delivery, promotion labels, expiry warnings, and visible card text where supplied.
- `source_url`, `fetched_at`, `http_requests`: provenance and request count.

Empty searches return `total: 0`, `count: 0`, `results: []`, `has_more: false`, and `next_page: null`. Recommendations shown by the site after an unsuccessful search are excluded. An empty search has one empty page.

Discounted batches can have negative IDs and remain separate products.

Both search products and `id` output expose supply in the selected city:

```json
"pharmacy_counts": {
  "in_stock": 1,
  "orderable": null
}
```

`in_stock` comes from “Забрать сегодня” on search cards or “В наличии” on product pages. `orderable` comes from “Завтра и позже” or “Под заказ”. The original wording remains in `availability`. A count the page does not publish or that cannot be parsed is `null`; only an explicit numeric zero becomes `0`. Conflicting declarations also stay `null` and produce a warning inside `pharmacy_counts`.

These are counts of pharmacies, not packs. The two groups may overlap, so the CLI does not add them into a total. Counts do not establish stock quantity, proximity, or price at each pharmacy. Use `fetched_at` to assess freshness; no pharmacy list or extra AJAX requests are fetched.

```sh
go run . search магний хелат | jq '.results[] | {id, name, price_from, pharmacy_counts}'
go run . id 20519511 | jq '{name, pharmacy_counts, availability}'
```

Callers can apply their own minimum pharmacy-count requirement outside the CLI.

## Product details

```sh
go run . id 15484411
go run . id 15484411 --full
go run . id -157028
```

The default output contains the facts needed to compare products: the complete `ingredients` text, separate `active_substances` and `excipients` fields, dosage strength and declared serving amounts, manufacturer, brand, dosage form, package quantity, age indication, specifications, price, availability, images, links, and related package cards present in the same HTML. The `excipients` field preserves the full list and attached ingredient warnings, including sorbitol/sweetener statements; it does not summarize away additives.

`composition_amounts` exposes clearly declared substance names, numeric amounts, measurement units, explicit serving bases (`per`), and source text. This is generic label extraction: compound amounts and any separately declared constituent amounts remain distinct entries. For example, a label can declare both 250 mg magnesium bisglycinate and “including” 50 mg magnesium; the latter retains `qualifier: "в том числе"`. A declaration such as “Витамин C, не менее 90 мг” retains `qualifier: "не менее"`: its amount is a lower bound, not an exact measurement. No elemental conversion or daily requirement is inferred. An unclear serving basis stays absent. Ranges, narrative footnotes, and unsupported layouts remain available in `ingredients`; `composition_tables` preserves the original composition table cells even without `--full`. Parsed amounts are a partial view of the source, not a substitute for its complete label.

`package` exposes the numeric quantity, unit, and source (`specifications` or an explicit piece count in the product `name`). `package_unit_price` gives the current “from” price per piece, ml, or other declared package unit, rounded to two decimals. Unclear package sizes are left unparsed. Missing ingredient information is flagged so a product with no label cannot appear to be additive-free.

Inspect product facts without loading the complete instructions:

```sh
go run . id 23162311 | jq '{name, composition_amounts, active_substances, excipients, dosage, package, price_from, currency, package_unit_price, warnings}'
```

**Directions and complete medical instructions appear only with `--full`.** Full output adds every published instruction section, including composition, indications, contraindications, interactions, adverse effects, storage, and directions, plus the site's product schema and visible product text. Available sections vary by product. Paragraphs, lists, and table cell boundaries are preserved; full instruction tables and links are also returned separately.

Both legacy and current v4 product pages are supported. V4 facts include the published manufacturer, active ingredient, minimum age, package, price, and pharmacy counts. Composition and directions are identified by their headings because v4 instruction IDs are positional. Published PDF and instruction-page references appear in `instruction_links` in both default and full output; these links are not fetched. Analogue and recommendation cards cannot supply facts for the requested product. Information absent from the page stays absent.

Daily-cost calculations belong outside the CLI. Choose the intended substance and its explicitly declared amount, verify the serving and package units, then calculate `price_from × target_amount_per_day × serving_quantity / (package_quantity × declared_amount)`. Use the unrounded pack price. The result is a normalized daily cost; whole tablets/capsules may not supply exactly that target. The CLI does not choose a daily dose.

Ingredients and dosage remain available as source text. The CLI does not infer elemental amounts, convert compound mass into an active constituent, classify additives as safe/unsafe, rank medicines, or generate advice. Missing information stays absent, and missing composition is reported in `warnings`. The retailer's schema can describe a supplement as a “Drug”; it is not reliable proof of registration status. Confirm important facts against the actual pack/leaflet.

The site uses slugged product URLs. Search automatically remembers each ID's canonical URL in `os.UserCacheDir()/planeta/products/<city>/`. Product facts are fetched fresh by `id`; this cache stores only the URL mapping. It works across working directories and keeps cities separate. Related package URLs are remembered too.

Some products keep an older ID in their canonical URL while the page uses a different internal catalog SKU. `id` remains the URL ID returned by search; `catalog_id` reports the differing internal SKU when present. The CLI accepts this alias only when the page's canonical link and the product schema both match the requested URL, and the schema SKU matches the visible product's `data-id`. Unverified mismatches still fail. This needs no additional requests and preserves the searchable URL in the cache.

For an ID not previously returned by search, supply its canonical URL:

```sh
go run . id --url "https://planetazdorovo.ru/<city-slug>/catalog/...-15484411/" 15484411
```

Replace the abbreviated example with the real product URL. Unknown IDs fail locally with guidance to search first. If a product URL changes, repeat search.

## Bounded HTTP request count

| Command | HTTP requests | What is fetched |
| --- | ---: | --- |
| `search`, any page or result count | 1–3 | One search page; city selection only when needed; one challenged attempt and retry at most |
| `id`, with or without `--full` | 1–3 | One product page; city selection only when needed; one challenged attempt and retry at most |
| `auth status` | 1–2 | One protected search request; clearance renewal and retry only if challenged |
| `auth import`, `config`, `config set city`, help | 0 | Local state only |

Commands make **one logical request when the saved city selection is complete and matches, at most two otherwise**. `http_requests` reports every actual HTTP request, including a challenged attempt and the single retry after hidden-web-view renewal. A Qrator challenge renews clearance once and retries the rejected request once; a second challenge, failed renewal, redirect, or other failure stops the command. Redirects remain disabled, and apart from that single post-renewal retry there are no automatic retries or pagination. `auth status` makes one protected request and never changes saved city cookies. `auth import`, `config`, and help make zero HTTP requests. No command fetches additional products, pages, images, PDFs, or pharmacy-location AJAX data. Pharmacy availability and “from” prices come from the page; individual pharmacy prices are not fetched.

Put any iteration outside the CLI. For example, in fish:

```fish
go run . search магний хелат > search.json
for id in (jq -r '.results[].id' search.json)
    go run . id $id
end
```

With valid clearance and a matching saved city, the 15-result example costs 1 search request plus 15 product requests. A command that needs city selection costs one additional request. Add `--full` to each product invocation when you need the medical instructions; it does not increase the request count.

Flags can appear before or after positional arguments. A literal `--` ends option parsing. `--timeout` defaults to 90 seconds for the entire command. `--user-agent` can match the importing browser if necessary. Success emits one JSON object to stdout; errors go to stderr and exit nonzero.

For compatibility, `--cookie-file` / `PLANETA_COOKIE_FILE` can still override imported cookies with a legacy Cookie-header file. If no managed auth store exists, `~/.config/planeta/cookies` and then `.planeta-cookies` are fallback sources. Managed imports take precedence over those legacy defaults.

## Verification

From this monorepo, run:

```sh
moon run planeta-zdorovo:check
```

This runs race tests, lint, and a build. Moon's Go plugin installs the pinned
compiler. The shared `.tools` module provides `go tool golangci-lint`, using the
shared root `.golangci.yml`.
GitHub Actions runs `moon run :check` for every pull request and push.

Offline tests cover recorded public HTML, request counts, immediate challenge failures without a renewer, hidden-web-view renewal and single retry accounting, online status verification without changing city cookies, browser-import filtering, secret-free auth output, private file permissions, region selection, pagination, empty searches, negative batch IDs, pharmacy-count extraction (including unknown versus zero and conflicting counts), ingredient and table parsing, default versus full output, explicit auth recovery, expiry/profile diagnostics, cancellation, cookie renewals, persistent URL lookup, user config, flag overrides, and invalid config updates.

Fixtures contain sanitized public catalog markup with synthetic city paths and authentication values. Cookies, account data, browser profiles, and personal recommendations are not included. Catalog prices, counts, availability, and labels can change.

Run every command from this CLI directory with `go run .`.

## License

[MIT](LICENSE).
