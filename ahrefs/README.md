# Ahrefs

Read Ahrefs Site Audit and Site Explorer through the signed-in Ardia account using SweetCookie.
Run from the workspace root:

```sh
go run ./ahrefs --help
go run ./ahrefs auth import
go run ./ahrefs auth status
go run ./ahrefs access
go run ./ahrefs organic-keywords example.com --country us --limit 100
go run ./ahrefs overview example.com
go run ./ahrefs referring-domains example.com --limit 1000 --all
go run ./ahrefs backlinks example.com --limit 1000 --all
go run ./ahrefs link-intersect --target example.com --competitor a.com,b.com
go run ./ahrefs projects
go run ./ahrefs crawls PROJECT_ID
go run ./ahrefs issues PROJECT_ID --crawl CRAWL_TIMESTAMP
go run ./ahrefs issue PROJECT_ID ISSUE_ID
go run ./ahrefs pages PROJECT_ID --crawl CRAWL_TIMESTAMP --issue ISSUE_ID --all
```

Site Explorer commands read a bare domain with all subdomains. `overview` uses
`seGetDomainRating`, `seBacklinksStats` and `seGetMetrics`; `referring-domains`
uses `seRefdomains` and joins Backlinks' one-link-per-domain view
(`seBacklinks`) for an example link per domain; `backlinks` reads every live link with its target
URL from the same `seBacklinks` "All links" view. `link-intersect` is computed
from those referring domains (the target's in full, each competitor's top
`--limit` by DR), not from the paid Competitive Analysis report. On a free
(Webmaster Tools) plan only verified domains are readable; others stop with
"domain is not verified".

`issues` also accepts a complete All issues URL. `pages` accepts complete Data
Explorer links from Ahrefs or crawl notification emails, preserving their crawl,
issue, saved filter and columns. Quote URLs in your shell. Explicit flags take
precedence over URL values; unsupported URL parameters fail instead of silently
changing the view. Both Open Graph issues and meta description issues use this
same workflow, with their own filters and columns supplied by Ahrefs.

The default crawl is the newest completed crawl, compared with its preceding
completed crawl. Specify `--compare-with none` to disable comparison. Issue
summaries default to active issues with affected pages; `issues --all` includes
every tracked issue. `issue` includes the explanation and suggested fix.

`pages` returns one server page by default, with `total`, `offset` and an optional
`next_offset`. `--all` collects every remaining page. Column names match Ahrefs;
lists remain arrays, null stays null, and numeric zero and false stay intact.
Open Graph attributes and values align by index and include the entire lists.
Ahrefs leaves page text out of tables: `page_raw_text` reads `Text_truncated`.
The command's `--timeout` covers every request, including pagination.

`auth import` reads Ardia's `Default` profile directory unless `--browser-profile`
names another directory or an absolute path; Ardia import is macOS-only. It uses
SweetCookie, through the workspace's shared `ardia` module, to save only Ahrefs
session and protection cookies to an owner-only jar in the OS config directory
under `ahrefs/session.json`.
`auth import --cookies-file` is an explicit SweetCookie JSON fallback.
`--session-file` overrides the jar location for any command.

Workflow commands and `auth status` read this jar directly, without Ardia or
Keychain access. Status only reports local cookie availability, not validity
with Ahrefs. Cookie values are never included in output. Sign in manually and
run `auth import` again when the session expires; workflow commands never
automatically import or refresh browser credentials.

The Site Audit client uses the read-only `/v4/saProjects`, `saCrawls`,
`saGetProjectIssues`, `saGetDiffsByIssues`, `saGetProjectIssueById`, and
`saDeTable` requests observed in Chrome. These web endpoints use POST without
starting crawls or changing settings. No API key or paid export is needed.
Redirects, HTTP errors, API errors and non-JSON login/protection responses stop
without retries. Resolve authentication or rate limiting before rerunning.
Pages reports use Simple fields and two comparisons with the compared crawl:
`issue` lists a Changed field as `NAME (changed)` and a DiffPercent field as
`NAME (% change)`. `pages` reads each compared field, as the browser does, with
the compared crawl's values: `NAME` is the value in the crawl and
`NAME (previous)` the value in the compared crawl (null stays null). A page
missing from the compared crawl has no `(previous)` columns. Such issues need a
comparison crawl, so `--compare-with none` stops. Other field kinds (Diff,
WithParam, Truncated) stop with an error until the CLI supports them.

Tests use synthetic responses and cookie values. Do not commit browser captures,
credentials, private exports or account data.

```sh
moon run ahrefs:check
```
