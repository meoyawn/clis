package service

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadFileVerificationDetectsChangedMedia(t *testing.T) {
	dir := t.TempDir()
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	imagePath := filepath.Join(dir, "illustration.png")
	if err := os.WriteFile(imagePath, imageBytes.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	img, err := LoadPostImage(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := img.VerifyFile(); err != nil {
		t.Fatal(err)
	}
	changedImage := append([]byte(nil), imageBytes.Bytes()...)
	changedImage[len(changedImage)-1] ^= 0xff
	if err := os.WriteFile(imagePath, changedImage, 0600); err != nil {
		t.Fatal(err)
	}
	if err := img.VerifyFile(); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed image verification error = %v", err)
	}
	if err := os.WriteFile(imagePath, append(changedImage, 0), 0600); err != nil {
		t.Fatal(err)
	}
	if err := img.VerifyFile(); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("resized image verification error = %v", err)
	}

	media := make([]byte, 80000)
	binary.BigEndian.PutUint32(media, 24)
	copy(media[4:], "ftypisom")
	copy(media[16:], "isommp42")
	videoPath := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(videoPath, media, 0600); err != nil {
		t.Fatal(err)
	}
	video, err := LoadPostVideo(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := video.VerifyFile(); err != nil {
		t.Fatal(err)
	}
	changedVideo := append([]byte(nil), media...)
	changedVideo[len(changedVideo)-1] ^= 0xff
	if err := os.WriteFile(videoPath, changedVideo, 0600); err != nil {
		t.Fatal(err)
	}
	if err := video.VerifyFile(); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed video verification error = %v", err)
	}
}
