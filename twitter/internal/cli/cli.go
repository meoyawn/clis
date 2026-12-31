package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meoyawn/clis/twitter/internal/domain"
	"github.com/meoyawn/clis/twitter/internal/service"
)

const help = `Use your existing Ardia X session through SweetCookie. Run from this module.

Usage:
  go run . auth import [--profile 'Default']
  go run . auth status
  go run . me
  go run . api status
  go run . people follow [--send --expect-account HANDLE --expect-id ID] HANDLE
  go run . messages check HANDLE
  go run . messages read HANDLE
  go run . messages send --text-file FILE HANDLE
  go run . messages send --text-file FILE --send --expect-account HANDLE --expect-sha256 HASH HANDLE
  go run . posts list
  go run . posts read [--save-response NEW.json] ID|https://x.com/HANDLE/status/ID
  go run . posts replies [--save-response NEW.json] ID|https://x.com/HANDLE/status/ID
  go run . posts create --text-file FILE [--image FILE | --video FILE] [--reply-to ID|URL]
  go run . posts create --text-file FILE [--image FILE | --video FILE] [--reply-to ID|URL] 
    --publish --expect-author HANDLE --expect-sha256 PACKAGE_HASH
  go run . posts delete [--apply --expect-author HANDLE --expect-sha256 HASH] ID|URL

Create previews by default, including the exact author, text, image hash and
reply target. It never uploads in preview. ready_to_publish means that no saved
attempt blocks this package and that X's current create operation and request
signer were found; not_ready_reason says what is missing. Review that package before using
--publish with its package_sha256. Replies are supported only to your own posts.
people follow previews the account, recipient and current relationship. --send
follows only the expected account ID, saves a private receipt and verifies the
profile afterward. Existing follows or pending requests are no-ops. No retries.
messages check reads the exact recipient's X Chat permissions and reason.
can_message combines DM permission, recipient blocks and the Premium check.
can_dm_on_xchat separately reports encrypted Chat support, not DM access.
Null permission fields mean unavailable, never false. This does not send messages,
open conversations, fetch message history, or create encryption keys/tokens.
The check reports server permission, not guaranteed future delivery or reading.
messages send previews plain-text DMs by default, reading one conversation page
without read receipts. --send requires the preview's account and package hash.
messages read returns one page; encrypted messages have no decoded text.
Encrypted recipients/conversations are unsupported; no keys are created.
A private attempt blocks duplicates/uncertain retries. Sends are verified by
their exact server receipt and a conversation readback; no automatic retries.
One static PNG/JPEG/WebP image up to 5 MiB, or MP4 video up to 512 MiB.
Videos upload in chunks and wait for server processing before publishing.
No polls or long posts.
Delete previews by default. --apply deletes only the exact reviewed own post,
saves its receipt, and verifies the returned ID or a deletion acknowledgement
followed by an independent read confirming absence. No retries.
Text is never truncated. A conservative 280-character upper bound may overcount
URLs and compound emoji. A saved attempt blocks duplicate/uncertain sends.
A failure before the first upload or create request says that nothing was sent
and saves no attempt, so the same package can be published again.

auth import/status are local-only. --profile names an Ardia profile directory
or absolute path; Ardia import is macOS-only. Other commands verify the selected
account against X's bootstrap. Reads decode streamed page JSON; classic API
responses remain supported. Publishing discovers current public modules and query IDs.
Reads export no private contact fields. Post output includes direct public photo
URLs in image_urls.
posts read includes parents oldest first and visible direct replies from one
conversation request. parents_complete and missing_parent_id report gaps;
reply history is not exhausted.
posts list is one page of up to 20 own original posts, with
available views and engagement counters; no pagination or attribution claims.
HTTP 429, auth errors and API restrictions stop without retries. Reads may follow
one canonical redirect on x.com only when it preserves the exact post ID.
TWITTER_CONFIG_DIR overrides the OS user configuration directory/twitter.
`

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprint(out, help)
			return err
		}
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		_, err := fmt.Fprint(out, help)
		return err
	}
	dir := os.Getenv("TWITTER_CONFIG_DIR")
	if dir == "" {
		root, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(root, "twitter")
	}
	if args[0] == "auth" {
		return auth(ctx, args[1:], dir, out, errOut)
	}
	if args[0] == "people" && len(args) > 1 && args[1] == "follow" {
		return followCommand(ctx, args[2:], dir, out, errOut)
	}
	if args[0] == "messages" && len(args) > 1 && args[1] == "check" {
		return checkMessaging(ctx, args[2:], dir, out)
	}
	if args[0] == "messages" && len(args) > 1 && args[1] == "send" {
		return chatCommand(ctx, args[2:], dir, out, errOut)
	}
	if args[0] == "messages" && len(args) > 1 && args[1] == "read" {
		return readChat(ctx, args[2:], dir, out)
	}
	if args[0] == "posts" && len(args) > 1 && args[1] == "create" {
		return create(ctx, args[2:], dir, out, errOut)
	}
	if args[0] == "posts" && len(args) > 1 && args[1] == "delete" {
		return deleteCommand(ctx, args[2:], dir, out, errOut)
	}
	apiStatus := len(args) == 2 && args[0] == "api" && args[1] == "status"
	if !apiStatus && (args[0] != "me" || len(args) != 1) && (args[0] != "posts" || len(args) < 2 || (args[1] != "read" && args[1] != "list" && args[1] != "replies")) {
		return fmt.Errorf("unknown command %q; run go run . --help", strings.Join(args, " "))
	}
	var ref domain.PostRef
	var capturePath string
	if args[0] == "posts" {
		if args[1] == "read" || args[1] == "replies" {
			fs := flag.NewFlagSet("posts "+args[1], flag.ContinueOnError)
			fs.SetOutput(errOut)
			fs.StringVar(&capturePath, "save-response", "", "save raw private JSON to a new 0600 file")
			if err := fs.Parse(args[2:]); err != nil {
				return err
			}
			if fs.NArg() != 1 {
				return fmt.Errorf("posts %s requires one ID or URL", args[1])
			}
			var err error
			ref, err = domain.NewPostRef(fs.Arg(0))
			if err != nil {
				return err
			}
		} else if len(args) != 2 {
			return fmt.Errorf("posts list takes no arguments")
		}
	}
	c, err := loadClient(dir)
	if err != nil {
		return err
	}
	owner, err := c.Bootstrap(ctx)
	if err != nil {
		return err
	}
	if args[0] == "me" {
		return writeJSON(out, map[string]any{"profile": owner, "fetched_at": time.Now().UTC()})
	}
	if apiStatus {
		if err := c.PrepareWriteMetadata(ctx); err != nil {
			return err
		}
		return writeJSON(out, map[string]any{"owner": owner, "operations": c.Operations(), "fetched_at": time.Now().UTC()})
	}
	if capturePath != "" {
		f, err := os.OpenFile(capturePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return fmt.Errorf("create private response capture: %w", err)
		}
		defer f.Close()
		c.CapturePostResponses(f)
	}
	if args[1] == "read" {
		conversation, err := c.ReadConversation(ctx, ref)
		if err != nil {
			return err
		}
		return writeJSON(out, struct {
			domain.Conversation
			FetchedAt time.Time `json:"fetched_at"`
		}{
			Conversation: conversation,
			FetchedAt:    time.Now().UTC(),
		})
	}
	if args[1] == "replies" {
		posts, err := c.OwnReplies(ctx, ref)
		if err != nil {
			return err
		}
		return writeJSON(out, map[string]any{"owner": owner, "parent_id": ref.ID(), "replies": posts, "fetched_at": time.Now().UTC()})
	}
	posts, err := c.OwnPosts(ctx)
	if err != nil {
		return err
	}
	return writeJSON(out, map[string]any{"owner": owner, "posts": posts, "fetched_at": time.Now().UTC()})
}

func loadClient(dir string) (*service.Client, error) {
	s, err := service.LoadSession(dir)
	if err != nil {
		return nil, err
	}
	return service.NewClient(service.HTTPClient(), s), nil
}

func auth(ctx context.Context, args []string, dir string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("auth requires import or status")
	}
	if args[0] == "import" {
		fs := flag.NewFlagSet("auth import", flag.ContinueOnError)
		fs.SetOutput(errOut)
		profile := fs.String("profile", "Default", "Ardia profile directory name or absolute path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("auth import takes flags only")
		}
		s, err := service.ImportSession(ctx, *profile)
		if err != nil {
			return err
		}
		if err := service.SaveSession(dir, s); err != nil {
			return err
		}
		return writeJSON(out, map[string]any{"profile": s.Profile, "imported_at": s.ImportedAt, "expires_at": s.ExpiresAt})
	}
	if args[0] != "status" || len(args) != 1 {
		return fmt.Errorf("unsupported auth command %q; use import or status", args[0])
	}
	s, err := service.LoadSession(dir)
	return writeJSON(out, map[string]any{"usable": err == nil, "profile": s.Profile, "imported_at": s.ImportedAt, "expires_at": s.ExpiresAt, "reason": errorText(err)})
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

type packagePreview struct {
	Author           domain.Profile `json:"author"`
	Text             string         `json:"text"`
	Image            *service.Image `json:"image"`
	Video            *service.Video `json:"video,omitempty"`
	ReplyTo          *domain.Post   `json:"reply_to"`
	LengthUpperBound int            `json:"length_upper_bound"`
	SHA256           string         `json:"package_sha256"`
	Published        bool           `json:"published"`
	Verified         bool           `json:"verified"`
	AlreadyPresent   bool           `json:"already_present"`
	Post             *domain.Post   `json:"post,omitempty"`
	AttemptPath      string         `json:"attempt_path,omitempty"`
}

func create(ctx context.Context, args []string, dir string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("posts create", flag.ContinueOnError)
	fs.SetOutput(errOut)
	file := fs.String("text-file", "", "UTF-8 plain text file")
	imagePath := fs.String("image", "", "one PNG, JPEG or WebP")
	videoPath := fs.String("video", "", "one MP4 video, at most 512 MiB")
	reply := fs.String("reply-to", "", "own post ID or URL")
	publish := fs.Bool("publish", false, "publish the reviewed package")
	expectAuthor := fs.String("expect-author", "", "reviewed author handle")
	expectHash := fs.String("expect-sha256", "", "reviewed package_sha256")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *file == "" {
		return fmt.Errorf("posts create requires --text-file FILE and no positional arguments")
	}
	text, err := os.ReadFile(*file)
	if err != nil {
		return fmt.Errorf("read --text-file %q: %w", *file, err)
	}
	draft, err := domain.NewDraft(string(text))
	if err != nil {
		return err
	}
	image, err := service.LoadImage(*imagePath)
	if err != nil {
		return err
	}
	if *imagePath != "" && *videoPath != "" {
		return fmt.Errorf("--image and --video are mutually exclusive")
	}
	video, err := service.LoadVideo(*videoPath)
	if err != nil {
		return err
	}
	var ref domain.PostRef
	if *reply != "" {
		ref, err = domain.NewPostRef(*reply)
		if err != nil {
			return err
		}
	}
	if *publish && (*expectAuthor == "" || *expectHash == "") {
		return fmt.Errorf("--publish requires the reviewed --expect-author and --expect-sha256")
	}
	stopped := func(err error) error {
		if *publish {
			return notSent(err)
		}
		return err
	}
	c, err := loadClient(dir)
	if err != nil {
		return stopped(err)
	}
	if _, err := c.Bootstrap(ctx); err != nil {
		return stopped(err)
	}
	var parent *domain.Post
	if *reply != "" {
		p, err := c.ReadPost(ctx, ref)
		if err != nil {
			return stopped(err)
		}
		if p.Author.ID != c.Owner().ID {
			return fmt.Errorf("--reply-to %q belongs to another account; this CLI supports own-post replies only", *reply)
		}
		parent = &p
	}
	result := preview(c.Owner(), draft, image, video, parent)
	if !*publish {
		return writeJSON(out, checkReadiness(ctx, c, dir, result))
	}
	if !strings.EqualFold(strings.TrimPrefix(*expectAuthor, "@"), result.Author.Handle) || *expectHash != result.SHA256 {
		return fmt.Errorf("author or package changed; preview again before publishing")
	}
	return publishPackage(ctx, c, draft, image, video, parent, dir, result, out)
}

func preview(owner domain.Profile, draft domain.Draft, image *service.Image, video *service.Video, parent *domain.Post) packagePreview {
	imageHash, replyID := "", ""
	if image != nil {
		imageHash = image.SHA256
	}
	if video != nil {
		imageHash = "video:" + video.SHA256
	}
	if parent != nil {
		replyID = parent.ID
	}
	reviewed, _ := json.Marshal([]string{owner.ID, owner.Handle, draft.Text(), imageHash, replyID})
	return packagePreview{Author: owner, Text: draft.Text(), Image: image, Video: video, ReplyTo: parent, LengthUpperBound: draft.LengthUpperBound(), SHA256: fmt.Sprintf("%x", sha256.Sum256(reviewed))}
}

type readyPreview struct {
	packagePreview
	Ready  bool   `json:"ready_to_publish"`
	Reason string `json:"not_ready_reason,omitempty"`
}

// checkReadiness runs the checks that publishing makes before its first upload
// or create request. It only reads.
func checkReadiness(ctx context.Context, c *service.Client, dir string, result packagePreview) readyPreview {
	previous, err := savedAttempt(attemptPath(dir, result), result)
	if err == nil && previous != nil {
		err = fmt.Errorf("already published at %s", previous.Post.URL)
	}
	if err == nil {
		err = c.PrepareWriteMetadata(ctx)
	}
	return readyPreview{packagePreview: result, Ready: err == nil, Reason: errorText(err)}
}

func attemptPath(dir string, result packagePreview) string {
	return filepath.Join(dir, "posts", result.SHA256+".json")
}

func receiptPath(attempt string) string { return attempt + ".receipt.json" }

// savedAttempt returns the verified publication of the same package, nil when
// there is no record, or an error when a record blocks another attempt.
func savedAttempt(path string, result packagePreview) (*packagePreview, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(receiptPath(path)); !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("an earlier attempt left receipt %q without its record; inspect it and your profile before retrying; no POST made", receiptPath(path))
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var previous packagePreview
	if err := json.Unmarshal(data, &previous); err != nil {
		return nil, fmt.Errorf("existing attempt record is invalid; inspect %q before retrying", path)
	}
	if previous.SHA256 == result.SHA256 && previous.Author.ID == result.Author.ID && previous.Text == result.Text && previous.Published && previous.Verified && previous.Post != nil {
		return &previous, nil
	}
	return nil, fmt.Errorf("an earlier attempt is unconfirmed; inspect your profile and private record %q before retrying; no POST made", path)
}

// notSent marks failures before the first upload or create request.
func notSent(err error) error {
	return fmt.Errorf("nothing was sent to X and no attempt was saved: %w", err)
}

func publishPackage(ctx context.Context, c *service.Client, draft domain.Draft, image *service.Image, video *service.Video, parent *domain.Post, dir string, result packagePreview, out io.Writer) error {
	path := attemptPath(dir, result)
	previous, err := savedAttempt(path, result)
	if err != nil {
		return err
	}
	if previous != nil {
		previous.AlreadyPresent = true
		return writeJSON(out, previous)
	}
	if err := c.PrepareWriteMetadata(ctx); err != nil {
		return notSent(err)
	}
	history := filepath.Dir(path)
	if err := os.MkdirAll(history, 0700); err != nil {
		return notSent(err)
	}
	result.AttemptPath = path
	// Exclusive creation also stops a concurrent run of the same package.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create private attempt record; no POST made: %w", err)
	}
	writeErr := writeJSON(f, result)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return notSent(errors.Join(err, os.Remove(path)))
	}
	replyID := ""
	if parent != nil {
		replyID = parent.ID
	}
	receipt, err := os.OpenFile(receiptPath(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return notSent(errors.Join(fmt.Errorf("create private receipt file before publication: %w", err), os.Remove(path)))
	}
	defer receipt.Close()
	post, err := c.CreatePost(ctx, draft, image, video, replyID, receipt)
	if err != nil {
		return fmt.Errorf("publication unconfirmed; do not retry automatically; attempt %q: %w", path, err)
	}
	result.Published = true
	result.Verified = true
	result.Post = &post
	tmp, err := os.CreateTemp(history, ".confirmed-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := writeJSON(tmp, result); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return writeJSON(out, result)
}

func writeJSON(out io.Writer, value any) error {
	e := json.NewEncoder(out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(value)
}
