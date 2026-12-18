package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/meoyawn/clis/getmatch/internal/domain"
	"github.com/meoyawn/clis/getmatch/internal/service"
)

const help = `Getmatch vacancy search, salary research, profiles and native applications, as JSON.

Usage: getmatch [--anonymous] COMMAND [OPTIONS]

  salaries filters [--refresh]
      Fetch the live specialization catalog. Static filters are listed below.
      Cache the public catalog for 24h. --refresh replaces that cache.
  salaries estimate --role SLUG --level LEVEL [--remote] [--city CITY]
                    [--work-format FORMAT] [--company NAME]
                    [--hours-per-month NUMBER] [--refresh]
      --role aliases --specialization; --remote aliases --work-format remote.
      One reproducible market report: percentiles, report count, histogram,
      separate annual bonus, exact-name match within returned top companies.
      --level is required: all, junior, middle, senior, lead, c_level.
      --city: all (default), moscow, spb, other_russia.
      --work-format: all (default), remote, office_hybrid.
      Company is a local match in a TOP ranking, never an employer budget.
      Explicit hours produce an arithmetic equivalent, not a contractor quote.
      Salary amounts are monthly RUB; annual bonus is separate. Tax basis and
      hours are unknown. Stats/bonus/top-company scope may exceed chart filters;
      chart percentiles and sample_size use only the selected histogram.
  auth login [--browser ardia] [--profile Default] [--headers-file FILE]
      Import one Ardia profile (directory name or absolute path; macOS only)
      with SweetCookie. Save session mode 0600. Optional file: safe
      User-Agent/Accept-Language/Sec-CH-UA headers captured from that same
      session; otherwise derive UA from installed macOS Chrome.
  auth status
      Local cookie presence/expiry metadata only; never print credentials.
  vacancies search [--specialization SLUG ...] [--skill NAME ...]
                   [--location LOC ...] [--remote] [--salary NUMBER]
                   [--period PERIOD] [--level LEVEL ...]
                   [--page N] [--per-page N] [--output FILE]
  vacancies search --url URL [--skill NAME ...] [--per-page N] [--output FILE]
      Read one native candidate page through GET only. Omit --specialization
      for all fields; slugs come from the live catalog (e.g. golang, python).
      --url takes a https://getmatch.ru/vacancies?... search URL and maps
      p, sa, pa, l, sp, se onto the flags below; s is forwarded verbatim
      (no observed effect on results).
      Other URL parameters are rejected. It excludes the flags it replaces.
      --skill matches ANY requested actual skill tag, ignoring case and outer
      spaces, never title/description text. Matching happens within this page.
      --location: moscow, saints_p, regions_ru (other Russian cities),
      relocate, remote; repeat for vacancies matching ANY of them. Office and
      hybrid roles in a city match its location. --remote is --location
      remote. When remote is the only location, every result must have an
      included remote location; geographic restrictions and exclusions remain
      in locations. Remote does not imply work from anywhere.
      --salary uses Getmatch's monthly RUB thresholds: 0 (any, default),
      150000, 200000, 250000 or 350000. Native results can include hidden
      salaries: a threshold does not establish a disclosed employer budget.
      Compensation preserves the source currency, taxes (gross/net), total
      compensation and estimate flags; amounts are monthly and not converted.
      --period: published within all (default), 1d, 3d, 7d or 30d.
      --level: junior, middle, senior, lead, c_level; omit for all levels.
      --page is zero-based (default 0), mapped to native p=page+1;
      --per-page is 1..100 (default 20). total_candidates, scanned_candidates
      and next_page refer to native candidates, before local skill filtering.
      Getmatch's native search has no free-text query. Profile preferences
      and application details are excluded from JSON. --output creates a new
      private file (0600). No account changes, automatic paging or retries.
      Example: vacancies search --specialization golang --remote --salary 350000
      Example: vacancies search --skill Go --skill Golang --remote --per-page 100
      Example: vacancies search --url 'https://getmatch.ru/vacancies?p=1&sa=250000&l=regions_ru&l=remote&sp=golang'
  vacancies get --id ID
      Read the exact live vacancy; accepts a canonical Getmatch vacancy URL.
  profile get --output FILE
      Export the shared profile privately (mode 0600). No account changes.
  profile cv --output FILE
      Download Getmatch's generated profile PDF and report its SHA256. GET only.
      This is not proof that the original uploaded file is retained.
  profile update --patch FILE [--apply] [--backup-dir DIR] [--output FILE]
      Preview or update the shared profile through native editing endpoints.
      Supported fields: first_name, last_name, phone, summary, skills, languages, links,
      experience. Arrays replace their section. Export before editing IDs.
      Summaries render as Markdown: single newlines collapse within a paragraph;
      separate paragraphs with a blank line and write lists as "- item" lines.
      --apply saves a private backup and checks changed and preserved fields.
  applications list [--all | --offset N] [--output FILE]
      Read application IDs, vacancies, current status, dates, cover letters
      and rejection reasons. --all follows every page; otherwise 20 per page.
  application status --id ID
      Read authenticated already_applied and matching records from the complete
      applications list, including their reported status. GET only.
  application verify --draft FILE --receipt FILE [--output FILE]
      Recheck the saved submission through GET only; never resubmit. Report
      destination/status, exact letter equality, URL masking/outer-whitespace
      equivalence reported separately, and
      the actual downloadable PDF hash versus the reviewed attachment.
  application prepare --id ID --letter-file FILE --answers-file FILE
                      --output FILE
      GET-only preparation; freeze destination, cover letter,
      answers and shared-profile fingerprint in a private review package.
      Answers: first_name, last_name, salary_from, salary_currency (RUB/USD),
      location_id, optional citizenships/work_permits arrays. Salary is monthly
      take-home as labelled by the native form. No profile defaults invented.
  application submit --draft FILE [--send --reviewed SHA256] [--output FILE]
      Without --send, inspect the package locally. --send posts it ONCE after
      fresh preflight and verifies already_applied plus the listed application
      ID, company, vacancy and letter (reporting masking/whitespace separately).
      Requires user authorization
      and completion of application review; the hash binds bytes, not consent.
      Uses the reviewed native profile plus cover_letter. PDF sending is disabled:
      uploads reimport and overwrite the shared profile, confusing projects and
      employment (observed 28 Oct 2026; user prohibited future PDF uploads).
      Candidate list readback masks external letter URLs; report this explicitly.
      Candidate-side readback does not establish employer-visible letter text.
      On an uncertain result, use status/list before any retry.

Use --anonymous before COMMAND to avoid loading a saved session. With no saved
session the public endpoints are used anonymously. A blocked/partial report
fails instead of importing/retrying automatically. Each invocation is one
foreground process: no daemon, no connection reuse between processes.
Errors go to stderr. Stop on 403/429, login, checkpoint or changed API shape.
No automatic retries. Source currency/period and unknown gross/net stay explicit.
GETs: /api/specializations (cached), /api/salaries and /api/salaries/stats.
Salary reports exclude personal salary/profile data. Explicit profile exports
and application packages contain personal data; keep their files private.
`

func Main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "getmatch:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	global := flag.NewFlagSet("getmatch", flag.ContinueOnError)
	anon := global.Bool("anonymous", false, "do not load saved session")
	global.SetOutput(io.Discard)
	if err := global.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(out, help)
			return err
		}
		return err
	}
	args = global.Args()
	if len(args) == 0 || args[0] == "help" {
		_, err := io.WriteString(out, help)
		return err
	}
	for _, a := range args {
		if a == "--help" || a == "-h" {
			_, err := io.WriteString(out, help)
			return err
		}
	}
	if len(args) < 2 {
		return fmt.Errorf("expected salaries filters, salaries estimate, auth login or auth status")
	}
	if args[0] == "vacancies" && args[1] == "search" {
		return runVacancySearch(ctx, args[2:], *anon, out)
	}
	account := args[0] == "profile" && (args[1] == "get" || args[1] == "cv" || args[1] == "update") || args[0] == "vacancies" && args[1] == "get" || args[0] == "applications" && args[1] == "list" || args[0] == "application" && (args[1] == "prepare" || args[1] == "submit" || args[1] == "status" || args[1] == "verify")
	known := account || args[0] == "salaries" && (args[1] == "filters" || args[1] == "estimate") || args[0] == "auth" && (args[1] == "login" || args[1] == "status")
	if !known {
		return fmt.Errorf("unknown command %q; run --help", strings.Join(args[:2], " "))
	}
	if account {
		return runAccount(ctx, args, *anon, out)
	}
	flags := flag.NewFlagSet(strings.Join(args[:2], " "), flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var profile, browser, headersFile, slug, level, city, work, company string
	var refresh, remote bool
	var role string
	var hours float64
	if args[0] == "auth" && args[1] == "login" {
		flags.StringVar(&profile, "profile", "Default", "Ardia profile directory")
		flags.StringVar(&browser, "browser", "ardia", "browser")
		flags.StringVar(&headersFile, "headers-file", "", "safe native browser headers")
	} else if args[0] == "salaries" {
		flags.BoolVar(&refresh, "refresh", false, "refresh public catalog")
		if args[1] == "estimate" {
			flags.StringVar(&slug, "specialization", "", "live specialization slug")
			flags.StringVar(&role, "role", "", "specialization slug, alias for --specialization")
			flags.BoolVar(&remote, "remote", false, "shorthand for --work-format remote")
			flags.StringVar(&level, "level", "", "explicit experience level")
			flags.StringVar(&city, "city", "all", "residence cohort")
			flags.StringVar(&work, "work-format", "all", "work format cohort")
			flags.StringVar(&company, "company", "", "exact company name in top ranking")
			flags.Float64Var(&hours, "hours-per-month", 0, "explicit normalization assumption")
		}
	}
	if err := flags.Parse(args[2:]); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	var lev domain.Level
	var loc domain.City
	var wf domain.WorkFormat
	var err error
	if args[0] == "salaries" && args[1] == "estimate" {
		if role != "" {
			if strings.EqualFold(role, "go") {
				role = "golang"
			}
			if slug != "" && slug != role {
				return fmt.Errorf("--role and --specialization disagree")
			}
			slug = role
		}
		if remote {
			if work != "all" && work != "remote" {
				return fmt.Errorf("--remote conflicts with --work-format %q", work)
			}
			work = "remote"
		}
		if hours < 0 || math.IsNaN(hours) || math.IsInf(hours, 0) {
			return fmt.Errorf("invalid --hours-per-month %v", hours)
		}
		if slug == "" {
			return fmt.Errorf("--specialization is required; discover salaries filters")
		}
		if lev, err = domain.NewLevelFromValue(level); err != nil {
			return err
		}
		if loc, err = domain.NewCityFromValue(city); err != nil {
			return err
		}
		if wf, err = domain.NewWorkFormatFromValue(work); err != nil {
			return err
		}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "getmatch")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "command.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another getmatch command is active; wait for it to finish")
	}
	path := filepath.Join(dir, "session.json")
	if args[0] == "auth" {
		if args[1] == "login" {
			if browser != "ardia" {
				return fmt.Errorf("unsupported browser %q: use ardia", browser)
			}
			s, err := service.ImportSession(ctx, profile, headersFile)
			if err != nil {
				return err
			}
			if err = service.SaveSession(path, s); err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(map[string]any{"profile": s.Profile, "cookie_count": len(s.Cookies), "path": path})
		}
		s, err := service.LoadSession(path)
		if errors.Is(err, os.ErrNotExist) {
			return json.NewEncoder(out).Encode(map[string]any{"session_present": false})
		}
		if err != nil {
			return err
		}
		expired := 0
		for _, c := range s.Cookies {
			if !c.Expires.IsZero() && c.Expires.Before(time.Now()) {
				expired++
			}
		}
		return json.NewEncoder(out).Encode(map[string]any{"session_present": true, "profile": s.Profile, "imported_at": s.ImportedAt, "cookies": len(s.Cookies), "expired_cookies": expired})
	}
	var session *service.Session
	if !*anon {
		session, err = service.LoadSession(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	httpClient, headers, err := service.HTTPClient(session)
	if err != nil {
		return err
	}
	defer httpClient.CloseIdleConnections()
	if len(headers) == 0 {
		headers, err = service.ChromeHeaders(ctx)
		if err != nil {
			headers = http.Header{"User-Agent": {"getmatch-cli/0.1"}}
		}
	}
	client := service.NewClient(httpClient, headers)
	catalog, err := loadCatalog(ctx, client, filepath.Join(dir, "specializations.json"), refresh)
	if err != nil {
		return err
	}
	if args[1] == "filters" {
		return json.NewEncoder(out).Encode(map[string]any{"specializations": catalog.Values, "specializations_fetched_at": catalog.FetchedAt})
	}
	var selected *domain.Specialization
	for _, s := range catalog.Values {
		if s.Slug == slug {
			v := s
			selected = &v
			break
		}
	}
	if selected == nil {
		return fmt.Errorf("unknown specialization %q; run salaries filters --refresh", slug)
	}
	report, err := client.Estimate(ctx, domain.Query{Specialization: *selected, Level: lev, City: loc, WorkFormat: wf}, company, hours)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}

type catalogCache struct {
	FetchedAt time.Time               `json:"fetched_at"`
	Values    []domain.Specialization `json:"values"`
}

func loadCatalog(ctx context.Context, c *service.Client, path string, refresh bool) (catalogCache, error) {
	if !refresh {
		data, err := os.ReadFile(path)
		if err == nil {
			var cached catalogCache
			if json.Unmarshal(data, &cached) == nil && len(cached.Values) > 0 && time.Since(cached.FetchedAt) >= 0 && time.Since(cached.FetchedAt) < 24*time.Hour {
				return cached, nil
			}
		}
	}
	values, err := c.Specializations(ctx)
	if err != nil {
		return catalogCache{}, err
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Slug < values[j].Slug })
	cached := catalogCache{time.Now().UTC(), values}
	data, err := json.Marshal(cached)
	if err != nil {
		return catalogCache{}, err
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		return catalogCache{}, err
	}
	return cached, nil
}
