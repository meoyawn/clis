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
	"strings"

	"github.com/meoyawn/clis/youtube/internal/domain"
	"github.com/meoyawn/clis/youtube/internal/service"
)

const help = `Upload videos to YouTube. Run from this module.

Usage:
  go run . videos upload --video FILE --thumbnail FILE --details youtube.txt
    [--privacy private|unlisted|public] [--account NAME]
  go run . videos upload ... --publish --expect-sha256 PACKAGE_HASH

Previews by default: checks the files, signs in, prints the exact package and
uploads nothing. Review it, then repeat the same command with --publish and its
package_sha256. The hash covers the account, both files, title, description,
tags, privacy and AI use, so any change needs a new preview.

--privacy is private unless given.
--video is an MP4, MOV, WebM, MKV or AVI file up to 256 GiB.
--thumbnail is a PNG or JPEG file up to 50 MiB. It needs a channel with a
verified phone number.
--details is a UTF-8 text file:
  Title: 1 to 100 characters
  Tags: separated by commas, up to 500 characters in all
  AI use: yes or no

  After an empty line, the description: 1 to 5000 characters.
YouTube allows no < or > in any of them. AI use is YouTube's question about
realistic altered or synthetic content. Every video goes up as Howto & Style,
in English and not made for kids.

The same file never goes up twice to one account, from any folder. A record of
each video, by its contents, is in ~/.local/state/NAME/youtube, and is saved
before the first byte is sent. Never delete one unless told to. One upload runs
at a time; a second waits for it.
If anything breaks, run the same command again. It asks YouTube what arrived and
sends only the rest, or sets only the thumbnail. A broken connection, or one on
which nothing moves for two minutes, and a 5xx answer are retried after 1, 2, 4,
8, 16 and 32 seconds, counted anew after progress.

Output:
  already_uploaded   the video was up before this command
  unfinished_upload  an earlier upload stopped midway; --publish goes on with it,
                     or starts over if the details changed
  uploaded           the video on YouTube: privacy is what YouTube set, and
                     channel_id is known only for videos this CLI uploaded
  uploaded.thumbnail_set  this thumbnail is on it; if not, --publish sets it
  uploaded.differs   what isn't as in this package; change it in YouTube Studio

--account NAME (default listenbox) picks the sign-in ~/.secrets/NAME/youtube.env
and its records. The file holds YOUTUBE_CLIENT_ID, YOUTUBE_CLIENT_SECRET and
YOUTUBE_REFRESH_TOKEN. The sign-in may only upload and set thumbnails, on purpose.
It can't tell which channel it belongs to, so --publish has no channel to check:
check account instead. It can't edit, delete or list videos, or add captions: use
YouTube Studio. YouTube takes 100 uploads a day.
`

func run(ctx context.Context, args []string, client *service.Client, out, errOut io.Writer) error {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprint(out, help)
			return err
		}
	}
	if len(args) == 0 || args[0] == "help" {
		_, err := fmt.Fprint(out, help)
		return err
	}
	if len(args) < 2 || args[0] != "videos" || args[1] != "upload" {
		return fmt.Errorf("unknown command %q; run go run . --help", strings.Join(args, " "))
	}
	return upload(ctx, args[2:], client, out, errOut)
}

type preview struct {
	Account         string         `json:"account"`
	Title           string         `json:"title"`
	Description     string         `json:"description"`
	Tags            []string       `json:"tags"`
	Privacy         string         `json:"privacy"`
	AIUse           bool           `json:"ai_use"`
	Video           *service.Media `json:"video"`
	Thumbnail       *service.Media `json:"thumbnail"`
	SHA256          string         `json:"package_sha256"`
	AlreadyUploaded bool           `json:"already_uploaded"`
	Unfinished      bool           `json:"unfinished_upload,omitempty"`
	Uploaded        *uploaded      `json:"uploaded,omitempty"`
}

type receipt struct {
	SHA256          string    `json:"package_sha256"`
	AlreadyUploaded bool      `json:"already_uploaded"`
	Uploaded        *uploaded `json:"uploaded"`
}

type uploaded struct {
	ID           string   `json:"id"`
	URL          string   `json:"url"`
	Title        string   `json:"title"`
	Privacy      string   `json:"privacy"`
	ChannelID    string   `json:"channel_id,omitempty"`
	ThumbnailSet bool     `json:"thumbnail_set"`
	Differs      []string `json:"differs,omitempty"`
}

func upload(ctx context.Context, args []string, client *service.Client, out, errOut io.Writer) (err error) {
	fs := flag.NewFlagSet("videos upload", flag.ContinueOnError)
	fs.SetOutput(errOut)
	videoPath := fs.String("video", "", "video file")
	thumbnailPath := fs.String("thumbnail", "", "PNG or JPEG file")
	detailsPath := fs.String("details", "", "title, tags, AI use and description")
	privacyValue := fs.String("privacy", domain.PrivatePrivacy().String(), "private, unlisted or public")
	accountName := fs.String("account", "listenbox", "sign-in to use")
	publish := fs.Bool("publish", false, "upload the reviewed package")
	expectHash := fs.String("expect-sha256", "", "reviewed package_sha256")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *videoPath == "" || *thumbnailPath == "" || *detailsPath == "" {
		return errors.New("videos upload requires --video, --thumbnail and --details, and no positional arguments")
	}
	if *publish && *expectHash == "" {
		return errors.New("--publish requires the reviewed --expect-sha256")
	}
	privacy, err := domain.NewPrivacyFromValue(*privacyValue)
	if err != nil {
		return err
	}
	account, err := domain.NewAccount(*accountName)
	if err != nil {
		return err
	}
	text, err := os.ReadFile(*detailsPath)
	if err != nil {
		return fmt.Errorf("--details: %w", err)
	}
	details, err := domain.NewDetails(string(text))
	if err != nil {
		return fmt.Errorf("--details %q: %w", *detailsPath, err)
	}
	resource := domain.NewResource(details, privacy)
	thumbnail, err := service.OpenThumbnail(*thumbnailPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, thumbnail.Close()) }()
	video, err := service.OpenVideo(*videoPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, video.Close()) }()

	hash, err := packageHash(account, video, thumbnail, resource)
	if err != nil {
		return err
	}
	if *publish && *expectHash != hash {
		return errors.New("the package changed, so nothing was sent; preview again before publishing")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if err := client.SignIn(ctx, home, account); err != nil {
		return err
	}
	records := service.NewRecords(home, account)
	if *publish {
		return publishPackage(ctx, client, records, video, thumbnail, resource, hash, out, errOut)
	}
	record, err := records.Load(video)
	if err != nil {
		return err
	}
	result := preview{
		Account:     account.String(),
		Title:       resource.Snippet.Title,
		Description: resource.Snippet.Description,
		Tags:        resource.Snippet.Tags,
		Privacy:     resource.Status.PrivacyStatus,
		AIUse:       resource.Status.ContainsSyntheticMedia,
		Video:       video,
		Thumbnail:   thumbnail,
		SHA256:      hash,
	}
	if record != nil {
		result.AlreadyUploaded, result.Unfinished = record.ID != "", record.ID == ""
		result.Uploaded = uploadedVideo(record, resource, thumbnail)
	}
	return writeJSON(out, result)
}

func packageHash(account domain.Account, video, thumbnail *service.Media, resource domain.Resource) (string, error) {
	reviewed, err := json.Marshal([]any{account.String(), video.SHA256, thumbnail.SHA256, resource})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(reviewed)), nil
}

func publishPackage(ctx context.Context, client *service.Client, records service.Records, video, thumbnail *service.Media, resource domain.Resource, hash string, out, errOut io.Writer) (err error) {
	unlock, err := records.Lock(ctx, errOut)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	record, already, uploadErr := client.Upload(ctx, records, video, resource)
	if record == nil {
		return uploadErr
	}
	if uploadErr == nil {
		if err := client.SetThumbnail(ctx, records, video, thumbnail, record); err != nil {
			uploadErr = fmt.Errorf("the video is up, but its thumbnail isn't; run the same command again to retry only that: %w", err)
		}
	}
	result := uploadedVideo(record, resource, thumbnail)
	if len(result.Differs) != 0 {
		uploadErr = errors.Join(uploadErr, fmt.Errorf("the video is up, but this sign-in can't change its %s; do it in YouTube Studio", strings.Join(result.Differs, ", ")))
	}
	return errors.Join(writeJSON(out, receipt{SHA256: hash, AlreadyUploaded: already, Uploaded: result}), uploadErr)
}

func uploadedVideo(record *service.Record, resource domain.Resource, thumbnail *service.Media) *uploaded {
	if record.ID == "" {
		return nil
	}
	actual := record.Resource
	actual.Status.PrivacyStatus = record.Privacy
	return &uploaded{
		ID:           record.ID,
		URL:          "https://youtu.be/" + record.ID,
		Title:        record.Resource.Snippet.Title,
		Privacy:      record.Privacy,
		ChannelID:    record.ChannelID,
		ThumbnailSet: record.Thumbnail == thumbnail.SHA256,
		Differs:      resource.Differences(actual),
	}
}

func writeJSON(out io.Writer, value any) error {
	e := json.NewEncoder(out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(value)
}
