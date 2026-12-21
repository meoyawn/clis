package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/meoyawn/clis/ardia"
	"github.com/meoyawn/clis/planeta-zdorovo/internal/webview"
)

// Main runs the command-line application. The system web view's loop starts
// on the main goroutine only if a command needs to renew Qrator clearance.
func Main() {
	os.Exit(webview.Run(runMain))
}

func runMain() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "planeta-zdorovo:", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runWithPaths(ctx, args, stdout, stderr, defaultPaths)
}

func runWithPaths(ctx context.Context, args []string, stdout, stderr io.Writer, locatePaths func() (appPaths, error)) error {
	if len(args) == 0 {
		return fmt.Errorf("missing command; %s", usage)
	}
	switch args[0] {
	case "--help", "-h", "help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	case "auth":
		return runAuth(ctx, args[1:], stdout, stderr)
	case "config":
		if configHelpRequested(args[1:]) {
			_, err := io.WriteString(stdout, configUsage)
			return err
		}
		paths, err := locatePaths()
		if err != nil {
			return err
		}
		return runConfig(ctx, args[1:], stdout, paths.config)
	case "search", "id":
	default:
		return fmt.Errorf("unknown command %q; %s", args[0], usage)
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	var usageErr error
	flags.Usage = func() { usageErr = printCommandUsage(flags) }
	city := flags.String("city", "", "city URL slug (overrides user config)")
	cookieFile := flags.String("cookie-file", os.Getenv("PLANETA_COOKIE_FILE"), "optional legacy Cookie header file; normally use auth import")
	timeout := flags.Duration("timeout", 90*time.Second, "timeout for the entire command")
	userAgent := flags.String("user-agent", defaultUserAgent, "HTTP User-Agent")
	page, full, sourceURL := 1, false, ""
	if command == "search" {
		flags.IntVar(&page, "page", 1, "one result page to fetch (no automatic pagination)")
	} else {
		flags.BoolVar(&full, "full", false, "include all medical instruction sections and source schema")
		flags.StringVar(&sourceURL, "url", "", "canonical product URL when the ID has not been seen in search")
	}
	if err := parseOptions(flags, args[1:], command == "id"); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return usageErr
		}
		return err
	}
	if *timeout <= 0 {
		return fmt.Errorf("timeout %q must be positive", timeout.String())
	}
	paths, err := locatePaths()
	if err != nil {
		return err
	}
	query, id := "", ""
	if command == "search" {
		query = strings.TrimSpace(strings.Join(flags.Args(), " "))
		if query == "" {
			return fmt.Errorf("query %q must not be empty; %s", query, usage)
		}
	} else {
		if flags.NArg() != 1 {
			return fmt.Errorf("id expects one product ID, got %d arguments; %s", flags.NArg(), usage)
		}
		id = flags.Arg(0)
		if !validID.MatchString(id) {
			return fmt.Errorf("invalid product id %q: expected a numeric catalog ID", id)
		}
	}
	// Validate before loading authentication or sending HTTP requests.
	if err := applySavedCity(flags, paths.config); err != nil {
		return err
	}
	if err := validateCity(*city); err != nil {
		return err
	}
	if command == "search" && page < 1 {
		return fmt.Errorf("page %d must be at least 1", page)
	}
	if *userAgent == "" || strings.ContainsAny(*userAgent, "\r\n") {
		return fmt.Errorf("user-agent must be nonempty and contain no newlines")
	}
	if command == "id" {
		if sourceURL == "" {
			sourceURL, err = paths.lookup(*city, id)
			if err != nil {
				return err
			}
		}
		base, err := url.Parse(siteOrigin)
		if err != nil {
			return fmt.Errorf("parse catalog origin: %w", err)
		}
		if _, err := validateProductURL(sourceURL, base, *city, id); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	session, cookies, err := loadAuthSession(paths, *cookieFile)
	if err != nil {
		return err
	}
	client, err := newClient(siteOrigin, *userAgent, cookies)
	if err != nil {
		return err
	}
	defer client.http.CloseIdleConnections()
	if session != nil {
		client.saveCookies = session.saveCookies
		if session.store != nil {
			client.browser = session.store.Browser
		}
	}
	client.renewProtection = protectionRenewer(session)
	if command == "search" {
		result, err := client.Search(ctx, query, *city, page)
		if err != nil {
			return err
		}
		if err := paths.remember(*city, result.Results); err != nil {
			return err
		}
		return writeJSON(stdout, result)
	}
	result, err := client.Detail(ctx, id, *city, sourceURL)
	if err != nil {
		return err
	}
	items := append([]product{result.product}, result.Variants...)
	if err := paths.remember(*city, items); err != nil {
		return err
	}
	if !full {
		result.concise()
	}
	return writeJSON(stdout, result)
}

func runAuth(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("auth expects import or status; %s", authUsage)
	}
	if args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		_, err := io.WriteString(stdout, authUsage)
		return err
	}
	switch args[0] {
	case "import":
		flags := flag.NewFlagSet("auth import", flag.ContinueOnError)
		flags.SetOutput(stderr)
		var usageErr error
		flags.Usage = func() { usageErr = printCommandUsage(flags) }
		browserName := flags.String("browser", "", "required: ardia, chrome, chromium, edge, brave, vivaldi, opera, arc, helium, dia, comet, atlas, whale, firefox, zen, floorp, waterfox, librewolf, safari")
		profile := flags.String("browser-profile", "", "profile directory or cookie file; Chrome: copy Profile Path from chrome://version; Ardia: profile directory, default Default")
		if err := parseOptions(flags, args[1:], false); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return usageErr
			}
			return err
		}
		if flags.NArg() != 0 {
			return fmt.Errorf("unexpected auth import arguments: %q", flags.Args())
		}
		browser, err := NewBrowserFromValue(*browserName)
		if err != nil {
			return err
		}
		paths, err := defaultPaths()
		if err != nil {
			return err
		}
		result, err := importBrowserCookies(ctx, browser, *profile, paths.auth, ardia.Get)
		if err != nil {
			return err
		}
		return writeJSON(stdout, result)
	case "status":
		flags := flag.NewFlagSet("auth status", flag.ContinueOnError)
		flags.SetOutput(stderr)
		var usageErr error
		flags.Usage = func() { usageErr = printCommandUsage(flags) }
		if err := parseOptions(flags, args[1:], false); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return usageErr
			}
			return err
		}
		if flags.NArg() != 0 {
			return fmt.Errorf("auth status accepts no arguments")
		}
		paths, err := defaultPaths()
		if err != nil {
			return err
		}
		store, err := loadAuth(paths.auth)
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("no browser cookies imported; run planeta-zdorovo auth import --browser <browser> (for example chrome)")
		}
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		result, checkErr := verifyStoredClearance(ctx, paths, store)
		if result != nil {
			if !result.Verified && !store.hasClearance(time.Now()) {
				if browser, err := NewBrowserFromValue(store.Browser); err == nil {
					result.Warnings = append(result.Warnings, fmt.Sprintf("Saved clearance has expired; run planeta-zdorovo auth import --browser %s", browser.value))
				}
			}
			if writeErr := writeJSON(stdout, result); writeErr != nil {
				return writeErr
			}
		}
		return checkErr
	default:
		return fmt.Errorf("unknown auth command %q; expected import or status", args[0])
	}
}

// Accept flags on either side of an ID/query. A literal -- ends flag processing;
// negative catalog batch IDs remain positional without requiring --.
func parseOptions(flags *flag.FlagSet, args []string, allowNegativeID bool) error {
	var options, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" || (allowNegativeID && validID.MatchString(arg)) {
			positional = append(positional, arg)
			continue
		}
		options = append(options, arg)
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		option := flags.Lookup(name)
		if option != nil && !hasValue {
			boolFlag, isBool := option.Value.(interface{ IsBoolFlag() bool })
			if !isBool || !boolFlag.IsBoolFlag() {
				if i+1 < len(args) {
					i++
					options = append(options, args[i])
				} else {
					return fmt.Errorf("flag %s requires a value", arg)
				}
			}
		}
	}
	return flags.Parse(append(append(options, "--"), positional...))
}

func writeJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("write JSON: %w", err)
	}
	return nil
}
