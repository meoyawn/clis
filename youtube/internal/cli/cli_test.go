package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sync/errgroup"
)

const megabyte = 1 << 20

// fixture is a home with a sign-in, and a video with its thumbnail and details.
type fixture struct {
	t         *testing.T
	youtube   *fakeYouTube
	home      string
	video     string
	thumbnail string
	details   string
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, youtube: newFakeYouTube(t), home: t.TempDir()}
	t.Setenv("HOME", f.home)
	secrets := filepath.Join(f.home, ".secrets/listenbox")
	if err := os.MkdirAll(secrets, 0o700); err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(secrets, "youtube.env"), []byte("# a note=ignored\nYOUTUBE_CLIENT_ID=the-client\nYOUTUBE_CLIENT_SECRET=\"the-secret\"\nYOUTUBE_REFRESH_TOKEN='the-refresh'\n"))
	folder := t.TempDir()
	video := make([]byte, 3*megabyte)
	_, _ = rand.NewChaCha8([32]byte{}).Read(video)
	copy(video, "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp42")
	f.video, f.thumbnail, f.details = filepath.Join(folder, "video.mp4"), filepath.Join(folder, "thumbnail.png"), filepath.Join(folder, "youtube.txt")
	f.write(f.video, video)
	f.write(f.thumbnail, []byte("\x89PNG\r\n\x1a\nfirst"))
	f.write(f.details, f.read("testdata/youtube.txt"))
	return f
}

func (f *fixture) write(path string, data []byte) {
	f.t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) read(path string) []byte {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

func (f *fixture) recordPath() string {
	return filepath.Join(f.home, ".local/state/listenbox/youtube", fmt.Sprintf("%x.json", sha256.Sum256(f.read(f.video))))
}

// output has the fields of a preview and of a receipt.
type output struct {
	Privacy    string `json:"privacy"`
	AIUse      bool   `json:"ai_use"`
	SHA256     string `json:"package_sha256"`
	Already    bool   `json:"already_uploaded"`
	Unfinished bool   `json:"unfinished_upload"`
	Uploaded   *struct {
		URL          string   `json:"url"`
		Privacy      string   `json:"privacy"`
		ChannelID    string   `json:"channel_id"`
		ThumbnailSet bool     `json:"thumbnail_set"`
		Differs      []string `json:"differs"`
	} `json:"uploaded"`
}

func (f *fixture) upload(flags ...string) (output, error) {
	f.t.Helper()
	var out, notes bytes.Buffer
	args := append([]string{"videos", "upload", "--video", f.video, "--thumbnail", f.thumbnail, "--details", f.details}, flags...)
	err := run(context.Background(), args, f.youtube.client(&notes), &out, &notes)
	said := out.String() + notes.String()
	if err != nil {
		said += err.Error()
	}
	for _, private := range []string{"the-client", "the-secret", "the-refresh", "access-token", "upload_id"} {
		if strings.Contains(said, private) {
			f.t.Errorf("the output has the private value %q: %s", private, said)
		}
	}
	var result output
	if out.Len() != 0 {
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			f.t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
		}
	}
	return result, err
}

// publish previews, then publishes what the preview showed.
func (f *fixture) publish(flags ...string) (output, error) {
	f.t.Helper()
	reviewed, err := f.upload(flags...)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.upload(append(flags, "--publish", "--expect-sha256", reviewed.SHA256)...)
}

func (f *fixture) mustPublish(flags ...string) output {
	f.t.Helper()
	result, err := f.publish(flags...)
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

// stopMidway leaves an upload with its first megabyte sent.
func (f *fixture) stopMidway() {
	f.t.Helper()
	f.youtube.between(func() { f.youtube.dropAfter = []int64{megabyte, 0, 0, 0, 0} })
	_, err := f.publish()
	wantError(f.t, err, "run the same command again")
	f.youtube.between(func() {
		if len(f.youtube.dropAfter) != 0 || len(f.youtube.videos) != 0 {
			f.t.Fatal("the upload didn't stop midway")
		}
	})
}

func (f *fixture) wantVideo(result output) *fakeVideo {
	f.t.Helper()
	video := f.youtube.onlyVideo()
	if !bytes.Equal(video.data, f.read(f.video)) {
		f.t.Error("YouTube's video isn't the file")
	}
	if !bytes.Equal(video.thumbnail, f.read(f.thumbnail)) {
		f.t.Error("YouTube's thumbnail isn't the file")
	}
	if result.Uploaded == nil || result.Uploaded.URL != "https://youtu.be/"+video.id || !result.Uploaded.ThumbnailSet {
		f.t.Errorf("result = %+v, want video %s with its thumbnail", result.Uploaded, video.id)
	}
	return video
}

func wantError(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("error = %v, want one with %q", err, text)
	}
}

func TestPreviewSendsNothing(t *testing.T) {
	f := newFixture(t)
	result, err := f.upload()
	if err != nil {
		t.Fatal(err)
	}
	if result.Privacy != "private" || !result.AIUse || result.Already || result.Uploaded != nil || result.SHA256 == "" {
		t.Errorf("preview = %+v", result)
	}
	f.youtube.nothingSent()
	if _, err := os.Stat(filepath.Join(f.home, ".local")); !os.IsNotExist(err) {
		t.Errorf("a preview left something in the records: %v", err)
	}
}

func TestPublishOnceFromAnyFolder(t *testing.T) {
	f := newFixture(t)
	first := f.mustPublish("--privacy", "unlisted")
	video := f.wantVideo(first)
	if first.Already || first.Uploaded.Privacy != "unlisted" || first.Uploaded.ChannelID != "UCtomatoes" {
		t.Errorf("first = %+v %+v", first, first.Uploaded)
	}
	got, status := video.resource.Snippet, video.resource.Status
	if got.Title != "How to Grow Tomatoes on a Balcony" || got.Description != "Pots, soil & light.\n\n00:00 Pots" || !slices.Equal(got.Tags, []string{"tomatoes", "balcony garden"}) ||
		status.PrivacyStatus != "unlisted" || !status.ContainsSyntheticMedia || status.SelfDeclaredMadeForKids {
		t.Errorf("YouTube got %+v", video.resource)
	}

	moved := filepath.Join(t.TempDir(), "renamed.mp4")
	f.write(moved, f.read(f.video))
	f.video = moved
	if again := f.mustPublish("--privacy", "unlisted"); !again.Already {
		t.Errorf("again = %+v, want already uploaded", again)
	} else {
		f.wantVideo(again)
	}
}

func TestPublishNeedsTheReviewedPackage(t *testing.T) {
	f := newFixture(t)
	reviewed, err := f.upload()
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.upload("--publish")
	wantError(t, err, "--expect-sha256")
	_, err = f.upload("--publish", "--expect-sha256", reviewed.SHA256, "--privacy", "public")
	wantError(t, err, "package changed")
	for path, change := range map[string]string{f.details: "\nMore.", f.thumbnail: "second", f.video: "tail"} {
		before := f.read(path)
		f.write(path, append(slices.Clone(before), change...))
		_, err = f.upload("--publish", "--expect-sha256", reviewed.SHA256)
		wantError(t, err, "package changed")
		f.write(path, before)
	}
	f.youtube.nothingSent()
}

func TestDroppedConnectionResumes(t *testing.T) {
	f := newFixture(t)
	// More drops than there are waits: each one brought progress.
	drops := []int64{0, megabyte / 2, megabyte / 2, megabyte / 2, megabyte / 2, megabyte / 2}
	f.youtube.between(func() { f.youtube.dropAfter = drops })
	f.wantVideo(f.mustPublish())
}

func TestStoppedUploadResumesInTheNextRun(t *testing.T) {
	f := newFixture(t)
	f.stopMidway()
	preview, err := f.upload()
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Unfinished || preview.Already {
		t.Errorf("preview = %+v, want an unfinished upload", preview)
	}
	f.youtube.between(func() { f.youtube.sends = nil })
	f.wantVideo(f.mustPublish())
	f.youtube.between(func() {
		want := []string{"bytes */3145728", "bytes 1048576-3145727/3145728"}
		if !slices.Equal(f.youtube.sends, want) {
			t.Errorf("the second run sent %q, want %q", f.youtube.sends, want)
		}
	})
}

func TestLostAnswerIsAskedForAgain(t *testing.T) {
	f := newFixture(t)
	f.youtube.between(func() { f.youtube.loseAnswer = true })
	f.wantVideo(f.mustPublish())
}

func TestForgottenUploadNeverStartsOver(t *testing.T) {
	f := newFixture(t)
	f.stopMidway()
	f.youtube.between(func() { f.youtube.forget = true })
	_, err := f.publish()
	wantError(t, err, f.recordPath())
	f.youtube.between(func() {
		if len(f.youtube.sessions) != 1 || len(f.youtube.videos) != 0 {
			t.Errorf("YouTube has %d uploads and %d videos, want 1 and 0", len(f.youtube.sessions), len(f.youtube.videos))
		}
	})
}

func TestDetailsChangedMidway(t *testing.T) {
	for _, test := range []struct {
		name    string
		late    bool
		title   string
		differs []string
	}{
		{"the old upload has stopped", false, "New title", nil},
		{"the old upload's last bytes were on their way", true, "How to Grow Tomatoes on a Balcony", []string{"title"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			f.stopMidway()
			if test.late {
				f.youtube.between(func() { f.youtube.sessions["session-1"].late = f.read(f.video)[megabyte:] })
			}
			f.write(f.details, bytes.Replace(f.read(f.details), []byte("How to Grow Tomatoes on a Balcony"), []byte("New title"), 1))
			result, err := f.publish()
			if test.differs != nil {
				wantError(t, err, "YouTube Studio")
			} else if err != nil {
				t.Fatal(err)
			}
			if video := f.wantVideo(result); video.resource.Snippet.Title != test.title {
				t.Errorf("title = %q, want %q", video.resource.Snippet.Title, test.title)
			}
			if !slices.Equal(result.Uploaded.Differs, test.differs) {
				t.Errorf("differs = %q, want %q", result.Uploaded.Differs, test.differs)
			}
		})
	}
}

func TestTwoRunsAtOnceMakeOneVideo(t *testing.T) {
	f := newFixture(t)
	var runs errgroup.Group
	for range 2 {
		runs.Go(func() error {
			_, err := f.publish()
			return err
		})
	}
	if err := runs.Wait(); err != nil {
		t.Fatal(err)
	}
	f.youtube.onlyVideo()
}

func TestRefusedSignIn(t *testing.T) {
	f := newFixture(t)
	reviewed, err := f.upload()
	if err != nil {
		t.Fatal(err)
	}
	f.youtube.between(func() {
		f.youtube.signInError = `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`
	})
	_, err = f.upload()
	wantError(t, err, "Token has been expired or revoked")
	_, err = f.upload("--publish", "--expect-sha256", reviewed.SHA256)
	wantError(t, err, "invalid_grant")
	f.youtube.nothingSent()
}

func TestRefusedThumbnailIsRetriedAlone(t *testing.T) {
	f := newFixture(t)
	f.youtube.between(func() { f.youtube.refuseThumb = true })
	result, err := f.publish()
	wantError(t, err, "No custom thumbnails")
	if result.Uploaded == nil || result.Uploaded.ThumbnailSet {
		t.Errorf("result = %+v, want the video without its thumbnail", result.Uploaded)
	}
	f.wantVideo(f.mustPublish())
}

// The Python script this CLI replaced left records of what it uploaded.
func TestScriptRecordIsKnown(t *testing.T) {
	f := newFixture(t)
	thumbnail := fmt.Sprintf("%x", sha256.Sum256(f.read(f.thumbnail)))
	if err := os.MkdirAll(filepath.Dir(f.recordPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write(f.recordPath(), bytes.Replace(f.read("testdata/script-record.json"), []byte("THUMBNAIL_SHA256"), []byte(thumbnail), 1))
	result := f.mustPublish("--privacy", "public")
	if !result.Already || result.Uploaded.URL != "https://youtu.be/oldvideo001" || !result.Uploaded.ThumbnailSet || result.Uploaded.Differs != nil {
		t.Errorf("result = %+v %+v", result, result.Uploaded)
	}
	result, err := f.publish()
	wantError(t, err, "privacy")
	if !slices.Equal(result.Uploaded.Differs, []string{"privacy"}) {
		t.Errorf("differs = %q, want privacy", result.Uploaded.Differs)
	}
	f.youtube.nothingSent()
}

func TestDamagedRecordStopsTheUpload(t *testing.T) {
	f := newFixture(t)
	reviewed, err := f.upload()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(f.recordPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, damaged := range []string{"", "{}", `{"session": "https://`} {
		f.write(f.recordPath(), []byte(damaged))
		_, err := f.upload("--publish", "--expect-sha256", reviewed.SHA256)
		wantError(t, err, "damaged")
	}
	f.youtube.nothingSent()
}

func TestWrongFilesAreRefused(t *testing.T) {
	f := newFixture(t)
	video := f.read(f.video)
	f.write(f.video, f.read(f.thumbnail))
	_, err := f.upload()
	wantError(t, err, "--video")
	f.write(f.video, video)
	f.write(f.thumbnail, video)
	_, err = f.upload()
	wantError(t, err, "--thumbnail")
}
