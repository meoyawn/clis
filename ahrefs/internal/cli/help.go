package cli

const help = `ahrefs — Site Audit and Site Explorer through your signed-in Ardia account; JSON output

Workflow:
  ahrefs auth import [--browser-profile Default]
  ahrefs auth status
  ahrefs access
  ahrefs organic-keywords DOMAIN [--country us] [--limit 50] [--offset 0]
  ahrefs overview DOMAIN
  ahrefs referring-domains DOMAIN [--limit 100] [--offset 0] [--all]
  ahrefs backlinks DOMAIN [--limit 100] [--offset 0] [--all]
  ahrefs link-intersect --target DOMAIN --competitor DOMAIN... [--limit 1000]
  ahrefs projects
  ahrefs crawls PROJECT
  ahrefs issues PROJECT_OR_URL [--crawl STAMP] [--level LEVEL] [--search TEXT]
  ahrefs issue PROJECT_OR_URL ISSUE_ID
  ahrefs pages PROJECT_OR_URL [--issue ISSUE_ID] [--all]

Start with projects, choose a project and completed crawl, then list issues.
access reports the signed-in workspace's restricted-tool access. organic-keywords
reads Site Explorer for a bare domain, including its subdomains. Country codes
include us, gb, ca and au. The result is one page; use next_offset when present.
Access depends on the account plan and domain verification. No subscription is
purchased and no access restrictions are bypassed. Keyword fields retain Ahrefs'
raw values: volume is the current monthly estimate, volume_avg its average,
difficulty is KD (0–100), cpc is US cents, traffic_ml is estimated traffic to this
target (not Traffic Potential). best_position_kind distinguishes organic from
AI overview appearances. last_update is the keyword's SERP data date. Null stays
null and explicit zero stays zero. Keywords Explorer metrics are not provided.
Site Explorer commands read a bare domain with its subdomains, http and https,
live links only. overview gives Domain Rating (0–100), Ahrefs Rank, live and
all-time referring domains and backlinks, and estimated monthly organic
traffic and organic keywords. referring-domains lists linking root domains by
DR, then their search traffic: links and dofollow_links count that domain's live
links, first_seen is when Ahrefs first saw it link. example is the one link
Ahrefs picks for that domain in Backlinks "one link per domain" (url, title,
target URL on DOMAIN, anchor, its own dofollow and first_seen), read over the same window and joined
by domain; it is null when that domain fell outside the window. --limit is
rows per request (1–1000); --all reads every remaining page.
backlinks lists every live link ("All links" grouping), highest-DR linking
domains first: the linking page's url and title, its root domain and DR, the
target URL on DOMAIN, anchor, dofollow and first_seen. Same paging flags.
link-intersect reads all of the target's referring domains and each
competitor's top --limit by DR, and lists domains linking to at least one
competitor but not the target (target and competitors themselves excluded),
most competitors first, then DR, each with the competitor's example link.
Competitors are given by repeating --competitor or separating with commas
(1–10). read below referring_domains means a competitor was only partly read.
A free plan caps each report at its first 1,000 rows (stops with "rows-per-
report limit"); it reads only verified domains: other domains stop with "domain is
not verified". link-intersect is built from referring domains, not Ahrefs'
paid Competitive Analysis report.
Use issue for Ahrefs' explanation, suggested fix, filter ID and page columns.
Pass an issue ID to pages to use that issue's exact filter and default columns.
issues accepts the All issues URL. pages accepts a complete Data Explorer URL,
including current, issueId, filterId and columns; quote URLs in the shell.
Unknown URL parameters are rejected so a view is never silently broadened.

Crawl options (issues/pages):
  --crawl STAMP          latest (default), RFC3339, or DD-MM-YYYYTHHMMSS
  --compare-with STAMP   Compare with this earlier completed crawl, or none
                        Default: the completed crawl immediately preceding it
                        Explicit flags override the corresponding URL values

issues:
  --all                 Include zero-count and turned-off tracked issues
                        Default: active issues with at least one affected page
  --level LEVEL         error, warning, or notice
  --search TEXT         Case-insensitive substring of the issue name
                        Counts and available changes come from Ahrefs
                        Null change counts remain null; zero remains zero

pages:
  --issue ID            Use an issue's page filter and default columns
  --filter-id ID        Explicit saved page filter; overrides the issue filter
  --columns CSV         Ahrefs field names; overrides URL/issue columns
  --sort FIELD[:ORDER]  Default pageRating:desc; ORDER is asc or desc
  --limit N             Rows per request, 1–1000 (default 50)
  --offset N            Start at this zero-based row offset (default 0)
  --all                 Fetch every remaining page from offset
                        Otherwise next_offset identifies the next server page

Common page columns: pageRating,url,traffic,httpCode,depth,compliant,
ogTagsValid,ogTagsAttributes,ogTagsValue,metaDescription,
metaDescriptionLength,nrMetaDescription. Use issue for issue-specific columns.
Column names are preserved in rows. Lists stay arrays, including all Open Graph
attributes/values and multiple meta descriptions. Attributes and values align
by index. Absent values are null. pageRating is Ahrefs' 0–100 Page Rating;
traffic is the crawl's estimated monthly organic traffic, lengths are characters.
Ahrefs leaves page text out of tables: page_raw_text reads Text_truncated.
issue marks columns compared with the compared crawl: NAME (changed) for a
Changed field, NAME (% change) for a DiffPercent one. pages reads each as NAME,
the value in the crawl, and NAME (previous), the value in the compared crawl;
a page missing from the compared crawl has no (previous) columns. Such issues
need a comparison crawl. Other field kinds stop with an error.

auth import:
  --browser-profile P   Ardia profile directory name or absolute path
                        (default Default); Ardia import is macOS-only
  --cookies-file FILE   Explicit cookie JSON via SweetCookie instead of Ardia
                        Imports only; no network request

Options (after any command):
  --session-file PATH   Override the saved owner-only Ahrefs cookie jar
  --timeout DURATION    Whole-command deadline, e.g. 60s (default 60s)
  --json                Accepted; output is always JSON
  -h, --help            Show this help without accessing cookies or the network

Sign in to app.ahrefs.com in the selected Ardia profile, then run auth import.
Only import accesses Ardia/SweetCookie and may require OS Keychain access.
It saves Ahrefs session/protection cookies in the OS config directory under
ahrefs/session.json with owner-only permissions. Workflow commands read this
jar directly without Ardia or Keychain access. auth status reads the jar
locally; session_available means a local unexpired session cookie exists,
not that Ahrefs has validated it. Cookie values are never printed.
Run auth import again after signing in or when saved cookies expire.

All network commands are read-only web queries, even though Ahrefs uses POST.
No API key, paid export, crawl start, settings change or browser automation is
used at runtime. HTTP errors, redirects, login/protection pages and rate limits
stop the command without retries. Honor Retry-After and resolve the condition
before rerunning. Errors go to stderr; failed commands emit no result JSON.

Examples:
  go run ./ahrefs issues 123 --crawl 31-10-2026T161144
  go run ./ahrefs issue 123 ISSUE_ID
  go run ./ahrefs pages 123 --crawl 31-10-2026T161144 --issue ISSUE_ID --all
  go run ./ahrefs pages 'https://app.ahrefs.com/site-audit/123/data-explorer?current=31-10-2026T161144&issueId=ISSUE_ID&filterId=FILTER_ID&columns=url,httpCode'
`
