package service

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	maxVideo     = 256 << 30
	maxThumbnail = 50 << 20
)

// Media is one opened file. It stays open from its hash to its upload, so a
// file put in its place meanwhile can't go up instead.
type Media struct {
	Path     string `json:"path"`
	Size     int64  `json:"bytes"`
	SHA256   string `json:"sha256"`
	mime     string
	file     *os.File
	modified time.Time
}

func OpenVideo(path string) (*Media, error) {
	media, err := openMedia(path, maxVideo)
	if err != nil {
		return nil, fmt.Errorf("--video: %w", err)
	}
	if !strings.HasPrefix(media.mime, "video/") {
		return nil, errors.Join(fmt.Errorf("--video %q is not an MP4, MOV, WebM, MKV or AVI file", path), media.Close())
	}
	return media, nil
}

func OpenThumbnail(path string) (*Media, error) {
	media, err := openMedia(path, maxThumbnail)
	if err != nil {
		return nil, fmt.Errorf("--thumbnail: %w", err)
	}
	if media.mime != "image/png" && media.mime != "image/jpeg" {
		return nil, errors.Join(fmt.Errorf("--thumbnail %q is not a PNG or JPEG file", path), media.Close())
	}
	return media, nil
}

func openMedia(path string, most int64) (*Media, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	media, err := describe(file, path, most)
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return media, nil
}

func describe(file *os.File, path string, most int64) (*Media, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > most {
		return nil, fmt.Errorf("%q must be a regular file of 1 to %d bytes", path, most)
	}
	head := make([]byte, 512)
	n, err := file.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	media := &Media{Path: path, Size: info.Size(), mime: mimeType(head[:n]), file: file, modified: info.ModTime()}
	hash := sha256.New()
	if _, err := io.Copy(hash, media.from(0)); err != nil {
		return nil, fmt.Errorf("read %q: %w", path, err)
	}
	media.SHA256 = fmt.Sprintf("%x", hash.Sum(nil))
	return media, media.unchanged()
}

func mimeType(head []byte) string {
	if len(head) >= 12 && string(head[4:12]) == "ftypqt  " {
		return "video/quicktime"
	}
	return http.DetectContentType(head)
}

func (m *Media) from(offset int64) io.Reader {
	return io.NewSectionReader(m.file, offset, m.Size-offset)
}

func (m *Media) unchanged() error {
	info, err := m.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != m.Size || !info.ModTime().Equal(m.modified) {
		return fmt.Errorf("%q changed while it was being read; preview again", m.Path)
	}
	return nil
}

func (m *Media) Close() error { return m.file.Close() }
