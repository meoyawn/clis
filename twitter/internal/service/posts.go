package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/meoyawn/clis/twitter/internal/domain"
)

type urlEntity struct {
	URL      string `json:"url"`
	Expanded string `json:"expanded_url"`
}

type mediaEntity struct {
	ID       string `json:"id_str"`
	URL      string `json:"url"`
	Type     string `json:"type"`
	ImageURL string `json:"media_url_https"`
	Indices  []int  `json:"indices"`
}

type tweetRecord struct {
	Type string `json:"__typename"`
	ID   string `json:"rest_id"`
	Core struct {
		User struct {
			Result userRecord `json:"result"`
		} `json:"user_results"`
	} `json:"core"`
	Legacy struct {
		ID        string `json:"id_str"`
		AuthorID  string `json:"user_id_str"`
		Text      string `json:"full_text"`
		CreatedAt string `json:"created_at"`
		ReplyTo   string `json:"in_reply_to_status_id_str"`
		Likes     int64  `json:"favorite_count"`
		Replies   int64  `json:"reply_count"`
		Reposts   int64  `json:"retweet_count"`
		Quotes    int64  `json:"quote_count"`
		Bookmarks int64  `json:"bookmark_count"`
		Entities  struct {
			URLs []urlEntity `json:"urls"`
		} `json:"entities"`
		Extended struct {
			Media []mediaEntity `json:"media"`
		} `json:"extended_entities"`
	} `json:"legacy"`
	Views struct {
		Count string `json:"count"`
	} `json:"views"`
	// Long posts keep their complete text and its URL entities in the note;
	// details/legacy full_text is then a truncated preview.
	Note struct {
		Results struct {
			Result struct {
				Text      string `json:"text"`
				EntitySet struct {
					URLs []urlEntity `json:"urls"`
				} `json:"entity_set"`
			} `json:"result"`
		} `json:"note_tweet_results"`
	} `json:"note_tweet"`
}

func (t *tweetRecord) UnmarshalJSON(data []byte) error {
	type record tweetRecord
	var wire struct {
		*record
		Details *struct {
			Text      string `json:"full_text"`
			CreatedAt int64  `json:"created_at_ms"`
		} `json:"details"`
		Counts struct {
			Likes     int64 `json:"favorite_count"`
			Replies   int64 `json:"reply_count"`
			Reposts   int64 `json:"retweet_count"`
			Quotes    int64 `json:"quote_count"`
			Bookmarks int64 `json:"bookmark_count"`
		} `json:"counts"`
		URLs  []urlEntity   `json:"url_entities"`
		Media []mediaEntity `json:"media_entities2"`
		Reply struct {
			ID string `json:"rest_id"`
		} `json:"reply_to_results"`
	}
	wire.record = (*record)(t)
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Details == nil {
		return nil
	}
	// The redesigned schema keeps identity in rest_id/core and moves content,
	// timestamps, counters, and entities out of legacy.
	if t.Legacy.ID == "" {
		t.Legacy.ID = t.ID
	}
	if t.Legacy.AuthorID == "" {
		t.Legacy.AuthorID = t.Core.User.Result.ID
	}
	t.Legacy.Text = wire.Details.Text
	if wire.Reply.ID != "" {
		if t.Legacy.ReplyTo != "" && t.Legacy.ReplyTo != wire.Reply.ID {
			return fmt.Errorf("post %q contains conflicting reply parents", t.ID)
		}
		t.Legacy.ReplyTo = wire.Reply.ID
	}
	t.Legacy.CreatedAt = time.UnixMilli(wire.Details.CreatedAt).UTC().Format("Mon Jan 02 15:04:05 -0700 2006")
	t.Legacy.Likes = wire.Counts.Likes
	t.Legacy.Replies = wire.Counts.Replies
	t.Legacy.Reposts = wire.Counts.Reposts
	t.Legacy.Quotes = wire.Counts.Quotes
	t.Legacy.Bookmarks = wire.Counts.Bookmarks
	t.Legacy.Entities.URLs = wire.URLs
	t.Legacy.Extended.Media = wire.Media
	text := utf16.Encode([]rune(wire.Details.Text))
	for i, media := range t.Legacy.Extended.Media {
		if media.URL == "" && len(media.Indices) == 2 && media.Indices[0] >= 0 && media.Indices[0] < media.Indices[1] && media.Indices[1] <= len(text) {
			t.Legacy.Extended.Media[i].URL = string(utf16.Decode(text[media.Indices[0]:media.Indices[1]]))
		}
	}
	return nil
}

func (t tweetRecord) post() (domain.Post, error) {
	owner, err := t.Core.User.Result.profile()
	if err != nil {
		return domain.Post{}, err
	}
	if t.Type != "Tweet" || t.ID == "" || t.ID != t.Legacy.ID || owner.ID != t.Legacy.AuthorID {
		return domain.Post{}, fmt.Errorf("post response contains inconsistent activity or author identity")
	}
	text, urls := t.Legacy.Text, t.Legacy.Entities.URLs
	if note := t.Note.Results.Result; note.Text != "" {
		text, urls = note.Text, append(note.EntitySet.URLs[:len(note.EntitySet.URLs):len(note.EntitySet.URLs)], urls...)
	}
	for _, entity := range urls {
		if entity.URL != "" && entity.Expanded != "" {
			text = strings.ReplaceAll(text, entity.URL, entity.Expanded)
		}
	}
	media := make([]string, 0, len(t.Legacy.Extended.Media))
	images := make([]string, 0, len(t.Legacy.Extended.Media))
	for _, m := range t.Legacy.Extended.Media {
		media = append(media, m.ID)
		if m.Type == "photo" && m.ImageURL != "" {
			images = append(images, m.ImageURL)
		}
		// The server appends a media t.co token outside the author's text.
		if m.URL != "" {
			text = strings.TrimSuffix(strings.TrimRight(text, " \n"), " "+m.URL)
		}
	}
	var views *int64
	if n, err := strconv.ParseInt(t.Views.Count, 10, 64); err == nil && n >= 0 {
		views = &n
	}
	return domain.Post{ID: t.ID, URL: Origin + "/" + owner.Handle + "/status/" + t.ID, Author: owner, Text: html.UnescapeString(text), CreatedAt: t.Legacy.CreatedAt, ReplyTo: t.Legacy.ReplyTo, MediaIDs: media, ImageURLs: images, Views: views, Likes: t.Legacy.Likes, Replies: t.Legacy.Replies, Reposts: t.Legacy.Reposts, Quotes: t.Legacy.Quotes, Bookmarks: t.Legacy.Bookmarks}, nil
}

// Stop at each top-level Tweet. A quoted tweet is evidence inside a post, not
// another timeline entry or a substitute for the requested focal post.
func tweetRecords(data []byte) ([]tweetRecord, error) {
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("decode post response: %w", err)
	}
	var records []tweetRecord
	var walk func(any) error
	walk = func(value any) error {
		switch value := value.(type) {
		case map[string]any:
			if value["__typename"] == "Tweet" {
				raw, err := json.Marshal(value)
				if err != nil {
					return err
				}
				var t tweetRecord
				if err := json.Unmarshal(raw, &t); err != nil {
					return err
				}
				records = append(records, t)
				return nil
			}
			for _, v := range value {
				if err := walk(v); err != nil {
					return err
				}
			}
		case []any:
			for _, v := range value {
				if err := walk(v); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := walk(root)
	return records, err
}

func (c *Client) threadRecords(ctx context.Context, ref domain.PostRef) ([]tweetRecord, error) {
	var data []byte
	var err error
	if c.redesigned {
		data, err = c.redesignedThread(ctx, ref)
	} else {
		data, err = c.query(ctx, domain.ReadOperation(), map[string]any{"focalTweetId": ref.ID(), "referrer": "me", "with_rux_injections": false, "rankingMode": "Relevance", "includePromotedContent": true, "withCommunity": true, "withQuickPromoteEligibilityTweetFields": true, "withBirdwatchNotes": true, "withVoice": true}, map[string]bool{"withPayments": false, "withDmBlocks": false, "withArticleRichContentState": true, "withArticlePlainText": false, "withArticleSummaryText": true, "withArticleVoiceOver": true, "withGrokAnalyze": false, "withDisallowedReplyControls": false})
	}
	if err != nil {
		return nil, err
	}
	if c.threadCapture != nil {
		if _, err := c.threadCapture.Write(data); err != nil {
			return nil, fmt.Errorf("save post response: %w", err)
		}
	}
	return tweetRecords(data)
}

func (c *Client) ReadPost(ctx context.Context, ref domain.PostRef) (domain.Post, error) {
	records, err := c.threadRecords(ctx, ref)
	if err != nil {
		return domain.Post{}, err
	}
	return postFromRecords(records, ref)
}

func postFromRecords(records []tweetRecord, ref domain.PostRef) (domain.Post, error) {
	var found *domain.Post
	for _, t := range records {
		if t.ID == ref.ID() {
			p, err := t.post()
			if err != nil {
				return domain.Post{}, err
			}
			if found != nil {
				return domain.Post{}, fmt.Errorf("ambiguous focal post %q", ref.ID())
			}
			found = &p
		}
	}
	if found == nil {
		return domain.Post{}, fmt.Errorf("requested post %q is unavailable in the response", ref.ID())
	}
	return *found, nil
}

func (c *Client) OwnReplies(ctx context.Context, ref domain.PostRef) ([]domain.Post, error) {
	records, err := c.threadRecords(ctx, ref)
	if err != nil {
		return nil, err
	}
	parentVerified := false
	for _, t := range records {
		if t.ID == ref.ID() {
			p, err := t.post()
			if err != nil {
				return nil, err
			}
			if p.Author.ID != c.owner.ID {
				return nil, fmt.Errorf("post %q does not belong to the signed-in account", ref.ID())
			}
			parentVerified = true
		}
	}
	if !parentVerified {
		return nil, fmt.Errorf("conversation does not confirm parent %q", ref.ID())
	}
	posts := []domain.Post{}
	seen := map[string]bool{}
	{
		var data []byte
		var err error
		if c.redesigned {
			data, err = c.redesignedTimeline(ctx, "/"+c.owner.Handle+"/with_replies")
		} else {
			data, err = c.query(ctx, domain.RepliesOperation(), map[string]any{"userId": c.owner.ID, "count": 20, "includePromotedContent": true, "withCommunity": true, "withVoice": true}, map[string]bool{"withPayments": false, "withArticlePlainText": false})
		}
		if err != nil {
			return nil, err
		}
		more, err := tweetRecords(data)
		if err != nil {
			return nil, err
		}
		records = append(records, more...)
	}
	for _, t := range records {
		if t.Legacy.ReplyTo != ref.ID() || t.Legacy.AuthorID != c.owner.ID || seen[t.ID] {
			continue
		}
		p, err := t.post()
		if err != nil {
			return nil, err
		}
		seen[p.ID] = true
		posts = append(posts, p)
	}
	return posts, nil
}

func (c *Client) OwnPosts(ctx context.Context) ([]domain.Post, error) {
	var data []byte
	var err error
	if c.redesigned {
		data, err = c.redesignedTimeline(ctx, "/"+c.owner.Handle)
	} else {
		data, err = c.query(ctx, domain.TimelineOperation(), map[string]any{"userId": c.owner.ID, "count": 20, "includePromotedContent": true, "withQuickPromoteEligibilityTweetFields": true, "withVoice": true}, map[string]bool{"withPayments": false, "withArticlePlainText": false})
	}
	if err != nil {
		return nil, err
	}
	records, err := tweetRecords(data)
	if err != nil {
		return nil, err
	}
	posts := make([]domain.Post, 0, len(records))
	seen := map[string]bool{}
	for _, t := range records {
		if t.Legacy.AuthorID != c.owner.ID || t.Legacy.ReplyTo != "" || seen[t.ID] {
			continue
		}
		p, err := t.post()
		if err != nil {
			return nil, err
		}
		seen[t.ID] = true
		posts = append(posts, p)
		if len(posts) == 20 {
			break
		}
	}
	if len(posts) == 0 {
		return nil, fmt.Errorf("own-post timeline has no verified posts; empty state has not been established")
	}
	return posts, nil
}

type Image struct {
	Path   string `json:"path"`
	MIME   string `json:"mime_type"`
	Size   int    `json:"bytes"`
	SHA256 string `json:"sha256"`
	data   []byte
}

func LoadImage(path string) (*Image, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open image %q: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 5<<20 {
		return nil, fmt.Errorf("image %q must be a regular file of 1–5242880 bytes", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, (5<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 5<<20 {
		return nil, fmt.Errorf("image %q exceeds 5 MiB", path)
	}
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
		return nil, fmt.Errorf("image %q has unsupported type %q; use PNG, JPEG or WebP", path, mime)
	}
	return &Image{Path: path, MIME: mime, Size: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), data: data}, nil
}

func (c *Client) uploadImage(ctx context.Context, image *Image) (string, error) {
	base := "https://upload.x.com/i/media/upload.json"
	q := url.Values{"command": {"INIT"}, "total_bytes": {strconv.Itoa(image.Size)}, "media_type": {image.MIME}, "media_category": {"tweet_image"}}
	data, err := c.request(ctx, http.MethodPost, base+"?"+q.Encode(), "", nil)
	if err != nil {
		return "", err
	}
	var init struct {
		ID string `json:"media_id_string"`
	}
	if err := json.Unmarshal(data, &init); err != nil || init.ID == "" {
		return "", fmt.Errorf("image INIT returned no media_id_string")
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("media", "blob")
	if err != nil {
		return "", err
	}
	if _, err := part.Write(image.data); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	q = url.Values{"command": {"APPEND"}, "media_id": {init.ID}, "segment_index": {"0"}}
	if _, err := c.request(ctx, http.MethodPost, base+"?"+q.Encode(), w.FormDataContentType(), body.Bytes()); err != nil {
		return "", err
	}
	q = url.Values{"command": {"FINALIZE"}, "media_id": {init.ID}, "original_md5": {fmt.Sprintf("%x", md5.Sum(image.data))}}
	data, err = c.request(ctx, http.MethodPost, base+"?"+q.Encode(), "", nil)
	if err != nil {
		return "", err
	}
	var final struct {
		ID         string          `json:"media_id_string"`
		Processing json.RawMessage `json:"processing_info"`
		Image      struct {
			Width  int `json:"w"`
			Height int `json:"h"`
		} `json:"image"`
	}
	if err := json.Unmarshal(data, &final); err != nil || final.ID != init.ID || final.Image.Width < 1 || final.Image.Height < 1 {
		return "", fmt.Errorf("image FINALIZE did not confirm the uploaded media")
	}
	if len(final.Processing) > 0 && string(final.Processing) != "null" {
		return "", fmt.Errorf("image is still processing; this CLI does not poll or publish incomplete media")
	}
	return init.ID, nil
}

// CreatePost is called only after the CLI has recorded the reviewed package.
// The result is accepted only after an independent read of the exact post.
func (c *Client) CreatePost(ctx context.Context, draft domain.Draft, image *Image, video *Video, replyTo string, receiptWriter io.Writer) (domain.Post, error) {
	if c.owner.ID == "" {
		return domain.Post{}, fmt.Errorf("publication requires a verified signed-in account")
	}
	if err := c.PrepareWriteMetadata(ctx); err != nil {
		return domain.Post{}, err
	}
	if c.operations[domain.CreateOperation().String()] == "" {
		return domain.Post{}, fmt.Errorf("publication requires a discovered create operation")
	}
	media := []map[string]any{}
	var mediaID string
	if image != nil {
		id, err := c.uploadImage(ctx, image)
		if err != nil {
			return domain.Post{}, err
		}
		mediaID = id
		media = append(media, map[string]any{"media_id": id, "tagged_users": []string{}})
	}
	if video != nil {
		id, err := c.uploadVideo(ctx, video)
		if err != nil {
			return domain.Post{}, err
		}
		mediaID = id
		media = append(media, map[string]any{"media_id": id, "tagged_users": []string{}})
	}
	variables := map[string]any{"tweet_text": draft.Text(), "media": map[string]any{"media_entities": media, "possibly_sensitive": false}, "semantic_annotation_ids": []string{}, "disallowed_reply_options": nil, "semantic_annotation_options": map[string]any{"composition_signal_1": true, "source": "Profile"}}
	if replyTo != "" {
		variables["reply"] = map[string]any{"in_reply_to_tweet_id": replyTo, "exclude_reply_user_ids": []string{}}
		variables["semantic_annotation_options"] = map[string]any{"composition_signal_1": true, "source": "UniversalLink"}
	}
	id := c.operations["CreateTweet"]
	payload := map[string]any{"variables": variables, "features": writeFeatures(), "queryId": id}
	target := Origin + "/i/api/graphql/" + id + "/CreateTweet"
	if c.redesigned {
		delete(variables, "disallowed_reply_options")
		delete(variables, "semantic_annotation_options")
		for name, value := range c.relayVariables {
			variables[name] = value
		}
		delete(payload, "features")
		target = "https://api.x.com/graphql/" + id + "/CreateTweet"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return domain.Post{}, err
	}
	referer := Origin + "/" + c.owner.Handle
	if replyTo != "" {
		referer += "/status/" + replyTo
	}
	data, err := c.request(ctx, http.MethodPost, target, "application/json", body, http.Header{"Referer": {referer}})
	if receiptWriter != nil {
		if _, err := receiptWriter.Write(data); err != nil {
			return domain.Post{}, fmt.Errorf("save create receipt after transmission: %w", err)
		}
	}
	if err != nil {
		return domain.Post{}, err
	}
	if err := graphQLError(data); err != nil {
		return domain.Post{}, err
	}
	var receipt struct {
		Data struct {
			Create struct {
				Results struct {
					Result tweetRecord `json:"result"`
				} `json:"tweet_results"`
			} `json:"create_tweet"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &receipt); err != nil {
		return domain.Post{}, fmt.Errorf("decode create receipt: %w", err)
	}
	created := receipt.Data.Create.Results.Result
	if created.ID == "" && created.Legacy.ID == "" {
		return domain.Post{}, fmt.Errorf("the X API returned an empty create result without a post ID; publication is unconfirmed; inspect the private receipt and own replies before any retry")
	}
	if (created.Core.User.Result.ID != "" && created.Core.User.Result.ID != c.owner.ID) || (created.Legacy.AuthorID != "" && created.Legacy.AuthorID != c.owner.ID) {
		return domain.Post{}, fmt.Errorf("create receipt belongs to a different author")
	}
	if created.ID == "" {
		created.ID = created.Legacy.ID
	}
	if created.Legacy.ID != "" && created.Legacy.ID != created.ID {
		return domain.Post{}, fmt.Errorf("create receipt contains conflicting post identifiers")
	}
	ref, err := domain.NewPostRef(created.ID)
	if err != nil {
		return domain.Post{}, err
	}
	readback, err := c.ReadPost(ctx, ref)
	if err != nil {
		return domain.Post{}, fmt.Errorf("post may be published at %s/%s/status/%s; readback failed: %w", Origin, c.owner.Handle, created.ID, err)
	}
	if readback.Author.ID != c.owner.ID || !samePostText(readback.Text, draft.Text()) || readback.ReplyTo != replyTo || len(readback.MediaIDs) != len(media) || (mediaID != "" && readback.MediaIDs[0] != mediaID) {
		return domain.Post{}, fmt.Errorf("post may be published at %s but author/text/media/reply readback did not match; inspect before retrying", readback.URL)
	}
	return readback, nil
}

// X links bare domains too and returns them with a scheme the author never
// typed, so example.com reads back as http://example.com.
func samePostText(readback, draft string) bool {
	normalize := strings.NewReplacer("https://", "", "http://", "").Replace
	return normalize(strings.TrimSpace(readback)) == normalize(strings.TrimSpace(draft))
}

func writeFeatures() map[string]bool {
	// The captured write contract excludes profile-only read switches.
	result := map[string]bool{}
	for key, value := range features {
		switch key {
		case "rweb_video_screen_enabled", "creator_subscriptions_tweet_preview_api_enabled", "responsive_web_enhance_cards_enabled", "hidden_profile_subscriptions_enabled", "subscriptions_verification_info_is_identity_verified_enabled", "subscriptions_verification_info_verified_since_enabled", "highlights_tweets_tab_ui_enabled", "responsive_web_twitter_article_notes_tab_enabled", "subscriptions_feature_can_gift_premium":
			continue
		}
		result[key] = value
	}
	return result
}
