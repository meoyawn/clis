package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/meoyawn/clis/youtube/internal/domain"
)

// Record is what is known about one video file. The first uploader, a Python
// script, wrote the same format, so the names must stay.
type Record struct {
	Session   string          `json:"session"`
	Resource  domain.Resource `json:"resource"`
	ID        string          `json:"id,omitempty"`
	Privacy   string          `json:"privacy,omitempty"`
	Thumbnail string          `json:"thumbnail,omitempty"`
	ChannelID string          `json:"channel_id,omitempty"`
}

// Records remembers an account's videos by their contents.
type Records struct{ dir string }

func NewRecords(home string, account domain.Account) Records {
	return Records{dir: filepath.Join(home, ".local/state", account.String(), "youtube")}
}

func (r Records) path(video *Media) string { return filepath.Join(r.dir, video.SHA256+".json") }

// Load returns nil for a video that was never sent.
func (r Records) Load(video *Media) (*Record, error) {
	path := r.path(video)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil || (record.Session == "" && record.ID == "") {
		return nil, fmt.Errorf("the upload record %q is damaged, so the video may be up; look in YouTube Studio; nothing was sent", path)
	}
	return &record, nil
}

// save writes the record whole or not at all, and returns once it is on the disk.
func (r Records) save(video *Media, record Record) error {
	file, err := os.CreateTemp(r.dir, ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(record), file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), r.path(video)); err != nil {
		return err
	}
	dir, err := os.Open(r.dir)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Lock lets one upload run at a time: a second one waits here, then sees what
// the first did.
func (r Records) Lock(ctx context.Context, notes io.Writer) (func() error, error) {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(r.dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for waiting := false; ; waiting = true {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file.Close, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return nil, errors.Join(fmt.Errorf("lock %q: %w", file.Name(), err), file.Close())
		}
		if !waiting {
			fmt.Fprintln(notes, "Waiting for another upload to finish")
		}
		if err := pause(ctx, 200*time.Millisecond); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
}

func pause(ctx context.Context, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}
