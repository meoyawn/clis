package service

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

func TestBrandPredictionPreservesExplicitConstraints(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want, got string
		allowed         bool
	}{
		{"prediction", "text=test", "text=test&brand=100&brand_was_predicted=true", true},
		{"canonical prediction flag", "text=test", "text=test&brand=100&brand_was_predicted=t", true},
		{"preserve explicit brand", "text=test&brand=100", "text=test&brand=100&brand_was_predicted=true", true},
		{"unmarked brand", "text=test", "text=test&brand=100", false},
		{"disabled prediction", "text=test", "text=test&brand=100&brand_was_predicted=false", false},
		{"invalid brand", "text=test", "text=test&brand=unknown&brand_was_predicted=true", false},
		{"replace explicit brand", "text=test&brand=100", "text=test&brand=200&brand_was_predicted=true", false},
		{"replace adopted brand", "text=test&brand=100&brand_was_predicted=true", "text=test&brand=200&brand_was_predicted=true", false},
		{"drop brand", "text=test&brand=100", "text=test&brand_was_predicted=true", false},
		{"drop explicit filter", "text=test&delivery=4", "text=test&brand=100&brand_was_predicted=true", false},
		{"change sorting", "text=test&sorting=price", "text=test&sorting=score&brand=100&brand_was_predicted=true", false},
		{"change query", "text=test", "text=other&brand=100&brand_was_predicted=true", false},
		{"add other filter", "text=test", "text=test&delivery=4&brand=100&brand_was_predicted=true", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want, err := url.ParseQuery(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			got, err := url.ParseQuery(tc.got)
			if err != nil {
				t.Fatal(err)
			}
			before := want.Encode()
			if err := sameSearchRedirectConstraints(want, got); (err == nil) != tc.allowed {
				t.Fatalf("allowed=%v err=%v", tc.allowed, err)
			}
			if want.Encode() != before {
				t.Fatal("redirect validation mutated the caller's filters")
			}
		})
	}
}

func TestSearchFollowsBrandFilterIntoCategoryPath(t *testing.T) {
	t.Parallel()
	const branded = "/category/sample-1/acme-100/?text=test&from_global=true"
	for _, tc := range []struct {
		name      string
		redirects []string
		allowed   bool
	}{
		{"brand moved into path", []string{branded}, true},
		{"brand kept in path", []string{branded, "/category/sample-2/acme-100/?text=test&from_global=true"}, true},
		{"other brand in path", []string{"/category/sample-1/other-200/?text=test&from_global=true"}, false},
		{"brand ID suffix", []string{"/category/sample-1/other-5100/?text=test&from_global=true"}, false},
		{"category with the brand's ID", []string{"/category/sample-100/?text=test&from_global=true"}, false},
		{"brand dropped after the path", []string{branded, "/category/sample-1/?text=test&from_global=true"}, false},
		{"other filter added", []string{branded + "&delivery=4"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			c := testClient(t, func(r *http.Request) (*http.Response, error) {
				path := requireRequest(t, r)
				calls++
				if calls <= len(tc.redirects) {
					resp := response(nil, http.StatusFound)
					resp.Header.Set("Location", tc.redirects[calls-1])
					return resp, nil
				}
				p := fixturePage(t, "search")
				p.PageInfo.URL, p.PageInfo.PageType = path, "category"
				p.NextPage = path + "&page=2"
				body, err := json.Marshal(p)
				if err != nil {
					t.Fatal(err)
				}
				return response(body, http.StatusOK), nil
			})
			result, err := c.Search(t.Context(), SearchOptions{Query: "test", Page: 1, Filters: url.Values{"brand": {"100"}}}, RequestOptions{})
			if !tc.allowed {
				if err == nil || calls != len(tc.redirects) {
					t.Fatalf("requests=%d result=%+v err=%v", calls, result, err)
				}
				return
			}
			if err != nil || calls != len(tc.redirects)+1 || len(result.Warnings) != 0 {
				t.Fatalf("requests=%d result=%+v err=%v", calls, result, err)
			}
		})
	}
}
