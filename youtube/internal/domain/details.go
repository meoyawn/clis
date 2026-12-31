package domain

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	maxTitle       = 100
	maxDescription = 5000
	maxTags        = 500
)

// Details is what a youtube.txt file says about a video.
type Details struct {
	title       string
	description string
	tags        []string
	aiUse       bool
}

// NewDetails reads "Name: value" lines, an empty line, then the description.
func NewDetails(text string) (Details, error) {
	if !utf8.ValidString(text) {
		return Details{}, errors.New("the details file is not valid UTF-8")
	}
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	head, description, _ := strings.Cut(text, "\n\n")
	named := map[string]string{}
	for line := range strings.Lines(head) {
		line = strings.TrimSpace(line)
		name, value, ok := strings.Cut(line, ":")
		if _, twice := named[name]; !ok || twice || (name != "Title" && name != "Tags" && name != "AI use") {
			return Details{}, fmt.Errorf("unexpected details line %q; expected Title, Tags and AI use once each, then an empty line and the description", line)
		}
		named[name] = strings.TrimSpace(value)
	}
	for _, name := range []string{"Title", "Tags", "AI use"} {
		if _, ok := named[name]; !ok {
			return Details{}, fmt.Errorf("the details file has no %q line before its first empty line", name+":")
		}
	}
	if named["AI use"] != "yes" && named["AI use"] != "no" {
		return Details{}, fmt.Errorf("invalid AI use %q; expected yes or no", named["AI use"])
	}
	d := Details{title: named["Title"], description: strings.TrimSpace(description), tags: []string{}, aiUse: named["AI use"] == "yes"}
	for tag := range strings.SplitSeq(named["Tags"], ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			d.tags = append(d.tags, tag)
		}
	}
	return d, d.problems()
}

// problems checks https://developers.google.com/youtube/v3/docs/videos#properties
func (d Details) problems() error {
	var found []error
	if n := utf8.RuneCountInString(d.title); n < 1 || n > maxTitle {
		found = append(found, fmt.Errorf("the title has %d characters; expected 1 to %d", n, maxTitle))
	}
	if n := utf8.RuneCountInString(d.description); n < 1 || n > maxDescription {
		found = append(found, fmt.Errorf("the description has %d characters; expected 1 to %d", n, maxDescription))
	}
	// A tag with a space counts as if it were in quotes, and so do the commas.
	tagged := max(len(d.tags)-1, 0)
	for _, tag := range d.tags {
		tagged += utf8.RuneCountInString(tag)
		if strings.Contains(tag, " ") {
			tagged += 2
		}
	}
	if tagged > maxTags {
		found = append(found, fmt.Errorf("the tags have %d characters, counting commas and the quotes around tags with spaces; expected at most %d", tagged, maxTags))
	}
	for _, field := range []struct{ name, text string }{{"title", d.title}, {"description", d.description}, {"tags", strings.Join(d.tags, ",")}} {
		if strings.ContainsAny(field.text, "<>") {
			found = append(found, fmt.Errorf("YouTube allows no < or > in the %s", field.name))
		}
	}
	return errors.Join(found...)
}
