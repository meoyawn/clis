package ardia

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveProfileUsesArdiaDataDirectoryAndChecksExistence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	defaultProfile := filepath.Join(home, userDataDir, "Default")
	if err := os.MkdirAll(defaultProfile, 0700); err != nil {
		t.Fatal(err)
	}
	for profile, want := range map[string]string{
		"":        defaultProfile,
		"Default": defaultProfile,
	} {
		got, err := resolveProfile(profile)
		if err != nil || got != want {
			t.Fatalf("resolveProfile(%q) = %q, %v; want %q", profile, got, err, want)
		}
	}
	absolute := filepath.Join(home, "custom-profile")
	if err := os.MkdirAll(absolute, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveProfile(absolute); err != nil || got != absolute {
		t.Fatalf("absolute profile = %q, %v", got, err)
	}
	if _, err := resolveProfile(filepath.Join(home, "missing")); err == nil {
		t.Fatal("missing profile path was accepted")
	}
}
