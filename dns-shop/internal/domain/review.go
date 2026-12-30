package domain

import "fmt"

type Reviews struct {
	URL string `json:"url"`
	// Total, RatingCounts and Grades cover the requested ratings.
	Total        int                `json:"total"`
	RatingCounts map[string]int     `json:"rating_counts"`
	Grades       map[string]float64 `json:"grades,omitempty"`
	Page         int                `json:"page"`
	HasMore      bool               `json:"has_more"`
	Reviews      []Review           `json:"reviews"`
	HTTPRequests int                `json:"http_requests"`
}

type Review struct {
	Rating    int              `json:"rating"`
	Date      string           `json:"date"`
	UsedFor   string           `json:"used_for,omitempty"`
	Pros      string           `json:"pros,omitempty"`
	Cons      string           `json:"cons,omitempty"`
	Comment   string           `json:"comment,omitempty"`
	Grades    map[string]int   `json:"grades,omitempty"`
	Helpful   int              `json:"helpful,omitempty"`
	Unhelpful int              `json:"unhelpful,omitempty"`
	Additions []ReviewAddition `json:"additions,omitempty"`
}

// ReviewAddition is a later follow-up by the same author.
type ReviewAddition struct {
	Date string `json:"date"`
	Text string `json:"text"`
}

type ReviewSort struct{ value string }

const (
	reviewsByDate    = "date"
	reviewsByRating  = "rating"
	reviewsByPopular = "popular"
	reviewsByUpdated = "updated"
)

func ReviewsByDate() ReviewSort    { return ReviewSort{reviewsByDate} }
func ReviewsByRating() ReviewSort  { return ReviewSort{reviewsByRating} }
func ReviewsByPopular() ReviewSort { return ReviewSort{reviewsByPopular} }
func ReviewsByUpdated() ReviewSort { return ReviewSort{reviewsByUpdated} }

func (s ReviewSort) String() string { return s.value }

func NewReviewSortFromValue(value string) (ReviewSort, error) {
	switch value {
	case reviewsByDate, reviewsByRating, reviewsByPopular, reviewsByUpdated:
		return ReviewSort{value}, nil
	}
	return ReviewSort{}, fmt.Errorf("invalid review sort %q; use date, rating, popular or updated", value)
}
