package domain

import "slices"

const (
	howtoAndStyle = "26"
	english       = "en"
)

// Resource is the video as YouTube's API takes it, and as upload records keep it.
type Resource struct {
	Snippet Snippet `json:"snippet"`
	Status  Status  `json:"status"`
}

type Snippet struct {
	Title                string   `json:"title"`
	Description          string   `json:"description"`
	Tags                 []string `json:"tags"`
	CategoryID           string   `json:"categoryId"`
	DefaultLanguage      string   `json:"defaultLanguage"`
	DefaultAudioLanguage string   `json:"defaultAudioLanguage"`
}

type Status struct {
	PrivacyStatus           string `json:"privacyStatus"`
	SelfDeclaredMadeForKids bool   `json:"selfDeclaredMadeForKids"`
	ContainsSyntheticMedia  bool   `json:"containsSyntheticMedia"`
}

func NewResource(d Details, privacy Privacy) Resource {
	return Resource{
		Snippet: Snippet{
			Title:                d.title,
			Description:          d.description,
			Tags:                 d.tags,
			CategoryID:           howtoAndStyle,
			DefaultLanguage:      english,
			DefaultAudioLanguage: english,
		},
		Status: Status{PrivacyStatus: privacy.String(), ContainsSyntheticMedia: d.aiUse},
	}
}

func (r Resource) Equal(other Resource) bool {
	return len(r.Differences(other)) == 0 &&
		r.Snippet.CategoryID == other.Snippet.CategoryID &&
		r.Snippet.DefaultLanguage == other.Snippet.DefaultLanguage &&
		r.Snippet.DefaultAudioLanguage == other.Snippet.DefaultAudioLanguage &&
		r.Status.SelfDeclaredMadeForKids == other.Status.SelfDeclaredMadeForKids
}

// Differences names the reviewed fields that aren't the same.
func (r Resource) Differences(other Resource) []string {
	var names []string
	for _, field := range []struct {
		name string
		same bool
	}{
		{"title", r.Snippet.Title == other.Snippet.Title},
		{"description", r.Snippet.Description == other.Snippet.Description},
		{"tags", slices.Equal(r.Snippet.Tags, other.Snippet.Tags)},
		{"privacy", r.Status.PrivacyStatus == other.Status.PrivacyStatus},
		{"ai_use", r.Status.ContainsSyntheticMedia == other.Status.ContainsSyntheticMedia},
	} {
		if !field.same {
			names = append(names, field.name)
		}
	}
	return names
}
