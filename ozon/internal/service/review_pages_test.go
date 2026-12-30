package service

import (
	"net/http"
	"strings"
	"testing"
)

// Ozon labels a repeated page with the requested number, so a request that
// cannot name its block must be refused before it is sent.
func TestReviewPagesBeyondFirstBlockNeedPageKey(t *testing.T) {
	t.Parallel()
	const keyed = "/product/100/reviews/?page=8&page_key=block-1-end&reviewsVariantMode=1&sort=score_asc"
	for _, tc := range []struct {
		name      string
		page      int
		cursor    string
		wantError string
	}{
		{name: "page number", page: 8, wantError: "--cursor"},
		{name: "cursor without key", page: 1, cursor: "/product/100/reviews/?page=8&reviewsVariantMode=1&sort=score_asc", wantError: "page_key"},
		{name: "cursor with key", page: 1, cursor: keyed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			c := testClient(t, func(r *http.Request) (*http.Response, error) {
				calls++
				requireRequest(t, r)
				return response(fixture(t, "reviews-page-8"), http.StatusOK), nil
			})
			got, err := c.Reviews(t.Context(), ItemReference{SKU: "100", Path: "/product/100/"}, ReviewsOptions{Page: tc.page, Cursor: tc.cursor, Sort: LowReviewSort(), Scope: SKUReviewScope()}, RequestOptions{})
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || calls != 0 {
					t.Fatalf("result=%+v error=%v calls=%d", got, err, calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || got.Page != 8 || got.NextCursor != strings.Replace(keyed, "page=8", "page=9", 1) {
				t.Fatalf("calls=%d pagination=%+v", calls, got.Pagination)
			}
		})
	}
}

func TestReviewPageNumberLimit(t *testing.T) {
	t.Parallel()
	ref := ItemReference{SKU: "100", Path: "/product/100/"}
	for page, accepted := range map[int]bool{5: true, 6: false} {
		if _, err := ReviewsPath(ref, ReviewsOptions{Page: page, Sort: UsefulReviewSort(), Scope: AllReviewScope()}); (err == nil) != accepted {
			t.Errorf("page %d: accepted=%t error=%v", page, err == nil, err)
		}
	}
}
