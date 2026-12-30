# dns-shop

Read-only public catalog for https://www.dns-shop.ru/: search with the site's filters, crossed-out prices, ratings, full grouped characteristics and buyer reviews. Results are JSON on stdout. Run from this directory:

```sh
go run . --help
go run . auth login
go run . search 'кабель micro usb' --include-filters
go run . search 'кабель micro usb' --category 17a8a26516404e77 --filter brand=aceline --sort price-asc
go run . details https://www.dns-shop.ru/product/ec2cd41a774d1983/kabel-aceline-micro-usb-b-usb-type-a-belyj/
go run . details 9086540
go run . reviews 9086540 --rating 1 --rating 2
```

Flags may precede or follow positional arguments.

## Session and city

The site is behind Qrator; cookie-free requests get HTTP 401. `auth login` shows the storefront in the CLI's own window (egoist/mygo: WKWebView, WebView2 or WebKitGTK) with a fresh in-memory session. A person completes any check, selects the city and closes the window. The CLI then saves only the anonymous `qrator_*` protection cookies, the `current_path`/`city_path` city cookies and `lang`, with that engine's User-Agent, outside the checkout with mode 0600. Account (`auth_*`), cart, phone and analytics cookies are never saved. `auth import` reads the same cookies from an existing Ardia profile directory (`--browser-profile`, default `Default`) through steipete/sweetcookie and the workspace's shared `ardia` module instead; Ardia import is macOS-only.

The `qrator_jsid2` protection cookie lives about 15 minutes. When it is missing or stale (expiring within 30 seconds), or a request hits a Qrator page or HTTP 401/403/429, the command loads the storefront in a hidden system web view with a fresh in-memory session, lets Qrator's own check run there (at most 30 seconds), saves the renewed `qrator_*` cookies while keeping the signed city and `lang` cookies, and retries the rejected request once. A command renews at most once. No interactive browser is opened and only `auth login` shows a window; the hidden web view writes nothing to disk. `auth import` also works when the imported profile has a city but no fresh protection cookie: the next command renews clearance in the hidden web view and preserves that city.

Prices and stock depend on the city in the server-signed `current_path` cookie. The unsigned `city_path` cookie alone does not change it: on 2026-11-26, requests with `city_path=moscow` or `spb` still returned the Kazan storefront. So the CLI does not switch cities. Instead, `--city` (default `kazan`) asserts the session's city and refuses to run on a mismatch. To use another city, select it in the `auth login` window and pass `--city SLUG`, as in `/shops/SLUG/`.

## Requests

| Command | HTTP requests |
| --- | --- |
| `search` | page GET + prices POST (`/ajax-state/product-buy/`) |
| `search` without `--category` but with sort/page/filters | +1 GET: the category redirect drops them |
| `search --include-filters` | +1 GET `/catalog/search/filters/` |
| `details URL` | GET `/product/characteristics/…` for the GUID + GET `/pwa/pwa/get-product/` + GET `/product/microdata/GUID/` |
| `reviews URL` | GET `/product/characteristics/…` for the GUID + POST `restapi.dns-shop.ru/v1/opinion/get-product-opinions` |
| `details CODE`, `reviews CODE` | +1 search GET that redirects to the product |
| `auth login` | whatever the page loads in the window |
| `auth import`, `auth status`, `--help` | 0 |

When protection is renewed, the rejected request is retried once, so `http_requests` includes the failed attempt and the retry; the hidden web view's own page loads are separate and not counted.

The site was inspected through Chrome on 2026-11-26. Cards come from server-rendered HTML; the site loads prices separately, so the CLI replays only that state request with the page's CSRF token and hash. The `/product/characteristics/` fragment lists only a short selection of the specifications, so `details` reads the full set from `get-product`. The reviews API accepts only `multipart/form-data` and at most 10 reviews per request. Availability widgets, wishlist, analytics, recommendations and tracking are not requested. Images are returned as URLs and never fetched.

Validation: `moon run dns-shop:check`. Fixtures in `internal/service/testdata` are trimmed public catalog pages with a synthetic CSRF token, never sessions or browser captures.
