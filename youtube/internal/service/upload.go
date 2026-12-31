package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/meoyawn/clis/youtube/internal/domain"
)

// Upload sends the video unless its record says it is up. The caller holds the
// records' lock. A non-nil record is returned whenever the video is up, even
// with an error.
func (c *Client) Upload(ctx context.Context, records Records, video *Media, resource domain.Resource) (*Record, bool, error) {
	record, err := records.Load(video)
	if err != nil {
		return nil, false, err
	}
	if record != nil && record.ID != "" {
		return record, true, nil
	}
	fresh := record == nil
	if fresh {
		record = &Record{}
		if err := c.start(ctx, records, video, resource, record); err != nil {
			return nil, false, err
		}
	}
	made, err := c.finish(ctx, records, video, resource, record, fresh)
	if err != nil {
		return nil, false, err
	}
	record.ID, record.Privacy, record.ChannelID = made.ID, made.Status.PrivacyStatus, made.Snippet.ChannelID
	if err := records.save(video, *record); err != nil {
		return record, false, fmt.Errorf("the video is up, but its record wasn't saved; run the same command again to save it: %w", err)
	}
	return record, false, nil
}

// start opens an upload and records its address before any of the video is
// sent. YouTube makes no video until it has every byte.
func (c *Client) start(ctx context.Context, records Records, video *Media, resource domain.Resource, record *Record) error {
	body, err := json.Marshal(resource)
	if err != nil {
		return err
	}
	got, err := c.send(ctx, http.MethodPost, uploadURL+"/videos?uploadType=resumable&part=snippet,status", http.Header{
		"Content-Type":            {"application/json; charset=UTF-8"},
		"X-Upload-Content-Length": {strconv.FormatInt(video.Size, 10)},
		"X-Upload-Content-Type":   {video.mime},
	}, bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return fmt.Errorf("the upload didn't start, and nothing went up: %w", err)
	}
	if got.status != http.StatusOK {
		return fmt.Errorf("YouTube refused the upload, and nothing went up: %w", got.why())
	}
	session := got.header.Get("Location")
	if session == "" {
		return errors.New("YouTube gave no address for the upload, and nothing went up")
	}
	record.Session, record.Resource = session, resource
	if err := records.save(video, *record); err != nil {
		return fmt.Errorf("the upload can't be recorded, so nothing went up: %w", err)
	}
	return nil
}

var errInterrupted = errors.New("the upload was interrupted; run the same command again to go on")

type madeVideo struct {
	ID      string `json:"id"`
	Snippet struct {
		ChannelID string `json:"channelId"`
	} `json:"snippet"`
	Status struct {
		PrivacyStatus string `json:"privacyStatus"`
	} `json:"status"`
}

// finish sends what YouTube doesn't have yet, until it answers with the video.
// After anything unclear it asks what arrived before it sends more.
func (c *Client) finish(ctx context.Context, records Records, video *Media, resource domain.Resource, record *Record, fresh bool) (madeVideo, error) {
	const unknown = -1
	have, best, steady, failures := int64(unknown), int64(0), int64(unknown), 0
	if fresh {
		have = 0
	}
	for {
		asking := have == unknown
		if !asking {
			if err := video.unchanged(); err != nil {
				return madeVideo{}, err
			}
		}
		got, err := c.put(ctx, record.Session, video, have, asking)
		if ctx.Err() != nil {
			return madeVideo{}, errInterrupted
		}
		switch {
		case err != nil:
			fmt.Fprintln(c.notes, "The connection broke:", err)
		case got.status == http.StatusOK || got.status == http.StatusCreated:
			var made madeVideo
			if err := json.Unmarshal(got.body, &made); err != nil || made.ID == "" {
				return madeVideo{}, errors.New("YouTube has the video but didn't say its ID; run the same command again to get it")
			}
			return made, nil
		case got.status == http.StatusNotFound || got.status == http.StatusGone:
			return madeVideo{}, fmt.Errorf("YouTube no longer knows this upload, so the video may or may not be up; look in YouTube Studio, and only if it isn't there, delete %q and run the same command again", records.path(video))
		case got.status == http.StatusPermanentRedirect && asking:
			arrived, err := received(got.header.Get("Range"), video.Size)
			if err != nil {
				return madeVideo{}, err
			}
			if arrived == video.Size {
				// Every byte is there and the video is being made: ask again.
				break
			}
			if !record.Resource.Equal(resource) {
				// Its details are old. Unfinished, it never becomes a video, but the
				// last bytes of a stopped run may still be on their way.
				if arrived != steady {
					steady = arrived
					fmt.Fprintln(c.notes, "The details changed; making sure the unfinished upload has stopped")
					if pause(ctx, c.waits[len(c.waits)-1]) != nil {
						return madeVideo{}, errInterrupted
					}
					continue
				}
				if err := c.start(ctx, records, video, resource, record); err != nil {
					return madeVideo{}, err
				}
				arrived, best = 0, 0
			}
			if arrived > best {
				best, failures = arrived, 0
			}
			have = arrived
			continue
		case got.status == http.StatusPermanentRedirect || got.status == http.StatusInternalServerError ||
			got.status == http.StatusBadGateway || got.status == http.StatusServiceUnavailable || got.status == http.StatusGatewayTimeout:
		default:
			return madeVideo{}, fmt.Errorf("the upload stopped; run the same command again to go on: %w", got.why())
		}
		if failures == len(c.waits) {
			return madeVideo{}, errors.New("YouTube can't be reached, and the video may be up already; run the same command again to find out")
		}
		have = unknown
		if pause(ctx, c.waits[failures]) != nil {
			return madeVideo{}, errInterrupted
		}
		failures++
	}
}

func (c *Client) put(ctx context.Context, session string, video *Media, have int64, asking bool) (answer, error) {
	if asking {
		return c.send(ctx, http.MethodPut, session, http.Header{"Content-Range": {fmt.Sprintf("bytes */%d", video.Size)}}, nil, 0)
	}
	left := video.Size - have
	fmt.Fprintf(c.notes, "Uploading %.1f MB\n", float64(left)/1e6)
	return c.send(ctx, http.MethodPut, session, http.Header{
		"Content-Type":  {video.mime},
		"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", have, video.Size-1, video.Size)},
	}, video.from(have), left)
}

// received reads "bytes=0-LAST" or "0-LAST". There is no Range until something has arrived.
func received(value string, size int64) (int64, error) {
	if value == "" {
		return 0, nil
	}
	text, ok := strings.CutPrefix(strings.TrimPrefix(value, "bytes="), "0-")
	last, err := strconv.ParseInt(text, 10, 64)
	if !ok || err != nil || last < 0 || last >= size {
		return 0, fmt.Errorf("YouTube says it has %q of a %d-byte video, so nothing more was sent", value, size)
	}
	return last + 1, nil
}

// SetThumbnail sets the thumbnail unless the record says it is the one there.
func (c *Client) SetThumbnail(ctx context.Context, records Records, video, thumbnail *Media, record *Record) error {
	if record.Thumbnail == thumbnail.SHA256 {
		return nil
	}
	if err := thumbnail.unchanged(); err != nil {
		return err
	}
	query := url.Values{"videoId": {record.ID}, "uploadType": {"media"}}
	got, err := c.send(ctx, http.MethodPost, uploadURL+"/thumbnails/set?"+query.Encode(), http.Header{"Content-Type": {thumbnail.mime}}, thumbnail.from(0), thumbnail.Size)
	if err != nil {
		return err
	}
	if got.status != http.StatusOK {
		return got.why()
	}
	record.Thumbnail = thumbnail.SHA256
	return records.save(video, *record)
}
