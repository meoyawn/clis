# linkedin

A Go CLI that returns LinkedIn people searches, company people and job openings, profiles, mutual connections, messages, text posts and private analytics as JSON using your browser's
signed-in session. Cookie import uses [SweetCookie](https://github.com/steipete/sweetcookie/).

```sh
go run . auth login --browser ardia
go run . companies people example-company
```

Requires Go 1.27.3 or newer. Examples use placeholder company slugs and IDs;
replace them with the company you want to look up.

```sh
go run . --help
go run . companies people --help
go run . companies jobs --help
go run . people search --help
go run . people profile --help
go run . people mutuals --help
go run . auth login --help
```

Every command supports `-h` and `--help`. Use `go run . help <command>` for
the same help, for example `go run . help companies people`.

## Authentication

Sign in to linkedin.com in your browser, then import its cookies:

```sh
go run . auth login                         # first usable browser session
go run . auth login --browser ardia --profile 'Profile 1'
go run . auth login --browser chrome --profile 'Your Chrome'
go run . auth login --browser arc
go run . auth login --cookies-file /path/to/cookies.json
go run . auth status
go run . auth logout
```

The JSON import accepts SweetCookie's cookie array or `{ "cookies": [...] }`
format. It must contain `li_at` and `JSESSIONID` for `.linkedin.com` from the
same signed-in browser profile. Browser import may prompt for Keychain/keyring
access. `ardia` (macOS only) is read through the workspace's shared `ardia`
module; its `--profile` names an Ardia profile directory, default `Default`.
Without `--browser`, login tries Ardia first, then SweetCookie's default
browsers. All unexpired LinkedIn cookies from that same browser profile and
container are saved, not just the two authentication cookies, in `cookies.json`
under the OS user configuration directory's `linkedin` folder (on macOS,
`~/Library/Application Support/linkedin`). The directory is mode `0700`, and
the file is mode `0600`. Set `LINKEDIN_CONFIG_DIR` to choose another directory.

Sessions imported from Ardia (`--browser ardia`, or auto-selected Ardia)
execute authenticated requests inside the running Ardia browser. The live
browser supplies its own cookies, CSRF token, headers, and origin, so cookie
rotations stay in the browser jar; the saved snapshot is not replayed or
rewritten. Ardia must be running and signed in at linkedin.com. If it is
unavailable, or a request is redirected or challenged, the command stops
without falling back to saved cookies or retrying. Complete any sign-in or
checkpoint in Ardia and retry, or re-import another browser session.

Other browser and cookie-file imports (`chrome`, `arc`, `--cookies-file`, etc.)
replay the saved LinkedIn cookies with Chrome-compatible TLS and HTTP/2
fingerprints and browser headers. Cookie values rotated by LinkedIn responses
are written back atomically to `cookies.json`, so the CLI and your browser stay
on the same session instead of one invalidating the other.

`auth login`, `auth logout`, and `auth status` without `--online` work locally
without HTTP calls. Local `auth status` checks whether the saved cookies exist
and have expired. `auth status --online` verifies the session with one
read-only `GET /voyager/api/me` request and reports `verified`, `checked_at`,
`http_requests`, and the names of any cookies updated by the response (for
snapshot-backed sessions; Ardia keeps rotations browser-side). On failure it
still prints status JSON with a warning and writes the detailed HTTP
diagnostics to stderr. For an Ardia session, the online check runs in the live
browser and can verify even when the local snapshot has expired, with a
warning; local status without `--online` still reports the saved snapshot.
Cookie values are never included in command output. `logout` removes the local
copy; it does not sign your browser out. For snapshot-backed sessions, re-run
`auth login` after signing in again if LinkedIn rejects the saved cookies. For
Ardia-backed sessions, fix the session in Ardia instead of retrying with the
stale snapshot.

## Company people

Company accepts the URL slug, numeric ID,
company URL (including `/people/`), or organization URN:

```sh
go run . companies people example-company
go run . companies people https://www.linkedin.com/company/example-company/
go run . companies people 123456789
go run . companies people example-company --limit 24
go run . companies people example-company --start 49
go run . companies people example-company --all
```

The default returns up to 49 people. `--limit N` requests up to N;
`--all` fetches all results LinkedIn makes available and overrides `--limit`.
`--start N` resumes at a result offset. Flags can precede or follow the company.
Use `--connections-only --all` to list your first-degree connections at the
company. This applies LinkedIn's network filter and rejects results whose
connection degree does not confirm that scope.

Output includes `company`, `people`, `total`, `returned`, `start`, `has_more`,
and `next_start`. Each person has `name`, `headline`, `location`, `url`, and
available profile/member URNs and connection degree. Results retain LinkedIn's
search order; profile URLs have tracking parameters removed. `next_start` is
`null` when there are no more pages. `total` is LinkedIn's reported search count,
which can change or be restricted by your account.

Successful commands emit JSON to stdout. Help is plain text. Diagnostics go to
stderr; failures exit nonzero without emitting a partial result.

## Company job openings

```sh
go run . companies jobs sanity-io
go run . companies jobs https://www.linkedin.com/company/sanity-io/jobs/ --all
go run . companies jobs 18400536 --limit 5
go run . companies jobs sanity-io --start 25
```

Accepts the same company identifiers as `companies people`, including `/jobs/`
URLs. Returns up to 25 jobs by default; `--limit N` bounds results and `--all`
fetches every available page. Use `next_start` with `--start` to resume.

Uses LinkedIn's company-filtered listings API with Worldwide scope and no
keyword restriction. The company's jobs tab shows only a few recent roles;
its newer semantic search can silently substitute a country for Worldwide.
This command verifies the returned geography and each card's company ID.
Slugs require one company lookup, followed by one GET per page of up to 25.
Requests use the existing spacing and authentication, without automatic retries.
Unknown responses, incomplete cards and repeated pages fail without partial JSON.

Output contains `company`, `jobs`, `total`, `returned`, `start`, `has_more`,
`next_start`, and `fetched_at`. Each job includes `id`, `title`, `company`,
`location` (including any workplace label), and a direct LinkedIn job `url`.
Optional `listed_at` is a UTC timestamp; `details` preserves additional card text,
which can include compensation. No description or application form is fetched.
Job IDs are deduplicated while preserving search order. `total` is LinkedIn's
reported count, not the employer's own vacancy inventory; it can change between
pages. A LinkedIn listing does not verify that its external application is open.

## Keyword people search

Run one query or a batch of name/affiliation variants:

```sh
go run . people search 'Trung Kien Ngo Oulu'
go run . people search 'Trung Kien Ngo Oulu' 'Ngo Trung Kien Palermo' --limit 5
go run . people search 'Example Person Example Company' --save-response private/search.json
```

Quote each complete query separately. Queries run sequentially with the usual
request spacing; they are not combined into a single Boolean query. Use relevant
keywords directly, without a web-search-only `LinkedIn` suffix or `site:` operator.

Output contains `searches` and `fetched_at`. Each search preserves its `query`,
`search_url`, `people`, `returned`, and `has_more`. The first page only is read;
`--limit` accepts 1–10 (default 10) per query. `has_more` also includes results
omitted by that limit; no total or complete-coverage claim is inferred.

Each query makes one authenticated HTML GET to the captured people-search route.
The parser verifies the search box's keyword state, including the initial
document's JSON hydration records, without executing scripts. It does not replay
typeahead, search-history, analytics, or profile-prefetch requests. Failures stop
the batch without retries, later queries, or partial JSON. Zero matches require
the explicit visible "No results found" state; unrecognized pages fail.

Search results are discovery candidates, not confirmed identities or mutuals.
Read the strongest candidate with `people profile`, corroborate the affiliation,
then use `people mutuals` for verified introduction paths. A zero-person company
listing does not establish that no personal profile or warm path exists.
`--save-response` writes raw documents to a new private 0600 file, including
available documents on failure; never commit those captures.

## Profiles and referral introductions

```sh
go run . people profile example-person
go run . people profile https://www.linkedin.com/in/example-person/
go run . people profile example-person --summary
go run . people profile example-person --save-response private/profile.json
go run . people mutuals example-person --limit 3
go run . people mutuals urn:li:fsd_profile:ACoExample
```

`people profile` returns the name, headline, about text, canonical profile URL,
available location, profile/member URNs, and `sections` containing readable text
blocks and links with a `source_url` for each section. It resolves the profile
with one API call, then reads the profile overview and full experience document
one after the other: three GET requests, not one call per role.
The experience page retains position groups, dates, locations, descriptions,
skills attached to positions, and linked work, with a `fetched_at` timestamp.
When the profile exposes its exact-target deferred card request, one additional
read-only component POST retrieves Highlights. Shared workplaces, education and
other rendered relationship evidence appear in `sections`, with the profile as
their source. The parser follows only selected card content for the resolved
person. A Highlights Message action must identify that exact recipient; its
label retains Premium requirements, and suggested draft text is omitted from
the URL. A Message action does not establish free access or permission to send.
Private response captures include this component's request and response.
Lazy overview sections and further pagination
are not inferred to be empty. No browser scripts or analytics run.

`--summary` preserves the original one-request identity/summary response. Internal
messaging and mutual lookups keep using that lightweight API. Neither output
exports private contact fields. A profile document may contain multiple degree
UI alternatives; the exporter omits them rather than claiming a relationship.
Use `people mutuals` to establish an exact-target introduction path.

`--save-response PATH` saves the raw API and document responses for inspecting a
changed layout. The capture uses mode 0600, never overwrites an existing file,
and can contain private profile data. It is separate from successful stdout.

`people mutuals` resolves the target profile, loads its document, and follows
only a link explicitly labelled as mutual connections by that profile, for its
exact identifier and first-degree network. If LinkedIn does not expose that
action, it fails without searching or returning generic contacts. Successful output includes
`verified: true`, the canonical target profile, the observed `search_url`, and
the source label in `profile_evidence`; older cached output without verification
is unverified. Verification establishes the LinkedIn introduction path, not
willingness to refer or the strength of the relationship.
It reads up to 10 contacts from the first page and reports `has_more` without
fetching another page. `--limit` accepts 1–10. All inputs need three sequential
requests on success, including profile URNs. It parses result cards using
semantic attributes, ignoring sidebar/related-person links and scripts.
An unrecognized response or non-first-degree result fails explicitly.
No scripts, analytics, messages, or connection requests are executed.
Results are potential introduction paths; willingness to refer remains unconfirmed.

To inspect a changed response, pass `--save-response private/mutuals.html`
after creating the ignored `private/` directory. The new capture file is written
with mode 0600 and is never overwritten. It can contain private profile data.

## Connection requests

```sh
go run . people connect https://www.linkedin.com/in/example-person/
go run . people connect example-person --send
go run . people connect example-person --note "Approved note text" --send
```

Run from this module. The default is a read-only preview with the signed-in
sender, resolved recipient, `note` when given, `can_connect`, `pending`,
`profile_evidence`, `sent` and `checked_at`. Review the exact sender and recipient
with the human before using `--send`. `--note` adds an approved plain-text note
of up to 300 characters, sent as `customMessage` in the same POST; review its
exact text too. The field comes from LinkedIn's web client
(`verifyQuotaAndCreateDashRequestV2`), not from a captured request. The readback
confirms the invitation, not the note text. LinkedIn rejects the POST when the
account's note quota is used up or the note is over the account's own limit:
a 265-character note got HTTP 400 `CUSTOM_MESSAGE_TOO_LONG` on 5 December 2026,
so accounts without Premium are capped lower, at 200 by LinkedIn's stated limit.

The profile must expose a Connect control bound to that recipient's member ID,
name and invitation URL. Controls under More are supported by reading the exact
member's current model state and resolving only that selected menu variant.
Native invitation-screen navigation is checked against the target member ID,
profile URN, canonical profile URL and invitation/disabled state bindings.
This also supports visible Connect controls whose placeholder URL is the home
page, provided their native invitation action confirms the same target.
Dormant serialized alternatives, other people's controls, disabled actions and
ambiguous states do not authorize a send. A target-specific Pending control,
including the selected More-menu variant, returns a no-op even with `--send`; the command never withdraws,
accepts or resends an existing invitation. Unsupported states, including profiles
already connected without a supported control, fail without a POST.

The endpoint and no-note payload were captured from Chrome on 26 October 2026
using request-stage interception; the inspection request was aborted before
transmission. An approved send makes one `verifyQuotaAndCreateV2` POST and one
profile readback. `sent:true` requires the exact target's Pending control; HTTP
success alone is insufficient and Pending does not mean the person accepted.
There are no automatic retries. After an uncertain outcome, inspect with the
read-only command before deciding whether to retry. Tests use synthetic profiles
and mocked requests, never live invitations.

Preview makes four sequential GETs. Sending a new invitation adds one POST and
one GET. Authentication failures, restrictions and rate limits stop the command.

## Direct messages and free InMail

```sh
go run . messages read example-person
go run . messages send example-person --text-file /path/to/message.txt
go run . messages send example-person --text-file /path/to/message.txt --send
```

`messages send` previews by default. Show the human the exact recipient and final
text, including links, and wait for explicit approval before adding `--send`.
Use UTF-8 plain text with ordinary URLs: LinkedIn does not interpret Markdown.
File contents, including newlines, are sent unchanged.

For a new conversation, preview and send both check the exact recipient's
compose options. Open Profile recipients with a confirmed "Free message"
context use the InMail payload automatically; preview returns `free_inmail:true`.
No subject is added. Paid, blocked, unknown, or unsupported compose modes stop
without sending or spending credits.

Both commands identify the signed-in mailbox and resolve the recipient, then
look up their direct conversation. If present, they verify its two participants
before reading one page of recent messages. Reading sends no read receipts.
No historical pagination is performed. Sending first checks that page for an
identical outgoing message and returns `already_present:true` without sending
it again. This does not search older messages or prevent concurrent sends.

Read output preserves `renderContent`, including InMail's `hostUrnData.type`.
LinkedIn's message presenter suppresses the normal sent indicator when the
message subtype is `INMAIL`, including free Open Profile InMail. Becoming
connections does not reclassify an existing InMail message. A stored message,
`deliveredAt`, or `sent:true` receipt confirms server acceptance, not that the
recipient has received or read it.

An actual send makes a single POST using the observed `createMessage` contract.
Only a matching server receipt is reported as `sent:true`. No send is retried
automatically. After an uncertain outcome, read the conversation and inspect
the returned text and origin token before deciding whether to send again.
Test changes with local fixtures or mocks; never send live test messages.

## Posts

Run these commands from this module:

```sh
go run . posts create --text-file /path/to/post.txt --image /path/to/illustration.webp
go run . posts create --text-file /path/to/post.txt --image /path/to/illustration.webp --publish --expect-author https://www.linkedin.com/in/example-person/ --expect-sha256 PREVIEW_HASH
go run . posts read urn:li:activity:123456789
go run . posts read https://lnkd.in/p/example
go run . posts edit urn:li:activity:123456789 --text-file /path/to/replacement.txt
go run . posts edit urn:li:activity:123456789 --text-file /path/to/replacement.txt --apply --expect-author PROFILE_URL --expect-sha256 PREVIEW_HASH --expect-current-sha256 CURRENT_TEXT_HASH
go run . posts comment urn:li:activity:123456789 --text-file /path/to/comment.txt
go run . posts comments urn:li:activity:123456789
```

Create previews by default, using two sequential identity GETs. It prints the
signed-in author, exact plain text, optional image metadata, SHA-256, public audience and comment setting.
Show the full package to the human and obtain approval before adding `--publish`.
The author and content hash must match that review. Text is limited to 3,000 UTF-16
code units; no truncation, scheduling or link-preview cards. One native PNG, JPEG
or WebP image up to 5 MiB is supported. The content hash includes its exact bytes;
preview never uploads. Publishing initializes an upload, PUTs the reviewed bytes,
registers the returned asset, and binds that asset to the new post.

An approved publication records a new private 0600 attempt before one CreatePost
POST. It saves the raw receipt privately, requires an error-free activity receipt,
and independently reads the exact permalink to verify author, text and uploaded image asset. Only then
does output report `published:true` and `verified:true`. A confirmed duplicate is
a no-op; any uncertain attempt blocks another POST, including across invocations.
Inspect the account and private record before manually deciding how to reconcile
it. There are no automatic retries or live test posts. The request contract was
captured and aborted before transmission on 27 October 2026; successful live
publication has intentionally not been tested with an unapproved post.

Read accepts an exact activity URN or canonical LinkedIn feed-update permalink.
It checks the activity marker and focus card, excluding comments and sidebar
content. `--save-response NEW.html` creates a private debugging capture.

Read and edit accept `https://lnkd.in/p/` short links. Resolution sends no account
cookies to the shortener and accepts only LinkedIn post destinations. A share
permalink is read to identify its activity rather than treating its share ID as
an activity ID.

`posts edit` changes only your own post commentary. Preview verifies the signed-in
owner, exact current post and native edit form, then prints the current text hash,
replacement hash and original image assets. The read-only native menu and screen
requests are POSTs, but do not save, publish or upload anything. `--apply` requires
an authorized edit and the three expectation flags; a concurrent text change stops
the update. The observed contract comes from the exact post's hydrated control
menu, returned Edit post navigation and native edit form, inspected on 27 October
2026. Only its existing-media launch and observed UpdateNormShare chain is followed, with final updates required to
bind the exact activity and replacement text. All other form state is preserved.
The command journals the attempt and raw receipts privately, makes no automatic
retry, and independently verifies the original author, text and image assets.
An uncertain attempt blocks resending; an already matching readback is a no-op.
Use `--save-response NEW.rsc` to save a private edit-form contract capture.

Comments are restricted to your own posts and 1,250 UTF-16 code units. Preview
prints author, parent, exact text and a package hash. Use `--publish --expect-author
PROFILE_URL --expect-sha256 HASH` only for an approved package. A private attempt
precedes the single comment POST. Readback must identify the exact comment, owner,
parent and text, including expanded external-link targets. An existing matching
comment is a verified no-op and reconciles a saved uncertain attempt. Without a
matching readback, an uncertain attempt blocks another send. `posts comments`
reads the rendered first page; it does not exhaust older history.

## Article drafts and contract inspection

```sh
go run . articles read-draft https://www.linkedin.com/article/edit/123456789/
go run . articles delete-draft 123456789
go run . articles delete-draft 123456789 --delete --expect-author PROFILE_URL --expect-sha256 PREVIEW_HASH
go run . api capture --save-response /private/path/new.html https://www.linkedin.com/article/edit/123456789/
```

Draft deletion requires the exact reviewed personal draft, its sole signed-in
author, DRAFT state and no scheduled/published metadata. The CLI saves a private
copy before one DELETE and independently queries the exact draft finder to verify
absence. A timeout is not retried. Published articles are refused. The endpoint
comes from the editor's observed public application bundle, not a guessed route.

`api capture` is a read-only debugging tool for LinkedIn pages/API responses and
observed public `static.licdn.com/aero-v1/sc/h/` assets. It saves a new 0600 file,
never executes scripts or follows redirects, and never sends cookies to the asset
host. Keep captures outside Git. Website UI/network inspection is for learning
changed contracts; perform account actions and verification through the CLI.

## Experience media

`go run . experience link <profile> --position-id ID --url URL` previews
replacing all media on one owned experience entry with a single native link
card. Use `--append` to keep the current cards and `--title` for a readable
caption. `--apply` checks the new link and all retained cards, including links
under “Show all media.” It preserves the
description, skills, dates and profile intro, keeps notifications off, saves
a private backup and never retries an uncertain save. `--save-response NEW_FILE`
captures the native URL preview privately. A failed URL preview stops before
any profile write; HTTP and HTTPS previews may differ in LinkedIn's cache.

Use `profile education-cards --help` to edit an education entry’s named links
and description. Use `profile project-update --help` to update a project's
description and optionally attach a link. Both read the owner's exact entry
and verify the saved links on the profile.

## Private analytics

```sh
go run . analytics summary
go run . analytics summary --save /private/path/before.json
go run . analytics summary --save /private/path/after.json
go run . analytics compare /private/path/before.json /private/path/after.json
```

Summary verifies the signed-in owner and reads the dashboard with three sequential
GETs. It returns profile viewers, post impressions, search appearances and optional
followers, preserving each card's displayed period, comparison text, source URL
and UTC fetch time. Different cards can cover different periods; search reporting
can lag. Rounded values keep their display text with a null exact count. Missing
requested cards fail explicitly instead of becoming zero. No viewer identities
are exported. `--save` creates a new 0600 snapshot; `--save-response NEW.html`
creates a private raw capture. Neither overwrites a file.

Compare is local-only. It verifies account identity and increasing timestamps,
and calculates a difference only for exact counts with matching period labels.
Overlapping rolling totals are not new events; aggregate changes cannot establish
that a particular post caused profile visits, search appearances or interviews.
Take a baseline before publication and fresh snapshots after 24 hours, 72 hours
and seven days; preserve the dated windows when assessing the experiment.

## HTTP budget

Reading messages uses three GET requests without an existing conversation and
four with one. A new-message preview/send adds one compose-options GET and,
for free InMail, one compose-context GET. Actual sending adds one POST.

The company people API accepts the company ID directly, so no general search or HTML
page load is needed.

- Slug or slug URL: one lookup, then one request per page.
- Numeric ID, ID URL, or organization URN: one request per page.
- Pages request up to 49 people, with smaller counts for the final limit.
- Requests within one command start at least two seconds apart, except for the
  two independent profile-document reads explicitly run concurrently. Run separate
  commands sequentially and wait at least two seconds between them; independent
  processes do not share a rate limiter. These are local operating defaults,
  not published LinkedIn safe limits.
- No browser navigation, profile-by-profile lookups, analytics, or eager
  pagination. No automatic retries on failures or rate limits.

Authentication redirects, checkpoints, and rate limits stop the command; it
does not attempt to work around them. For Ardia-backed sessions, complete any
sign-in or checkpoint in Ardia and retry. For snapshot-backed sessions,
re-import cookies after signing in again.
A later page that unexpectedly reports zero total results fails explicitly
instead of claiming an incomplete export is complete. These limits reduce
unnecessary traffic; unofficial API access can still trigger LinkedIn checks.

This uses LinkedIn's browser API and observed persisted query IDs.
If LinkedIn changes that API, the CLI reports an error. HAR files, credentials,
and the compiled executable are excluded from version control. Test fixtures
retain the captured response structure with synthetic people and no cookies.

HTTP and transport failures include detailed diagnostics on stderr: method,
URL, timing, selected request/response headers, request JSON structure, and up
to 16 KiB of the error response (including service error codes and messages).
Cookie/auth headers are omitted; credentials, message text, and subjects are
redacted. stdout remains reserved for successful JSON results. Diagnostics can
still contain recipient identifiers and server error details, so review them
before sharing.

```sh
go test ./...
moon run linkedin:lint
```

## Privacy

Browser cookies and exported people data are private. Keep them outside this
repository, and remove cookies, authorization headers, profile identifiers,
and personal data before sharing logs, network captures, or bug reports.
The fixtures in `testdata/` use synthetic people and placeholder company IDs.

## License

Copyright (C) 2026 meoyawn. Licensed under the GNU General Public License,
version 3 only ([GPL-3.0-only](LICENSE)).
