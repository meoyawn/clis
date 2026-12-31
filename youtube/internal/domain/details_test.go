package domain

import (
	"strings"
	"testing"
)

func TestNewDetailsRefusesWhatYouTubeWould(t *testing.T) {
	file := func(title, tags, use, description string) string {
		return "Title: " + title + "\nTags: " + tags + "\nAI use: " + use + "\n\n" + description
	}
	for name, test := range map[string]struct{ text, want string }{
		"at every limit":       {file(strings.Repeat("я", 100), strings.Repeat("a", 247)+",b "+strings.Repeat("c", 248), "no", strings.Repeat("я", 5000)), ""},
		"Windows line ends":    {strings.ReplaceAll(file("T", "a", "no", "D"), "\n", "\r\n"), ""},
		"tags over by a quote": {file("T", strings.Repeat("a", 248)+",b "+strings.Repeat("c", 248), "no", "D"), "tags have 501"},
		"long title":           {file(strings.Repeat("я", 101), "a", "no", "D"), "title has 101"},
		"long description":     {file("T", "a", "no", strings.Repeat("d", 5001)), "description has 5001"},
		"no description":       {file("T", "a", "no", " \n"), "description has 0"},
		"angle bracket":        {file("T", "a", "no", "a > b"), "description"},
		"unclear AI use":       {file("T", "a", "maybe", "D"), "AI use"},
		"no AI use":            {"Title: T\nTags: a\n\nD", "AI use"},
		"unknown line":         {"Title: T\nTags: a\nAI use: no\nPrivacy: public\n\nD", "Privacy"},
		"title twice":          {"Title: T\nTitle: U\nTags: a\nAI use: no\n\nD", "Title: U"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewDetails(test.text)
			if (err == nil) != (test.want == "") || (err != nil && !strings.Contains(err.Error(), test.want)) {
				t.Errorf("error = %v, want %q", err, test.want)
			}
		})
	}
}
