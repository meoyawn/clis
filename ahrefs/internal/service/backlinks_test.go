package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type siteFixture struct {
	refdomains [][]any // domain, DR, traffic, links, dofollow links, first seen
	examples   [][]any // domain, URL, title, anchor, dofollow, first seen
	restricted bool
}

// Serves Site Explorer's referring domains and one-link-per-domain backlinks
// for synthetic sites, paging by the request's size and offset.
func serveSites(t *testing.T, sites map[string]siteFixture, requests *[]string) *http.Client {
	t.Helper()
	httpClient := &http.Client{}
	routeTo(t, httpClient, func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Aggregation string `json:"aggregation"`
			SeParams    struct {
				Target string `json:"target"`
			} `json:"se_params"`
			Params struct {
				Size   int   `json:"size"`
				Offset int   `json:"offset"`
				Shape  []any `json:"shape"`
			} `json:"params"`
		}
		var raw []byte
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v4/seRefdomains":
			raw, _ = io.ReadAll(r.Body)
		case r.Method == http.MethodGet && r.URL.Path == "/v4/seBacklinks":
			raw = []byte(r.URL.Query().Get("input"))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			return
		}
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Error(err)
		}
		domain := strings.TrimSuffix(input.SeParams.Target, "/")
		*requests = append(*requests, fmt.Sprintf("%s %s %d+%d", strings.TrimPrefix(r.URL.Path, "/v4/"), domain, input.Params.Offset, input.Params.Size))
		site := sites[domain]
		w.Header().Set("Content-Type", "application/json")
		if site.restricted {
			_, _ = io.WriteString(w, `["Error","SeDomainIsNotVerified"]`)
			return
		}
		rows := site.refdomains
		if r.URL.Path == "/v4/seBacklinks" {
			if input.Aggregation != "OneLinkPerDomain" {
				t.Errorf("backlinks aggregation %q", input.Aggregation)
			}
			rows = site.examples
		}
		if want := map[string]int{"/v4/seRefdomains": 6, "/v4/seBacklinks": 7}[r.URL.Path]; len(input.Params.Shape) != want {
			t.Errorf("%s shape has %d fields", r.URL.Path, len(input.Params.Shape))
		}
		end := min(input.Params.Offset+input.Params.Size, len(rows))
		page := rows[min(input.Params.Offset, end):end]
		data := map[string]any{"count": len(page), "rows": page, "stats": map[string]any{"total": fmt.Sprint(len(site.refdomains))}}
		var body any = data
		if r.URL.Path == "/v4/seBacklinks" {
			body = map[string]any{"data": data, "signedEnvironment": "synthetic"}
		}
		_ = json.NewEncoder(w).Encode([]any{"Ok", body})
	})
	return httpClient
}

func TestOverviewCombinesRatingLinksAndOrganicMetrics(t *testing.T) {
	httpClient := &http.Client{}
	var paths []string
	routeTo(t, httpClient, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if !strings.Contains(r.URL.Query().Get("input"), `"url":"example.test/"`) {
			t.Errorf("wrong target: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v4/seGetDomainRating":
			_, _ = io.WriteString(w, `["Ok",{"ahrefsRank":{"value":3075825},"domainRating":{"value":33.0}}]`)
		case "/v4/seBacklinksStats":
			_, _ = io.WriteString(w, `["Ok",{"backlinks":{"current":{"value":0},"all_time":88415},"refdomains":{"current":{"value":997},"all_time":2621}}]`)
		case "/v4/seGetMetrics":
			_, _ = io.WriteString(w, `["Ok",{"organic":{"traffic":{"value":30},"keywords":{"value":null}},"paid":{}}]`)
		}
	})
	o, err := NewClient(httpClient).Overview(t.Context(), "example.test")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(o)
	want := `{"domain":"example.test","domain_rating":33,"ahrefs_rank":3075825,"referring_domains":997,"referring_domains_all_time":2621,"backlinks":0,"backlinks_all_time":88415,"organic_traffic":30,"organic_keywords":null}`
	if string(got) != want || len(paths) != 3 {
		t.Fatalf("overview = %s; requests %v", got, paths)
	}
}

func TestReferringDomainsJoinExamplesAcrossPages(t *testing.T) {
	sites := map[string]siteFixture{"example.test": {
		refdomains: [][]any{
			{"a.test", 90.0, "500", "3", "1", "2024-01-02T00:00:00Z"},
			{"b.test", 40.0, "0", "1", "0", "2025-05-06T00:00:00Z"},
			{"c.test", nil, nil, "2", "2", nil},
		},
		examples: [][]any{
			{"a.test", "https://a.test/best-hosts", "Best hosts", "Example", true, "2024-01-02T00:00:00Z", "https://example.test/"},
			{"b.test", "https://b.test/forum", nil, "", false, nil, "https://example.test/i/abc"},
			{"c.test", "https://c.test/", "", "x", true, nil, "https://example.test/pricing/"},
		},
	}}
	var requests []string
	client := NewClient(serveSites(t, sites, &requests))
	result, err := client.ReferringDomains(t.Context(), ReferringDomainOptions{Domain: "example.test", Limit: 2, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 3 || len(result.Rows) != 3 || result.NextOffset != nil || len(requests) != 4 {
		t.Fatalf("result = %+v; requests %v", result, requests)
	}
	b := result.Rows[1]
	if b.Domain != "b.test" || *b.DofollowLinks != 0 || *b.Traffic != 0 || b.Example == nil || b.Example.Title != "" || b.Example.Dofollow || b.Example.URL != "https://b.test/forum" || b.Example.Target != "https://example.test/i/abc" {
		t.Fatalf("row b = %+v %+v", b, b.Example)
	}
	if c := result.Rows[2]; c.DomainRating != nil || c.FirstSeen != nil || c.Example == nil || !c.Example.Dofollow {
		t.Fatalf("row c = %+v", c)
	}

	requests = nil
	page, err := client.ReferringDomains(t.Context(), ReferringDomainOptions{Domain: "example.test", Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || page.Rows[0].Domain != "b.test" || page.NextOffset == nil || *page.NextOffset != 2 || len(requests) != 2 {
		t.Fatalf("page = %+v; requests %v", page, requests)
	}
}

func TestLinkIntersectListsCompetitorDomainsMissingFromTarget(t *testing.T) {
	row := func(domain string, dr float64) []any { return []any{domain, dr, "10", "1", "1", nil} }
	example := func(domain string) []any {
		return []any{domain, "https://" + domain + "/list", "List", "", true, nil, "https://rival.test/"}
	}
	sites := map[string]siteFixture{
		"target.test": {refdomains: [][]any{row("shared.test", 70)}, examples: [][]any{example("shared.test")}},
		"one.test": {
			refdomains: [][]any{row("shared.test", 70), row("two.test", 60), row("high.test", 80), row("both.test", 20), row("deep.test", 10)},
			examples:   [][]any{example("shared.test"), example("two.test"), example("high.test"), example("both.test"), example("deep.test")},
		},
		"two.test": {refdomains: [][]any{row("both.test", 20)}, examples: [][]any{example("both.test")}},
	}
	var requests []string
	result, err := NewClient(serveSites(t, sites, &requests)).LinkIntersect(t.Context(), LinkIntersectOptions{Target: "target.test", Competitors: []string{"one.test", "two.test"}, Limit: 4})
	if err != nil {
		t.Fatal(err)
	}
	var domains []string
	for _, r := range result.Rows {
		domains = append(domains, fmt.Sprintf("%s:%d", r.Domain, len(r.Links)))
	}
	// shared.test already links to the target; two.test is a competitor; deep.test is past the limit.
	if strings.Join(domains, ",") != "both.test:2,high.test:1" {
		t.Fatalf("rows = %v", domains)
	}
	if result.Rows[0].Links[1].Competitor != "two.test" || result.Rows[0].Links[1].Example.URL != "https://both.test/list" {
		t.Fatalf("links = %+v", result.Rows[0].Links)
	}
	if result.Target.ReferringDomains != 1 || result.Competitors[0].ReferringDomains != 5 || result.Competitors[0].Read != 4 {
		t.Fatalf("scans = %+v %+v", result.Target, result.Competitors)
	}
	if strings.Contains(strings.Join(requests, ","), "seBacklinks target.test") {
		t.Fatalf("target examples were read: %v", requests)
	}
}

func TestLinkIntersectStopsAtUnverifiedCompetitor(t *testing.T) {
	sites := map[string]siteFixture{
		"target.test": {refdomains: [][]any{}, examples: [][]any{}},
		"rival.test":  {restricted: true},
		"later.test":  {refdomains: [][]any{}, examples: [][]any{}},
	}
	var requests []string
	result, err := NewClient(serveSites(t, sites, &requests)).LinkIntersect(t.Context(), LinkIntersectOptions{Target: "target.test", Competitors: []string{"rival.test", "later.test"}, Limit: 10})
	if err == nil || result != nil || !strings.Contains(err.Error(), "rival.test") || !strings.Contains(err.Error(), "domain is not verified") {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if len(requests) != 2 {
		t.Fatalf("requests after refusal: %v", requests)
	}
}

func TestBacklinksPageThroughEveryLinkWithItsTarget(t *testing.T) {
	links := [][]any{
		{"https://a.test/post", "Post", "a.test", 70.0, "https://example.test/i/abc", "Example", true, "2024-01-02T00:00:00Z"},
		{"https://b.test/", nil, "b.test", nil, "https://example.test/", "", false, nil},
		{"https://c.test/rss", "", "c.test", 5.0, "https://feeds.example.test/rss/abc/audio.rss", "feed", false, nil},
	}
	httpClient := &http.Client{}
	var offsets []int
	routeTo(t, httpClient, func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Aggregation string `json:"aggregation"`
			Params      struct {
				Size   int `json:"size"`
				Offset int `json:"offset"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(r.URL.Query().Get("input")), &input); err != nil || r.URL.Path != "/v4/seBacklinks" || input.Aggregation != "AllLinks" {
			t.Errorf("unexpected request %s %+v %v", r.URL.Path, input, err)
		}
		offsets = append(offsets, input.Params.Offset)
		end := min(input.Params.Offset+input.Params.Size, len(links))
		_ = json.NewEncoder(w).Encode([]any{"Ok", map[string]any{"data": map[string]any{"count": end - input.Params.Offset, "rows": links[input.Params.Offset:end], "stats": map[string]any{"total": "3", "partial": false}}}})
	})
	result, err := NewClient(httpClient).Backlinks(t.Context(), BacklinkOptions{Domain: "example.test", Limit: 2, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 3 || len(result.Rows) != 3 || result.NextOffset != nil || fmt.Sprint(offsets) != "[0 2]" {
		t.Fatalf("result = %+v; offsets %v", result, offsets)
	}
	if b := result.Rows[1]; b.Target != "https://example.test/" || b.Title != "" || b.DomainRating != nil || b.Dofollow {
		t.Fatalf("row = %+v", b)
	}
	if c := result.Rows[2]; c.Target != "https://feeds.example.test/rss/abc/audio.rss" || *c.DomainRating != 5 {
		t.Fatalf("row = %+v", c)
	}
}
