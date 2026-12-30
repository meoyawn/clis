package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/meoyawn/clis/dns-shop/internal/domain"
)

// reviewPageSize is the largest window the reviews API accepts.
const reviewPageSize = 10

// productObjectType is the site's constant ID for reviews about products.
const productObjectType = "610d4c8e-37fc-416c-a603-bce518d57c15"

type ReviewOptions struct {
	Page    int
	Limit   int
	Sort    domain.ReviewSort
	Ratings []int
}

func (o ReviewOptions) Validate() error {
	if o.Page < 1 {
		return fmt.Errorf("page must be at least 1, not %d", o.Page)
	}
	if o.Limit < 0 {
		return fmt.Errorf("limit must not be negative, got %d", o.Limit)
	}
	for _, r := range o.Ratings {
		if r < 1 || r > 5 {
			return fmt.Errorf("rating must be from 1 to 5, not %d", r)
		}
	}
	return nil
}

type rawReviews struct {
	Data *struct {
		FiltersCount struct {
			Grades []struct {
				Grade int `json:"grade"`
				Count int `json:"count"`
			} `json:"grades"`
		} `json:"filtersCount"`
		Grades []struct {
			Title string  `json:"title"`
			Value float64 `json:"value"`
		} `json:"characteristicGrades"`
		TotalCount int         `json:"totalCount"`
		Opinions   []rawReview `json:"opinions"`
	} `json:"data"`
}

type rawReview struct {
	ID     string `json:"id"`
	Rating int    `json:"rating"`
	Date   string `json:"insertStamp"`
	Period string `json:"period"`
	Plus   string `json:"plus"`
	Minus  string `json:"minus"`
	Text   string `json:"comment"`
	Grades []struct {
		Title string `json:"title"`
		Value int    `json:"value"`
	} `json:"characteristicGrades"`
	Votes struct {
		Positive int `json:"positive"`
		Negative int `json:"negative"`
	} `json:"votes"`
	Additions []struct {
		Date string `json:"insertStamp"`
		Text string `json:"text"`
	} `json:"additions"`
}

// Reviews reads one page of buyer reviews, shared by a model's colour variants.
func (c *Client) Reviews(ctx context.Context, input string, o ReviewOptions) (*domain.Reviews, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	city := SessionCity(c.session)
	if city.ID == "" {
		return nil, fmt.Errorf("the session has no city ID; run auth login and select the city there")
	}
	page, err := c.product(ctx, input)
	if err != nil {
		return nil, err
	}
	offset := (o.Page - 1) * reviewPageSize
	fields := url.Values{
		"cityId": {city.ID}, "objectTypeId": {productObjectType}, "objectId": {page.id},
		"offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(reviewPageSize)}, "sort": {reviewSortID(o.Sort)},
		"isRealBuyer": {"0"}, "hasPhotos": {"0"}, "hasVideo": {"0"}, "onlyObjectOpinions": {"0"},
		// init adds the counts per rating and the average grades.
		"init": {"1"},
	}
	for _, r := range o.Ratings {
		fields.Add("grades[]", strconv.Itoa(r))
	}
	resp, err := c.fetch(ctx, request{method: http.MethodPost, target: c.api + "/v1/opinion/get-product-opinions", multipart: fields, xhr: true, referer: page.url})
	if err != nil {
		return nil, err
	}
	var raw rawReviews
	if err = json.Unmarshal(resp.body, &raw); err != nil {
		return nil, fmt.Errorf("decode reviews: %w", err)
	}
	if raw.Data == nil {
		return nil, fmt.Errorf("decode reviews: response has no data")
	}
	out := &domain.Reviews{URL: page.url, Total: raw.Data.TotalCount, RatingCounts: map[string]int{}, Grades: map[string]float64{}, Page: o.Page, Reviews: []domain.Review{}}
	for _, g := range raw.Data.FiltersCount.Grades {
		out.RatingCounts[strconv.Itoa(g.Grade)] = g.Count
	}
	for _, g := range raw.Data.Grades {
		out.Grades[g.Title] = g.Value
	}
	out.HasMore = offset+reviewPageSize < out.Total
	// The first page also pins a top review, which may repeat in the list.
	seen := map[string]bool{}
	for _, r := range raw.Data.Opinions {
		if !seen[r.ID] {
			seen[r.ID] = true
			out.Reviews = append(out.Reviews, r.review())
		}
	}
	if o.Limit > 0 && len(out.Reviews) > o.Limit {
		out.Reviews = out.Reviews[:o.Limit]
	}
	out.HTTPRequests = c.requests
	return out, nil
}

func reviewSortID(s domain.ReviewSort) string {
	switch s {
	case domain.ReviewsByRating():
		return "1"
	case domain.ReviewsByPopular():
		return "2"
	case domain.ReviewsByUpdated():
		return "3"
	}
	return "0"
}

func (r rawReview) review() domain.Review {
	out := domain.Review{Rating: r.Rating, Date: day(r.Date), UsedFor: r.Period, Pros: clean(r.Plus), Cons: clean(r.Minus), Comment: clean(r.Text), Helpful: r.Votes.Positive, Unhelpful: r.Votes.Negative}
	for _, g := range r.Grades {
		if out.Grades == nil {
			out.Grades = map[string]int{}
		}
		out.Grades[g.Title] = g.Value
	}
	for _, a := range r.Additions {
		out.Additions = append(out.Additions, domain.ReviewAddition{Date: day(a.Date), Text: clean(a.Text)})
	}
	return out
}

// day keeps the date of the API's differently formatted timestamps.
func day(stamp string) string {
	if len(stamp) > len("2006-01-02") {
		return stamp[:len("2006-01-02")]
	}
	return stamp
}
