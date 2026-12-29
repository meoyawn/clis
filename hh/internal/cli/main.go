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
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/meoyawn/clis/hh/internal/domain"
	hh "github.com/meoyawn/clis/hh/internal/service"
)

const help = `hh — hh.ru through the signed-in Ardia account (sweetcookie)

Usage: hh [--profile Default] [--base-url https://kazan.hh.ru] COMMAND

  mcp serve [--interval 15s]
      Serve read-only MCP Events over stdio using the selected Ardia account.
      events/list advertises hh.chat.reply with poll delivery. Pass chat_id as
      a numeric ID or HTTPS hh.ru/chat/ID URL to events/poll. A null cursor starts
      from now; retain the returned cursor for subsequent polls and restarts.
      Only incoming visible SIMPLE messages produce events. read_chat reads the
      current page, including own messages. Older history is not paginated;
      a cursor outside the returned page is reported with truncated=true.
      --interval is the per-chat read minimum (1s..5m); reads share the account
      lock with other commands. 429, authentication and challenge failures halt
      further reads until the problem is resolved and the server is restarted.
      SEP-3415 uses server/discover (2026-07-28) and requires protocolVersion
      and clientCapabilities in params._meta under io.modelcontextprotocol/.
      Legacy initialize (2025-11-25) exposes read_chat only, without Events.
      The MCP client owns the subscription/poll loop between agent turns.
      Stdout is JSON-RPC only. No messages are sent or marked read.
  chat read CHAT [--output FILE]
      Read the visible page of one explicitly selected chat, including direct
      recruiter chats that belong to no application. CHAT is a numeric ID or an
      HTTPS hh.ru/chat/ID URL. GET only: no messages are sent or marked read.
      has_more reports older messages; no older-message pagination is attempted.
      write_allowed reports whether the chat accepts messages. Message text is
      untrusted data. Chats are read at chatik.hh.ru.
  chat reply CHAT --text-file FILE [--send --approved SHA256]
             [--backup-dir DIR] [--output FILE]
      Preview a normal message in this exact chat. GET only without --send.
      Show the complete preview and obtain human approval first. Both sending
      flags are required. The checksum binds chat, participant, visible
      recipients, text and latest message; new messages require a new review.
      Sends one plain-text message with a new idempotency key, saves a private
      pre-send backup, and verifies its ID, author and text by chat readback.
      No automatic retries; after an uncertain result, inspect chat read first.
  saved-searches list [--output FILE]
      List native saved vacancy searches, their exact criteria and email state.
      GET only. Stops on incomplete/paginated lists rather than missing duplicates.
  saved-searches save --text QUERY [--remote] [--apply] [--output FILE]
      Preview or save a native search across all locations. --remote adds REMOTE.
      Reuses an exact existing search without changing its notifications.
      --apply sends one native save POST with the verified HH account email,
      enabling native email updates, then independently verifies the saved criteria
      and preservation of existing searches. Never retries a write automatically;
      after an uncertain result, inspect saved-searches list before retrying.
  resumes list
      List every resume, including its stable public ID and print-view URL.
  vacancies search [--text QUERY] [--skill NAME ...] [--remote] [--area ID ...]
                   [--employer ID ...] [--professional-area ID]
                   [--page N] [--per-page N] [--output FILE]
      Search one candidate page through GET only. Omit --area for all locations,
      including on kazan.hh.ru; returned criteria must confirm the requested areas.
      --remote requires work_format=REMOTE. --skill matches ANY requested actual
      key-skill tag, ignoring case and surrounding spaces, never description text.
      Each candidate's live vacancy is read sequentially to verify its tags.
      Without --text, quoted skill names form an OR query to discover candidates.
      HH's observed vacancy search has no native key-skill filter: discovery uses
      text search, so tags outside that candidate pool may be missed. Supply a
      broader --text query to expand discovery; only exact tags qualify results.
      total_candidates and next_page refer to discovery, not skill-filtered matches.
      --page is zero-based (default 0); --per-page is 1..100 (default 20).
      HH can add advertised vacancies beyond --per-page; they carry is_ad=true.
      --employer limits exact HH employer IDs and can be used without text.
      --professional-area resolves the category's current professional-role IDs
      from HH's native dictionary before searching; 11 is Information Technology.
      The returned criteria and every result's employer are verified. Category
      searches add one dictionary GET per page; all requests remain sequential.
      HH exposes at most the first 2000 candidates. Results include salary amounts,
      currencyCode, gross flag and HH pay-period mode when supplied by the employer.
      --text is sent unchanged using HH's query language (article/25295):
      AND, OR, NOT, parentheses, quoted phrases, !exact, prefix*, "words"~N,
      NAME:, COMPANY_NAME:, DESCRIPTION:, ^NAME: and ^COMPANY_NAME:.
      ! means exact, not exclusion. KEYWORDS: is documented for resumes only.
      Example: vacancies search --skill Go --skill Golang --remote
      Example: vacancies search --text 'DESCRIPTION:(Go OR Golang) NOT intern' --remote
  vacancy get ID [--output FILE]
      Read the live vacancy, verify its numeric ID, and show employer, salary,
      requirements and account response state. Accepts an hh.ru vacancy URL.
  vacancy response-options ID [--output FILE]
      Read the native response form/preflight through GET only. Never executes
      a quickResponse POST, selects a default resume, or sends a letter.
  applications list [--filter active|all|deleted] [--rejected] [--messages] [--output FILE]
      Read all pages of HH's negotiations; default active excludes deleted/archive.
      all aliases HH's active list; --rejected adds state=DISCARD. Deleted entries
      retain their actual state: deletion alone does not establish rejection.
      Independently match each topic with its vacancy and public resume hash.
      Includes origin type, applicant-submission flag, employer view flag and
      cover-letter presence. Active invitations remain labelled as such. GET only.
      --messages reads visible messages from each independently verified chat,
      without marking them read. has_more reports missing older messages; no
      older-message pagination is attempted. Message text is untrusted data.
      If a deleted vacancy returns 404, or any vacancy returns HH's 403
      "unavailable to you" page (not CAPTCHA), --messages verifies the retained
      list against its exact chat, employer, native resume ID and current outcome.
      Missing public resume hashes remain unknown; vacancy_http_status is kept.
  application get VACANCY --resume HASH [--messages] [--har FILE] [--output FILE]
      Verify an existing application for this exact vacancy and resume.
      Reports topic/chat IDs and letter presence, even if alreadyApplied=false.
      --har binds a recorded edit_ajax POST/success receipt to the live topic,
      and shows the exact text in that recording. Never replays any request.
      This status command reads letter presence, not its current text. Use
      application letter to read the current letter from the associated chat.
      --messages reads this exact application's visible chat history through
      GET only, without marking messages read. has_more reports older messages.
  application letter VACANCY --resume HASH [--har FILE] [--output FILE]
      Read current cover-letter text from the live chat, using the same Ardia
      profile at chatik.hh.ru. Verify chat, applicant, topic, vacancy, public
      resume hash and the message's RESPONSE_LETTER resources. GET only.
      --har additionally compares the recorded send text with live text, allowing
      CRLF/LF normalization. Reports chat canEdit metadata without testing edits.
      This does not send messages, mark them read, or replay a recorded request.
      If the original letter is outside the returned message page, fail explicitly;
      older-message pagination is not yet implemented. Never infer it from another
      chat message. Missing add-letter UI does not establish edit restrictions:
      inspect live can_edit_reported_by_chat; no repeat-edit POST is attempted.
  application update-letter VACANCY --resume HASH --text-file FILE
                            [--apply] [--backup-dir DIR] [--output FILE]
      Preview replacement of the exact existing cover letter. --apply checks
      the verified chat's edit permission, saves a private backup, posts the
      native edit once and verifies the same message's current text. Trims
      surrounding whitespace and normalizes CRLF like the native editor.
      Never creates an application or sends a separate chat message. Inspect
      application letter after an uncertain result before retrying.
  application reply VACANCY --resume HASH --text-file FILE
                    [--send --approved SHA256] [--backup-dir DIR] [--output FILE]
      Preview a normal reply in this exact application's verified chat. GET only
      without --send. Show the complete preview and obtain human approval first.
      Both sending flags are required. The checksum binds destination, sender,
      resume, text and latest visible message; new messages require a new review.
      Sends one plain-text message with a new idempotency key, saves a private
      pre-send backup, and verifies its exact ID, author and text by chat readback.
      Never applies again or edits the cover letter. No automatic retries;
      after an uncertain result, inspect application get --messages first.
  application questions VACANCY [--output FILE]
      Read the full native questionnaire, without sending or choosing a resume.
      Open text and one selected ID per radio/checkbox question are supported.
      An open question with listed choices takes a choice ID or free text.
      Multiple selections and access challenges stop.
  application prepare VACANCY --resume HASH --text-file FILE [--answers-file FILE] [--output FILE]
      Prepare an exact local application package using GET requests only.
      Check live eligibility, selected resume/print view and letter limit.
      Includes destination, salary, letter, wire fields and review_sha256.
      For a questionnaire, --answers-file is a JSON object mapping question
      IDs to complete text answers or exact single-choice IDs. Questions,
      choices and answers are bound to review_sha256;
      fresh hidden form nonces remain private and are never saved in the draft.
      Use --no-letter instead of --text-file only for an explicitly empty letter.
  application submit --draft FILE [--send --approved SHA256] [--output FILE]
      Without --send, show the saved package locally. Sending requires BOTH
      flags and the human's approval of the package; --approved takes the
      review_sha256 of the unchanged prepared package so exactly it is sent.
      Fresh preflight rejects changed content, prior applications, restrictions,
      changed questions and unsupported forms. POST once, then verify the topic/resume
      against an independent vacancy readback. Never send a live test.
  profile get [--output FILE]
      Read the shared account profile. Profile contacts may appear in ALL
      resumes; this read command does not change them.
  profile contacts get [--output FILE]
      Read shared website links and configured messenger accounts.
  profile contacts update --patch FILE [--apply] [--backup-dir DIR]
      Preview or replace the account-wide otherCommunicationMethods list.
      This changes shared website contacts in ALL resumes. A private backup,
      profile readback, each resume's rendered contact list, and unchanged
      resume content/phone/email/messengers are checked after applying.
      Patch: {"otherCommunicationMethods":[{"value":"https://example.com",
      "description":"Website"}]}. Maximum 10 links. [] clears the list.
      This command does not change phone, email, or messenger accounts.
  profile languages get [--output FILE]
      Read the shared spoken-language selections (not the resume document language).
  profile languages update --patch FILE [--apply] [--backup-dir DIR]
      Preview or replace spoken languages account-wide in ALL resumes. --apply
      saves a private backup, writes once and verifies profile/resume data and
      every employer print view, preserving other content and technical levels.
      Patch: {"language":[{"id":34,"degree":"l1"},{"id":57,"degree":"c1"}]}.
      IDs come from profile get; l1 means native. The nonempty array replaces
      the whole list. Requires the user's authorization; never applies for jobs.
  profile languages verify --patch FILE [--output FILE]
      Read-only profile and all-resume print verification after an uncertain save.
  profile skill-levels get --resume HASH [--output FILE]
      Read levels for the selected resume's skill tags. Levels are shared across
      the account and may appear in other resumes that select the same skill.
  profile skill-levels update --resume HASH --patch FILE [--apply] [--backup-dir DIR]
      Preview or set shared technical-skill levels for tags in this exact resume.
      Patch: {"levels":[{"name":"Stripe","level_id":10}]}.
      Level IDs: 8 basic, 9 middle, 10 advanced. --apply writes changed levels
      once, backs up profile/resumes and verifies every affected print view.
      This may change the displayed level in other resumes using those skills.
  profile skill-levels verify --resume HASH --patch FILE [--output FILE]
      Read-only saved-level and print-view check after an uncertain update.
  resume get ID [--output FILE]
      Export the selected resume's current fields as JSON.
  resume view ID [--html FILE]
      Read /resume/ID?print=true, verify the returned ID and emit its actual
      employer-facing text as JSON. Optionally save original print HTML.
  resume update ID --patch FILE [--apply] [--backup-dir DIR]
      Preview a partial JSON update. --apply performs it, makes a private
      backup, rereads the selected resume and its print view, and checks that
      every other resume's editable fields stayed unchanged. No profile-wide
      update endpoints are used. Arrays REPLACE the entire selected field.
  resume verify ID --patch FILE
      Read-only verification of expected fields against both saved API data
      and the actual print view. Use after an uncertain write, never resend
      blindly. Experience content can be verified after native row-ID cloning.
  resume duplicate ID --browser-metadata FILE [--apply] [--backup-dir DIR] [--output FILE]
      Preview or clone one exact account resume through HH's native adapter.
      Metadata contains origin, user_agent, captured_at and user_print from a
      paused native Duplicate request; no cookies/tokens, no invented values.
      --apply writes once, saves a backup, binds the returned URL to exactly one
      new public hash and verifies all existing resumes stayed unchanged.
      Reports actual clone status/visibility; never calls a publish endpoint.
      After an uncertain write, list/get/view before retrying to avoid duplicates.
  resume complete ID --browser-metadata FILE [--apply] [--backup-dir DIR] [--output FILE]
      Preview or finish a fully populated clone whose only remaining builder
      step is profession confirmation. Retains its current title, profession,
      contact/privacy settings and content. Other builder flows stop explicitly.
      --apply can publish under the existing access settings: user authorization
      is required. Saves a backup, posts once, checks the completion receipt,
      all resume content, shared profile fields and the employer print view.
      Does not apply for jobs. An uncertain result requires readback, not retry.
  har inspect FILE
      Offline, redacted endpoint/request-schema summary of a recorded HAR.
  --help
      This help is the source of truth for agents and iterative development.

ID is the 38-character hash from /resume/HASH, or an HTTPS hh.ru resume URL.
The SAME ID selects reads, writes and the employer print view. No default
resume, list index, numeric database ID, "latest", or title-based selection.
N resumes are supported. Changes to one resume must not modify any other.
Shared profile contacts have a separate explicit command, with account scope.
The print view reports actual website links and generated_phone_shortcuts.
WhatsApp/Viber/Telegram phone shortcuts are HH-generated controls for a saved
phone number, even when communicationMethods contains no messenger account.
Their presence does not establish that the human uses those services. HH's
recorded renderer exposes no separate switch to disable these phone shortcuts.
HH requires at least one phone record in the recorded resume schema: sending
phone:[] is rejected. To remove the phone and generated buttons from display,
use hiddenFields:["phones","other_contacts"] on the selected resume. This
also hides its website-contact block. Preserve wanted website URLs elsewhere
in visible prose if the human wants them retained, and verify the print view.
The phone remains stored by HH. Other resumes and account login stay unchanged.
view verifies page identity/rendered content, not that every
contact or sentence matches the human's wishes. Inspect the returned evidence.

Patch fields supported by the recorded native resume endpoint:
  Single string or scalar array (use exported values for enum/number fields):
    title, skills, email, keySkills, professionalRole, workFormats,
    employmentForms, preferredContact, businessTripReadiness, travelTime,
    educationLevel, lang, photo, portfolio, accessType, hiddenFields,
    setkaAccess, autoHideTime
  Object array (export current fields first to see the exact schema):
    experience, primaryEducation, additionalEducation, elementaryEducation,
    attestationEducation, salary, phone, personalSite, recommendation,
    certificate, proftest
  "skills" is HH's ABOUT-ME prose; "keySkills" is the separate tag list (max 30).
  An empty array clears a field only if its exported _conditions permit it.
  Omitted fields are preserved. Null is rejected. Phone requires at least one row.
  Experience uses companyName, position, startDate (YYYY-MM-01), endDate
  (YYYY-MM-01 or null), description, companyUrl, companyAreaId, and optional id.
  Preserve existing IDs/metadata when editing rows. Never send profile resume
  assignment checkboxes, profile-wide fields, or a different resume's row IDs.
  HH may clone a shared experience row when editing one resume: its row ID can
  change, but the public resume ID stays the same. Re-export before a new edit.
  Decoration (logos, computed intervals, display names) and professionId are
  server-owned and omitted from experience patches and content comparisons.
  Scalar examples: {"skills":"New about-me text"}, {"title":"Android engineer"}.
  Salary example: {"salary":[{"amount":600000,"currency":"RUR"}]}.
  Respect the human's gross/net decision; never invent expectations.

Global options (before COMMAND):
  --profile NAME       Ardia profile directory name or absolute path; default
                       Default. Ardia import is macOS-only.
  --base-url URL       HTTPS hh.ru origin; default https://kazan.hh.ru.
  --cookies-file FILE  Explicit cookie JSON through sweetcookie, instead of
                       reading Ardia. Cookies are never printed or persisted.
  --headers-file FILE  Non-secret headers captured from the same Ardia session.
                       User-Agent/client hints are used unchanged; Referer sets
                       the application page context. Cookies/CSRF are rejected.
                       Without this file, use the installed Chrome's version;
                       client hints are never invented. CAPTCHA stops writes.

All network commands take one exclusive local account lock. Run one at a time.
stdout contains successful JSON only. Errors/HTTP diagnostics go to stderr:
method, URL, status, duration, request field names, bounded/redacted response.
No automatic retries. Stop on 429 (honor Retry-After), auth redirects, CAPTCHA,
checkpoints, or restrictions. For an uncertain write, inspect get/view before
retrying. A 200 alone is not proof: update verifies readback and print view.
Print view is the resume content an employer sees; it does not change visibility.
Only application submit with both explicit sending flags can apply to a job.
Applications and chat replies need the human's approval of the exact content. Other commands never apply. No command solves
CAPTCHA or requests SMS codes.

Backups default to $XDG_STATE_HOME/hh/backups (or ~/.local/state/hh/backups).
They contain personal data and use mode 0600. Saved HARs can contain personal
data too: keep them local, omit cookies/tokens and never commit raw recordings.

Do tasks through go run . in /Users/meoyawn/Developer/clis/hh/.
If support is missing or broken, change this CLI, test it with
moon run hh:check and resume through the CLI. To learn a missing HTTP contract,
inspect real browser traffic with the Chrome DevTools MCP; never do the task in
the browser. Tool development does not authorize applications or messages.
`

// Main runs the command-line application.
func Main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	global := flag.NewFlagSet("hh", flag.ContinueOnError)
	global.SetOutput(os.Stderr)
	profile := global.String("profile", "Default", "Ardia profile directory")
	baseText := global.String("base-url", "https://kazan.hh.ru", "HH origin")
	cookies := global.String("cookies-file", "", "inline cookie JSON file")
	headersFile := global.String("headers-file", "", "captured non-secret Ardia session headers")
	global.Usage = func() { fmt.Fprint(os.Stdout, help) }
	if err := global.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	args = global.Args()
	if len(args) == 0 || args[0] == "help" {
		fmt.Fprint(os.Stdout, help)
		return nil
	}
	for _, a := range args {
		if a == "--help" || a == "-h" {
			fmt.Fprint(os.Stdout, help)
			return nil
		}
	}
	if len(args) == 3 && args[0] == "har" && args[1] == "inspect" {
		return inspectHAR(args[2])
	}
	if len(args) < 2 {
		return fmt.Errorf("invalid command %q: run hh --help", strings.Join(args, " "))
	}
	headers, headersErr := hh.BrowserHeaders(*headersFile)
	if headersErr != nil {
		return headersErr
	}
	if args[0] == "mcp" {
		return runMCP(ctx, args[1:], *profile, *cookies, headers)
	}
	if args[0] == "vacancies" && args[1] == "search" {
		return runVacancySearch(ctx, args[2:], *baseText, *profile, *cookies, headers)
	}
	if args[0] == "chat" {
		return runChat(ctx, args[1:], *profile, *cookies, headers)
	}
	if args[0] == "saved-searches" {
		return runSavedSearches(ctx, args[1:], *baseText, *profile, *cookies, headers)
	}
	if args[0] == "application" && args[1] == "reply" {
		return runApplicationReply(ctx, args[2:], *baseText, *profile, *cookies, headers)
	}
	if args[0] != "resume" && !(args[0] == "application" && (args[1] == "get" || args[1] == "letter" || args[1] == "update-letter" || args[1] == "questions" || args[1] == "prepare" || args[1] == "submit")) && !(args[0] == "applications" && args[1] == "list") && !(args[0] == "vacancy" && (args[1] == "get" || args[1] == "response-options")) && !(args[0] == "resumes" && args[1] == "list") && !(args[0] == "profile" && (args[1] == "get" || args[1] == "contacts" || args[1] == "languages" || args[1] == "skill-levels")) {
		return fmt.Errorf("unknown command %q: run hh --help", strings.Join(args[:2], " "))
	}
	if args[0] == "resume" && args[1] != "get" && args[1] != "view" && args[1] != "update" && args[1] != "verify" && args[1] != "duplicate" && args[1] != "complete" {
		return fmt.Errorf("unknown resume command %q: run hh --help", args[1])
	}
	contactsAction := ""
	languagesAction := ""
	skillLevelsAction := ""
	if args[0] == "profile" && args[1] == "contacts" {
		if len(args) < 3 || (args[2] != "get" && args[2] != "update") {
			return fmt.Errorf("profile contacts requires get or update; run hh --help")
		}
		contactsAction = args[2]
	}
	if args[0] == "profile" && args[1] == "languages" {
		if len(args) < 3 || (args[2] != "get" && args[2] != "update" && args[2] != "verify") {
			return fmt.Errorf("profile languages requires get, update or verify; run hh --help")
		}
		languagesAction = args[2]
	}
	if args[0] == "profile" && args[1] == "skill-levels" {
		if len(args) < 3 || (args[2] != "get" && args[2] != "update" && args[2] != "verify") {
			return fmt.Errorf("profile skill-levels requires get, update or verify; run hh --help")
		}
		skillLevelsAction = args[2]
	}
	var id hh.ResumeID
	var vacancyID hh.VacancyID
	var err error
	if args[0] == "vacancy" || args[0] == "application" && (args[1] == "prepare" || args[1] == "get" || args[1] == "letter" || args[1] == "update-letter" || args[1] == "questions") {
		if len(args) < 3 {
			return fmt.Errorf("vacancy %s requires an explicit ID", args[1])
		}
		vacancyID, err = hh.NewVacancyIDFromValue(args[2])
		if err != nil {
			return err
		}
	}
	if args[0] == "resume" {
		if len(args) < 3 {
			return fmt.Errorf("resume %s requires an explicit ID", args[1])
		}
		id, err = hh.NewResumeIDFromValue(args[2])
		if err != nil {
			return err
		}
	}
	options := flag.NewFlagSet(args[1], flag.ContinueOnError)
	options.SetOutput(os.Stderr)
	output := options.String("output", "", "JSON output file")
	htmlOutput := options.String("html", "", "print HTML output file")
	patchPath := options.String("patch", "", "JSON patch file")
	apply := options.Bool("apply", false, "apply after verification")
	backupDir := options.String("backup-dir", "", "backup directory")
	browserMetadata := options.String("browser-metadata", "", "native resume browser metadata JSON")
	resumeText := options.String("resume", "", "explicit resume hash for application")
	textFile := options.String("text-file", "", "exact application letter UTF-8 file")
	answersFile := options.String("answers-file", "", "JSON mapping native question IDs to exact reviewed answers")
	noLetter := options.Bool("no-letter", false, "explicitly prepare without a letter")
	draftFile := options.String("draft", "", "saved application package")
	send := options.Bool("send", false, "send the package the human approved")
	approved := options.String("approved", "", "review_sha256 of the unchanged prepared package")
	harPath := options.String("har", "", "recorded letter success receipt; read only, never replay")
	negotiationFilter := options.String("filter", "active", "negotiation list: active, all or deleted")
	rejectedOnly := options.Bool("rejected", false, "filter negotiation state to DISCARD")
	withMessages := options.Bool("messages", false, "read visible messages from each verified negotiation chat")
	start := 2
	if args[0] == "resume" || args[0] == "vacancy" || contactsAction != "" || languagesAction != "" || skillLevelsAction != "" || args[0] == "application" && (args[1] == "prepare" || args[1] == "get" || args[1] == "letter" || args[1] == "update-letter" || args[1] == "questions") {
		start = 3
	}
	if err := options.Parse(args[start:]); err != nil {
		return err
	}
	if options.NArg() != 0 {
		return fmt.Errorf("unexpected arguments %q", options.Args())
	}
	if skillLevelsAction != "" {
		id, err = hh.NewResumeIDFromValue(*resumeText)
		if err != nil {
			return fmt.Errorf("profile skill-levels requires --resume HASH: %w", err)
		}
	}
	var application hh.ApplicationDraft
	var cloneMetadata hh.CloneMetadata
	if args[0] == "resume" && (args[1] == "duplicate" || args[1] == "complete") {
		if *browserMetadata == "" {
			return fmt.Errorf("resume %s requires --browser-metadata FILE from the native browser request", args[1])
		}
		data, err := os.ReadFile(*browserMetadata)
		if err != nil {
			return fmt.Errorf("read browser metadata: %w", err)
		}
		if err := json.Unmarshal(data, &cloneMetadata); err != nil {
			return fmt.Errorf("decode browser metadata: %w", err)
		}
	}
	var letter string
	var answers map[string]string
	if args[0] == "application" {
		if args[1] == "prepare" || args[1] == "get" || args[1] == "letter" || args[1] == "update-letter" {
			id, err = hh.NewResumeIDFromValue(*resumeText)
			if err != nil {
				return err
			}
		}
		if args[1] == "prepare" {
			if *answersFile != "" {
				data, err := os.ReadFile(*answersFile)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(data, &answers); err != nil {
					return fmt.Errorf("decode questionnaire answers: %w", err)
				}
			}
			if (*textFile == "") == !*noLetter {
				return fmt.Errorf("choose exactly one of --text-file FILE or --no-letter")
			}
			if *textFile != "" {
				data, err := os.ReadFile(*textFile)
				if err != nil {
					return err
				}
				letter = string(data)
			}
		} else if args[1] == "update-letter" {
			if *textFile == "" || *noLetter {
				return fmt.Errorf("application update-letter requires --text-file FILE")
			}
			data, err := os.ReadFile(*textFile)
			if err != nil {
				return fmt.Errorf("read replacement letter %q: %w", *textFile, err)
			}
			letter = string(data)
		} else if args[1] == "submit" {
			data, err := os.ReadFile(*draftFile)
			if err != nil {
				return fmt.Errorf("read application draft %q: %w", *draftFile, err)
			}
			if err := json.Unmarshal(data, &application); err != nil {
				return err
			}
			if !*send {
				return outputJSON(*output, application)
			}
			if *approved == "" {
				return fmt.Errorf("--send requires --approved with the prepared package's review_sha256")
			}
		}
	}
	var patch hh.Object
	if args[1] == "update" || args[1] == "verify" || contactsAction == "update" || languagesAction == "update" || languagesAction == "verify" || skillLevelsAction == "update" || skillLevelsAction == "verify" {
		if *patchPath == "" {
			return fmt.Errorf("%s requires --patch FILE", strings.Join(args[:start], " "))
		}
		data, err := os.ReadFile(*patchPath)
		if err != nil {
			return fmt.Errorf("read patch %q: %w", *patchPath, err)
		}
		if err := json.Unmarshal(data, &patch); err != nil {
			return fmt.Errorf("decode patch %q: %w", *patchPath, err)
		}
		if contactsAction == "update" {
			patch, err = hh.NormalizeContactsPatch(patch)
		} else if languagesAction != "" {
			patch, err = hh.NormalizeLanguagesPatch(patch)
		} else if skillLevelsAction != "" {
			patch, err = hh.NormalizeSkillLevelsPatch(patch)
		} else {
			patch, err = hh.NormalizePatch(patch)
		}
		if err != nil {
			return err
		}
	}
	base, err := url.Parse(*baseText)
	if err != nil {
		return fmt.Errorf("invalid base URL %q: %w", *baseText, err)
	}
	if base.Path != "" && base.Path != "/" || base.RawQuery != "" || base.Fragment != "" {
		return fmt.Errorf("invalid base URL %q: use only an origin", *baseText)
	}
	base.Path = ""
	unlock, err := lockAccount()
	if err != nil {
		return err
	}
	defer unlock()
	client, err := hh.BrowserClient(ctx, base, *profile, *cookies, headers)
	if err != nil {
		return err
	}
	if args[0] == "applications" {
		filter, err := domain.NewNegotiationFilterFromValue(*negotiationFilter)
		if err != nil {
			return err
		}
		data, err := client.ApplicationsFiltered(ctx, filter, *rejectedOnly)
		if err != nil {
			return err
		}
		if *withMessages {
			chatBase, _ := url.Parse("https://chatik.hh.ru")
			chatClient, err := hh.BrowserClient(ctx, chatBase, *profile, *cookies, headers)
			if err != nil {
				return err
			}
			for _, status := range data["applications"].([]*hh.ApplicationStatus) {
				if err := chatClient.ReadApplicationMessages(ctx, status); err != nil {
					return err
				}
			}
		}
		for _, status := range data["applications"].([]*hh.ApplicationStatus) {
			if !status.Verified {
				return fmt.Errorf("topic %s needs --messages to verify its retained chat after vacancy HTTP %d", status.TopicID, status.VacancyHTTP)
			}
		}
		return outputJSON(*output, data)
	}
	if args[0] == "application" {
		if args[1] == "questions" {
			data, err := client.ApplicationQuestions(ctx, vacancyID)
			if err != nil {
				return err
			}
			return outputJSON(*output, data)
		}
		if args[1] == "get" || args[1] == "letter" || args[1] == "update-letter" {
			data, err := client.Application(ctx, vacancyID, id)
			if err != nil {
				return err
			}
			if args[1] == "letter" || args[1] == "update-letter" || *withMessages {
				chatBase, _ := url.Parse("https://chatik.hh.ru")
				chatClient, err := hh.BrowserClient(ctx, chatBase, *profile, *cookies, headers)
				if err != nil {
					return err
				}
				if args[1] == "update-letter" {
					if *backupDir == "" {
						*backupDir = filepath.Join(stateDir(), "backups")
					}
					result, err := chatClient.UpdateApplicationLetter(ctx, data, letter, *apply, *backupDir)
					if err != nil {
						return err
					}
					return outputJSON(*output, result)
				}
				if args[1] == "get" && *withMessages {
					if err := chatClient.ReadApplicationMessages(ctx, data); err != nil {
						return err
					}
				} else if err := chatClient.ReadApplicationLetter(ctx, data); err != nil {
					return err
				}
			}
			if *harPath != "" {
				if err := hh.VerifyRecordedLetter(data, *harPath); err != nil {
					return err
				}
			}
			return outputJSON(*output, data)
		}
		if args[1] == "prepare" {
			data, err := client.PrepareApplication(ctx, vacancyID, id, letter, answers)
			if err != nil {
				return err
			}
			return outputJSON(*output, data)
		}
		data, err := client.SubmitApplication(ctx, application, *approved)
		if err != nil {
			return err
		}
		return outputJSON(*output, data)
	}
	if args[0] == "vacancy" {
		if args[1] == "get" {
			data, err := client.Vacancy(ctx, vacancyID)
			if err != nil {
				return err
			}
			return outputJSON(*output, data)
		}
		data, err := client.ResponseOptions(ctx, vacancyID)
		if err != nil {
			return err
		}
		return outputJSON(*output, hh.Redact(data))
	}
	if args[0] == "profile" {
		if skillLevelsAction != "" {
			var data hh.Object
			switch skillLevelsAction {
			case "get":
				data, err = client.SkillLevels(ctx, id)
			case "verify":
				data, err = client.VerifySkillLevels(ctx, id, patch)
			case "update":
				if *backupDir == "" {
					*backupDir = filepath.Join(stateDir(), "backups")
				}
				data, err = client.UpdateSkillLevels(ctx, id, patch, *apply, *backupDir)
			}
			if err != nil {
				return err
			}
			return outputJSON(*output, data)
		}
		if languagesAction != "" {
			var data hh.Object
			switch languagesAction {
			case "get":
				data, err = client.Languages(ctx)
			case "verify":
				data, err = client.VerifyLanguages(ctx, patch)
			case "update":
				if *backupDir == "" {
					*backupDir = filepath.Join(stateDir(), "backups")
				}
				data, err = client.UpdateLanguages(ctx, patch, *apply, *backupDir)
			}
			if err != nil {
				return err
			}
			return outputJSON(*output, data)
		}
		if contactsAction == "get" {
			data, err := client.Contacts(ctx)
			if err != nil {
				return err
			}
			return outputJSON(*output, data)
		}
		if contactsAction == "update" {
			if *backupDir == "" {
				*backupDir = filepath.Join(stateDir(), "backups")
			}
			data, err := client.UpdateContacts(ctx, patch, *apply, *backupDir)
			if err != nil {
				return err
			}
			return outputJSON(*output, data)
		}
		data, err := client.Profile(ctx)
		if err != nil {
			return err
		}
		return outputJSON(*output, hh.Redact(data))
	}
	if args[0] == "resumes" {
		data, err := client.List(ctx)
		if err != nil {
			return err
		}
		ids, err := hh.ResumeIDs(data)
		if err != nil {
			return err
		}
		summaries := []hh.Object{}
		for _, id := range ids {
			resume, err := client.Get(ctx, id)
			if err != nil {
				return err
			}
			fields := hh.Editable(resume.Fields)
			title := ""
			if values, ok := fields["title"].([]any); ok && len(values) > 0 {
				title, _ = values[0].(string)
			}
			summaries = append(summaries, hh.Object{"id": id.String(), "title": title, "view_url": resume.ViewURL, "edit_url": resume.EditURL})
		}
		data = hh.Object{"resumes": summaries, "total": len(summaries)}

		return outputJSON(*output, hh.Redact(data))
	}
	switch args[1] {
	case "complete":
		if *backupDir == "" {
			*backupDir = filepath.Join(stateDir(), "backups")
		}
		result, err := client.Complete(ctx, id, cloneMetadata, *apply, *backupDir)
		if err != nil {
			return err
		}
		return outputJSON(*output, result)
	case "duplicate":
		if *backupDir == "" {
			*backupDir = filepath.Join(stateDir(), "backups")
		}
		result, err := client.Duplicate(ctx, id, cloneMetadata, *apply, *backupDir)
		if err != nil {
			return err
		}
		return outputJSON(*output, result)
	case "get":
		res, err := client.Get(ctx, id)
		if err != nil {
			return err
		}
		return outputJSON(*output, res)
	case "view":
		view, err := client.View(ctx, id)
		if err != nil {
			return err
		}
		if *htmlOutput != "" {
			if err := privateWrite(*htmlOutput, view.HTML); err != nil {
				return err
			}
		}
		return outputJSON(*output, view)
	case "update":
		return update(ctx, client, id, patch, *apply, *backupDir)
	case "verify":
		result, err := client.Verify(ctx, id, patch)
		if err != nil {
			return err
		}
		return outputJSON(*output, result)
	}
	return fmt.Errorf("unhandled command %q", args[1])
}

func outputJSON(path string, value any) error {
	if path == "" {
		return hh.EncodeJSON(os.Stdout, value)
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := privateWrite(path, append(data, '\n')); err != nil {
		return err
	}
	return hh.EncodeJSON(os.Stdout, hh.Object{"output": path})
}

func privateWrite(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	return errors.Join(err, closeErr)
}

func stateDir() string {
	if path := os.Getenv("XDG_STATE_HOME"); path != "" {
		return filepath.Join(path, "hh")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "hh")
}

func lockAccount() (func(), error) {
	dir := stateDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "account.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another hh network command is running; await its completion: %w", err)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}

func update(ctx context.Context, client *hh.Client, id hh.ResumeID, patch hh.Object, apply bool, backupDir string) error {
	if backupDir == "" {
		backupDir = filepath.Join(stateDir(), "backups")
	}
	plan, err := client.Update(ctx, id, patch, apply, backupDir)
	if err != nil {
		return err
	}
	return hh.EncodeJSON(os.Stdout, plan)
}

func inspectHAR(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var document struct {
		Log struct {
			Entries []struct {
				Request struct {
					Method   string
					URL      string
					PostData struct{ Text string }
				}
				Response struct{ Status int }
			}
		}
	}
	if err := json.NewDecoder(io.LimitReader(f, 128<<20)).Decode(&document); err != nil {
		return fmt.Errorf("decode HAR %q: %w", path, err)
	}
	type endpoint struct {
		Method   string   `json:"method"`
		Path     string   `json:"path"`
		Count    int      `json:"count"`
		Fields   []string `json:"request_fields,omitempty"`
		Statuses []int    `json:"statuses"`
	}
	rows := map[string]*endpoint{}
	for _, e := range document.Log.Entries {
		u, err := url.Parse(e.Request.URL)
		if err != nil || !hh.IsHHHost(u.Hostname()) {
			continue
		}
		if strings.HasSuffix(u.Path, ".js") || strings.HasSuffix(u.Path, ".css") {
			continue
		}
		key := e.Request.Method + " " + u.Path
		r := rows[key]
		if r == nil {
			r = &endpoint{Method: e.Request.Method, Path: u.Path}
			rows[key] = r
		}
		r.Count++
		if !hasInt(r.Statuses, e.Response.Status) {
			r.Statuses = append(r.Statuses, e.Response.Status)
		}
		var body hh.Object
		if json.Unmarshal([]byte(e.Request.PostData.Text), &body) == nil {
			for key := range body {
				if !hasString(r.Fields, key) {
					r.Fields = append(r.Fields, key)
				}
			}
		}
	}
	var keys []string
	for key := range rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var result []*endpoint
	for _, key := range keys {
		sort.Strings(rows[key].Fields)
		sort.Ints(rows[key].Statuses)
		result = append(result, rows[key])
	}
	return hh.EncodeJSON(os.Stdout, hh.Object{"har": path, "endpoints": result})
}
func hasInt(values []int, want int) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
func hasString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
