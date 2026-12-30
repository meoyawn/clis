package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/meoyawn/clis/dns-shop/internal/domain"
	"github.com/meoyawn/clis/dns-shop/internal/service"
	"github.com/meoyawn/clis/dns-shop/internal/webview"
)

const usage = `dns-shop — public DNS (dns-shop.ru) catalog; JSON output

Usage:
  dns-shop search QUERY [--category ID] [--filter KEY=VALUE]... [--include-filters]
  dns-shop details PRODUCT_URL_OR_CODE
  dns-shop reviews PRODUCT_URL_OR_CODE [--rating N]... [--sort ORDER] [--page N]
  dns-shop auth login
  dns-shop auth import [--browser ardia] [--browser-profile Default]
  dns-shop auth status

Options:
  --city SLUG           Required storefront city, as in /shops/SLUG/ (default kazan)
  --page N              One server page of 24 products or 10 reviews, starting at
                        1 (default 1)
  --limit N             Trim this page locally; 0 prints it all
  --sort ORDER          popular (default), price-asc, price-desc, new, opinion
                        (most reviews), rating; for reviews: popular (default),
                        date, rating, updated
  --rating N            reviews only: keep these ratings, 1 to 5; repeat
  --category ID         Category ID from the "category" filter
  --filter KEY=VALUE    Repeat with keys/value IDs from --include-filters
  --include-filters     Add one request for the current filters and counts
  --timeout 60s         Whole-command timeout
  --user-agent TEXT     Override the saved browser User-Agent
  --session-file PATH   Override the owner-only local session file
  --json                Accepted; JSON is always the output format

Search makes one GET for the page and one POST for its prices. A query without
--category is redirected by the site to its best-matching category; the result
url shows it, and the "category" filter lists the other matching categories.
That redirect drops sort, page and filters, so without --category they cost
one more GET; pass --category from a previous result to avoid it.
Filters: repeated values of one key are joined with the site's "-" separator
(--filter brand=aceline --filter brand=dexp). Toggles use KEY=1, ranges use
price=MIN-MAX, stock uses now/today/tomorrow/later/out_of_stock.
has_more says whether a next page exists; total is the site's match count.

The site prices and stocks pages for the city saved in a server-signed cookie,
which only the site can change. Commands refuse to run unless the session's
city matches --city; to use another city, select it in the auth login window
and pass --city with its slug. city in the output is the session city's
display name.

price/old_price are RUB for the city. rating/review_count are what the site
shows on the card; colour variants of one model often share them. Cards round
review_count from 1000 up; details has the exact number.
reliability is the site's service-rating label. availability is the card's
status (now, today, tomorrow, later, out_of_stock) or, in details, the
schema.org value (InStock, OutOfStock, ...).

details makes three requests: the product's ID, its full grouped
characteristics, then the description, price, rating and up to three image
URLs. A numeric product code adds one search request to resolve the product URL.

reviews makes two requests, the product's ID and one page of reviews, plus the
same search request for a numeric code. total, rating_counts and the average
grades cover the reviews matching --rating, or all of them without it. grades
are the buyers' own 1-5 scores per trait, used_for is how long the author had
owned the product, and additions are the author's later follow-ups. To find
how a product fails, read --rating 1 --rating 2 --rating 3. Page 1 may add the
site's pinned review.

No images are fetched automatically. Download selected URLs with curl/wget and
view saved files locally. There is no image subcommand.

Requests carry the site's Qrator protection cookie, which lives about 15
minutes. When it is missing or stale, or a request hits a protection page or
HTTP 401/403/429, the command loads the storefront in a hidden system web view
with a fresh in-memory session, lets Qrator's own check run there (at most
30s), saves the renewed protection cookies while keeping the city cookies, and
retries once. auth login shows the storefront in this CLI's own window with a
fresh anonymous session; a person completes any check, selects the city and
closes the window. --timeout does not limit it. auth import instead seeds the
session from the cookies an Ardia profile directory (name or absolute path;
macOS only) already holds. Only protection, city and language cookies are
saved, with owner-only permissions; account, cart and analytics cookies are
excluded. auth status and auth import make no HTTP requests. No interactive
browser is opened and the hidden web view writes nothing to disk.
`

type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ", ") }
func (r *repeated) Set(s string) error { *r = append(*r, s); return nil }

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return run(ctx, args, stdout, stderr, webviewProtection)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, renewCookies renewFunc) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(stdout, usage)
		return err
	}
	command := args[0]
	if command != "search" && command != "details" && command != "reviews" && command != "auth" {
		return fmt.Errorf("unknown command %q; use --help", command)
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	timeout := fs.Duration("timeout", 60*time.Second, "whole-command timeout")
	ua := fs.String("user-agent", "", "HTTP User-Agent")
	sessionPath := fs.String("session-file", "", "local session file")
	city := fs.String("city", service.DefaultCity, "storefront city slug")
	fs.Bool("json", false, "JSON output")
	var o service.Options
	var filters repeated
	var sortValue string
	if command == "search" {
		fs.IntVar(&o.Page, "page", 1, "server page")
		fs.IntVar(&o.Limit, "limit", 0, "local output limit")
		fs.BoolVar(&o.IncludeFilters, "include-filters", false, "include current filters")
		fs.StringVar(&o.Category, "category", "", "category ID")
		fs.StringVar(&sortValue, "sort", "popular", "sort order")
		fs.Var(&filters, "filter", "KEY=VALUE")
	}
	var ro service.ReviewOptions
	if command == "reviews" {
		fs.IntVar(&ro.Page, "page", 1, "server page")
		fs.IntVar(&ro.Limit, "limit", 0, "local output limit")
		fs.StringVar(&sortValue, "sort", "popular", "review order")
		fs.Func("rating", "rating from 1 to 5", func(v string) error {
			n, err := strconv.Atoi(v)
			ro.Ratings = append(ro.Ratings, n)
			return err
		})
	}
	var profile, browser string
	if command == "auth" {
		fs.StringVar(&profile, "browser-profile", "Default", "Ardia profile directory name or absolute path")
		fs.StringVar(&browser, "browser", "ardia", "Ardia only")
	}
	if err := parseOptions(fs, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(stdout, usage)
		}
		return err
	}
	if *timeout <= 0 || strings.ContainsAny(*ua, "\r\n") {
		return fmt.Errorf("timeout must be positive and user-agent must not contain newlines")
	}
	if !service.ValidCity(*city) {
		return fmt.Errorf("city must be a lowercase slug such as kazan")
	}
	if command == "search" {
		var err error
		if o.Sort, err = domain.NewSort(sortValue); err != nil {
			return err
		}
		o.Filters = url.Values{}
		for _, raw := range filters {
			k, v, ok := strings.Cut(raw, "=")
			if !ok || k == "" || v == "" {
				return fmt.Errorf("filter %q must be KEY=VALUE", raw)
			}
			o.Filters.Add(k, v)
		}
		if err = o.Validate(); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return fmt.Errorf("search requires a query")
		}
	}
	if command == "reviews" {
		var err error
		if ro.Sort, err = domain.NewReviewSortFromValue(sortValue); err != nil {
			return err
		}
		if err = ro.Validate(); err != nil {
			return err
		}
	}
	if (command == "details" || command == "reviews") && fs.NArg() != 1 {
		return fmt.Errorf("%s requires exactly one product URL or code", command)
	}
	if command == "auth" && (fs.NArg() != 1 || (fs.Arg(0) != "login" && fs.Arg(0) != "import" && fs.Arg(0) != "status")) {
		return fmt.Errorf("auth requires login, import or status")
	}
	if *sessionPath == "" {
		p, err := service.SessionPath()
		if err != nil {
			return err
		}
		*sessionPath = p
	}
	if command == "auth" {
		loginCtx := ctx
		ctx, cancel := context.WithTimeout(ctx, *timeout)
		defer cancel()
		if browser != "ardia" {
			return fmt.Errorf("browser %q is unsupported; use ardia", browser)
		}
		if fs.Arg(0) == "login" {
			// The person decides how long the window stays open.
			if err := login(loginCtx, *sessionPath); err != nil {
				return err
			}
		}
		if fs.Arg(0) == "import" {
			status, err := service.ImportSession(ctx, *sessionPath, profile, *ua)
			if err != nil {
				return err
			}
			return writeJSON(stdout, status)
		}
		s, err := service.LoadSession(*sessionPath)
		if err != nil {
			return err
		}
		return writeJSON(stdout, service.SessionStatus(*sessionPath, s))
	}
	s, err := service.LoadSession(*sessionPath)
	if err != nil {
		return err
	}
	if err = service.RequireCity(s, *city); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	renewed := false
	renew := func() ([]*http.Cookie, error) {
		if renewed {
			return nil, errors.New("the renewed protection cookie was rejected too")
		}
		renewed = true
		fresh, err := renewCookies(ctx)
		if err != nil {
			return nil, fmt.Errorf("renew catalog protection cookie: %w", err)
		}
		next, err := service.RenewProtection(s, fresh, service.ProtectionMargin)
		if err != nil {
			return nil, err
		}
		s = next
		if err = service.SaveSession(*sessionPath, s); err != nil {
			return nil, err
		}
		return fresh, nil
	}
	if service.FreshProtection(s, service.ProtectionMargin) == "" {
		if _, err = renew(); err != nil {
			return err
		}
	}
	if *ua != "" {
		s.UserAgent = *ua
	}
	client, err := service.NewClient(s)
	if err != nil {
		return err
	}
	client.SetProtectionRenewer(func(context.Context) ([]*http.Cookie, error) { return renew() })
	var result any
	switch command {
	case "search":
		result, err = client.Search(ctx, strings.Join(fs.Args(), " "), o)
	case "reviews":
		result, err = client.Reviews(ctx, fs.Arg(0), ro)
	default:
		result, err = client.Details(ctx, fs.Arg(0))
	}
	if err != nil {
		return err
	}
	if err = service.SaveSession(*sessionPath, client.Session()); err != nil {
		return err
	}
	return writeJSON(stdout, result)
}

// login saves the allow-listed cookies of the window a person just closed.
func login(ctx context.Context, path string) error {
	visit, err := webview.Login(ctx, service.Name+": finish the check and choose a city, then close this window", service.Origin+"/")
	if err != nil {
		return err
	}
	return service.SaveLogin(path, visit.UserAgent, visit.Cookies)
}

func parseOptions(fs *flag.FlagSet, args []string) error {
	var flags, positionals []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			positionals = append(positionals, a)
			continue
		}
		flags = append(flags, a)
		name, _, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if f := fs.Lookup(name); f != nil && !hasValue {
			b, ok := f.Value.(interface{ IsBoolFlag() bool })
			if !ok || !b.IsBoolFlag() {
				if i+1 == len(args) {
					return fmt.Errorf("flag %s requires a value", a)
				}
				i++
				flags = append(flags, args[i])
			}
		}
	}
	flags = append(flags, "--")
	flags = append(flags, positionals...)
	return fs.Parse(flags)
}

func writeJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(v)
}
