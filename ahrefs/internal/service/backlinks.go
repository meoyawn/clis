package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Site Explorer reads cover a bare domain with all its subdomains over http
// and https, matching the web client's default "Subdomains" mode.

const maxReferringPage = 1000

func ValidateDomain(domain string) error {
	if !keywordDomainPattern.MatchString(domain) {
		return fmt.Errorf("invalid domain %q; expected a bare hostname", domain)
	}
	return nil
}

func siteTarget(domain string) map[string]any {
	return map[string]any{"target": domain + "/", "mode": "subdomains", "protocol": "both"}
}

func siteArgs(domain string) map[string]any {
	return map[string]any{
		"mode": "subdomains", "protocol": "both", "url": domain + "/", "multiTarget": []any{"Single", siteTarget(domain)},
		"backlinksFilter": nil, "best_links_filter": "showAll", "competitors": []any{},
	}
}

func seParams(domain string) map[string]any {
	return map[string]any{"history_mode": "Live", "target": domain + "/", "mode": "subdomains", "protocol": "both", "multiTarget": []any{"Single", siteTarget(domain)}}
}

type Overview struct {
	Domain                  string   `json:"domain"`
	DomainRating            *float64 `json:"domain_rating"`
	AhrefsRank              *int64   `json:"ahrefs_rank"`
	ReferringDomains        *int64   `json:"referring_domains"`
	ReferringDomainsAllTime *int64   `json:"referring_domains_all_time"`
	Backlinks               *int64   `json:"backlinks"`
	BacklinksAllTime        *int64   `json:"backlinks_all_time"`
	OrganicTraffic          *int64   `json:"organic_traffic"`
	OrganicKeywords         *int64   `json:"organic_keywords"`
}

type metric struct {
	Value json.RawMessage `json:"value"`
}

func (c *Client) Overview(ctx context.Context, domain string) (*Overview, error) {
	if err := ValidateDomain(domain); err != nil {
		return nil, err
	}
	input := map[string]any{"args": siteArgs(domain)}
	var rating struct {
		AhrefsRank   metric `json:"ahrefsRank"`
		DomainRating metric `json:"domainRating"`
	}
	if err := c.get(ctx, "seGetDomainRating", input, &rating); err != nil {
		return nil, err
	}
	var stats struct {
		Backlinks struct {
			Current metric          `json:"current"`
			AllTime json.RawMessage `json:"all_time"`
		} `json:"backlinks"`
		Refdomains struct {
			Current metric          `json:"current"`
			AllTime json.RawMessage `json:"all_time"`
		} `json:"refdomains"`
	}
	if err := c.get(ctx, "seBacklinksStats", input, &stats); err != nil {
		return nil, err
	}
	var metrics struct {
		Organic struct {
			Traffic  metric `json:"traffic"`
			Keywords metric `json:"keywords"`
		} `json:"organic"`
	}
	if err := c.get(ctx, "seGetMetrics", map[string]any{"args": siteArgs(domain), "trafficMode": "adaptive"}, &metrics); err != nil {
		return nil, err
	}
	o := &Overview{Domain: domain}
	var err error
	if o.DomainRating, err = optionalFloat(rating.DomainRating.Value); err != nil {
		return nil, err
	}
	for _, field := range []struct {
		raw json.RawMessage
		out **int64
	}{
		{rating.AhrefsRank.Value, &o.AhrefsRank},
		{stats.Refdomains.Current.Value, &o.ReferringDomains},
		{stats.Refdomains.AllTime, &o.ReferringDomainsAllTime},
		{stats.Backlinks.Current.Value, &o.Backlinks},
		{stats.Backlinks.AllTime, &o.BacklinksAllTime},
		{metrics.Organic.Traffic.Value, &o.OrganicTraffic},
		{metrics.Organic.Keywords.Value, &o.OrganicKeywords},
	} {
		if *field.out, err = optionalInt(field.raw); err != nil {
			return nil, err
		}
	}
	return o, nil
}

type ReferringDomainOptions struct {
	Domain string
	Limit  int
	Offset int
	All    bool
}

func (o ReferringDomainOptions) Validate() error {
	if err := ValidateDomain(o.Domain); err != nil {
		return err
	}
	if o.Limit < 1 || o.Limit > maxReferringPage || o.Offset < 0 {
		return fmt.Errorf("invalid limit %d or offset %d; limit must be 1–%d and offset nonnegative", o.Limit, o.Offset, maxReferringPage)
	}
	return nil
}

type ExampleLink struct {
	URL       string  `json:"url"`
	Title     string  `json:"title"`
	Target    string  `json:"target"`
	Anchor    string  `json:"anchor"`
	Dofollow  bool    `json:"dofollow"`
	FirstSeen *string `json:"first_seen"`
}

type ReferringDomain struct {
	Domain        string       `json:"domain"`
	DomainRating  *float64     `json:"domain_rating"`
	Traffic       *int64       `json:"traffic"`
	Links         *int64       `json:"links"`
	DofollowLinks *int64       `json:"dofollow_links"`
	FirstSeen     *string      `json:"first_seen"`
	Example       *ExampleLink `json:"example"`
}

type ReferringDomainsResult struct {
	Total      int64             `json:"total"`
	Offset     int               `json:"offset"`
	NextOffset *int              `json:"next_offset,omitempty"`
	Rows       []ReferringDomain `json:"rows"`
}

func (c *Client) ReferringDomains(ctx context.Context, o ReferringDomainOptions) (*ReferringDomainsResult, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	maxRows := o.Limit
	if o.All {
		maxRows = math.MaxInt
	}
	return c.collectReferringDomains(ctx, o.Domain, o.Offset, o.Limit, maxRows, true)
}

// Collects referring domains from offset, one server page of pageSize at a
// time, until maxRows rows or the end. Examples come from Ahrefs' "one link per
// domain" backlinks view, read over the same window in the same order and
// joined by domain.
func (c *Client) collectReferringDomains(ctx context.Context, domain string, offset, pageSize, maxRows int, examples bool) (*ReferringDomainsResult, error) {
	result := &ReferringDomainsResult{Offset: offset, Rows: []ReferringDomain{}}
	linked := map[string]*ExampleLink{}
	next := offset
	for {
		size := min(pageSize, maxRows-len(result.Rows))
		rows, total, err := c.refdomainPage(ctx, domain, size, next)
		if err != nil {
			return nil, err
		}
		if examples {
			if err := c.examplePage(ctx, domain, size, next, linked); err != nil {
				return nil, err
			}
		}
		result.Total = total
		result.Rows = append(result.Rows, rows...)
		next += len(rows)
		if int64(next) >= total {
			break
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("referring domains pagination from Ahrefs returned an empty page before total %d", total)
		}
		if len(result.Rows) >= maxRows {
			result.NextOffset = &next
			break
		}
	}
	for i := range result.Rows {
		result.Rows[i].Example = linked[result.Rows[i].Domain]
	}
	return result, nil
}

func agg(kind string, path ...string) []any {
	return []any{"Agg", []any{[]any{kind}, map[string]any{"field": append([]string{"Backlink", "source"}, path...), "modifier": nil}}}
}

func direct(path ...string) []any {
	return []any{"Direct", map[string]any{"field": append([]string{"Backlink", "source"}, path...), "modifier": nil}}
}

var targetURL = []any{"Direct", map[string]any{"field": []string{"Backlink", "target", "url", "URL"}, "modifier": nil}}

func shapeOf(fields ...[]any) []any {
	shape := make([]any, 0, len(fields))
	for _, f := range fields {
		shape = append(shape, map[string]any{"field_name": f, "alias": nil})
	}
	return shape
}

func (c *Client) refdomainPage(ctx context.Context, domain string, size, offset int) ([]ReferringDomain, int64, error) {
	shape := shapeOf(
		agg("Any", "domain name", "root name"),
		agg("Any", "domain", "DR"),
		agg("Any", "domain", "search", "traffic"),
		agg("Count", "link", "id"),
		agg("CountIf", "link", "link info", "is dofollow"),
		direct("group", "crawl", "first seen"),
	)
	orderBy := []any{
		[]any{"Desc", agg("Any", "domain", "DR")},
		[]any{"Desc", agg("Any", "domain", "search", "traffic")},
	}
	input := map[string]any{
		"se_params":         seParams(domain),
		"params":            map[string]any{"size": size, "offset": offset, "order_by": orderBy, "shape": shape},
		"best_links_filter": "showAll",
		"backlinks_params":  map[string]any{"size": 1, "offset": 0, "order_by": nil, "shape": shapeOf(direct("link", "id"))},
	}
	var raw struct {
		Rows  [][]json.RawMessage `json:"rows"`
		Stats struct {
			Total json.RawMessage `json:"total"`
		} `json:"stats"`
	}
	if err := c.post(ctx, "seRefdomains", "/site-explorer/refdomains", input, &raw); err != nil {
		return nil, 0, err
	}
	total, err := optionalInt(raw.Stats.Total)
	if err != nil || total == nil {
		return nil, 0, fmt.Errorf("referring domains from Ahrefs have no total")
	}
	rows := make([]ReferringDomain, 0, len(raw.Rows))
	for _, cells := range raw.Rows {
		if len(cells) != 6 {
			return nil, 0, fmt.Errorf("referring domain row from Ahrefs has %d cells; expected 6", len(cells))
		}
		var row ReferringDomain
		if err := json.Unmarshal(cells[0], &row.Domain); err != nil || row.Domain == "" {
			return nil, 0, fmt.Errorf("referring domain row from Ahrefs has no domain")
		}
		if row.DomainRating, err = optionalFloat(cells[1]); err != nil {
			return nil, 0, err
		}
		if row.Traffic, err = optionalInt(cells[2]); err != nil {
			return nil, 0, err
		}
		if row.Links, err = optionalInt(cells[3]); err != nil {
			return nil, 0, err
		}
		if row.DofollowLinks, err = optionalInt(cells[4]); err != nil {
			return nil, 0, err
		}
		if row.FirstSeen, err = optionalString(cells[5]); err != nil {
			return nil, 0, err
		}
		rows = append(rows, row)
	}
	return rows, *total, nil
}

func (c *Client) examplePage(ctx context.Context, domain string, size, offset int, into map[string]*ExampleLink) error {
	shape := shapeOf(
		direct("domain name", "root name"),
		direct("page", "url", "URL"),
		direct("page", "page", "title"),
		direct("link", "link info", "anchor"),
		direct("link", "link info", "is dofollow"),
		direct("link", "link crawl", "first seen"),
		targetURL,
	)
	orderBy := []any{
		[]any{"Desc", direct("domain", "DR")},
		[]any{"Desc", direct("domain", "search", "traffic")},
	}
	input := map[string]any{
		"aggregation":       "OneLinkPerDomain",
		"se_params":         seParams(domain),
		"params":            map[string]any{"size": size, "offset": offset, "order_by": orderBy, "shape": shape},
		"best_links_filter": "showAll",
	}
	var raw struct {
		Data struct {
			Rows [][]json.RawMessage `json:"rows"`
		} `json:"data"`
	}
	if err := c.get(ctx, "seBacklinks", input, &raw); err != nil {
		return err
	}
	for _, cells := range raw.Data.Rows {
		if len(cells) != 7 {
			return fmt.Errorf("backlink row from Ahrefs has %d cells; expected 7", len(cells))
		}
		var root string
		link := &ExampleLink{}
		if json.Unmarshal(cells[0], &root) != nil || json.Unmarshal(cells[1], &link.URL) != nil || json.Unmarshal(cells[6], &link.Target) != nil || root == "" || link.URL == "" || link.Target == "" {
			return fmt.Errorf("backlink row from Ahrefs has no domain, URL or target")
		}
		for i, out := range []*string{&link.Title, &link.Anchor} {
			value, err := optionalString(cells[2+i])
			if err != nil {
				return err
			}
			if value != nil {
				*out = *value
			}
		}
		if err := json.Unmarshal(cells[4], &link.Dofollow); err != nil {
			return fmt.Errorf("backlink row from Ahrefs has an invalid dofollow flag")
		}
		var err error
		if link.FirstSeen, err = optionalString(cells[5]); err != nil {
			return err
		}
		into[root] = link
	}
	return nil
}

type LinkIntersectOptions struct {
	Target      string
	Competitors []string
	Limit       int
}

func (o LinkIntersectOptions) Validate() error {
	if err := ValidateDomain(o.Target); err != nil {
		return err
	}
	if len(o.Competitors) == 0 || len(o.Competitors) > 10 {
		return fmt.Errorf("link-intersect expects 1–10 competitors; got %d", len(o.Competitors))
	}
	seen := map[string]bool{o.Target: true}
	for _, competitor := range o.Competitors {
		if err := ValidateDomain(competitor); err != nil {
			return err
		}
		if seen[competitor] {
			return fmt.Errorf("duplicate site %q in link-intersect", competitor)
		}
		seen[competitor] = true
	}
	if o.Limit < 1 || o.Limit > 100000 {
		return fmt.Errorf("invalid limit %d; expected 1–100000 referring domains per competitor", o.Limit)
	}
	return nil
}

type CompetitorLink struct {
	Competitor string       `json:"competitor"`
	Example    *ExampleLink `json:"example"`
}

type IntersectDomain struct {
	Domain       string           `json:"domain"`
	DomainRating *float64         `json:"domain_rating"`
	Traffic      *int64           `json:"traffic"`
	Links        []CompetitorLink `json:"links"`
}

type SiteScan struct {
	Domain           string `json:"domain"`
	ReferringDomains int64  `json:"referring_domains"`
	Read             int    `json:"read"`
}

type LinkIntersectResult struct {
	Target      SiteScan          `json:"target"`
	Competitors []SiteScan        `json:"competitors"`
	Rows        []IntersectDomain `json:"rows"`
}

// Link intersect from Site Explorer's referring domains: the target's are read
// completely, each competitor's highest-DR ones up to the limit. Rows are
// domains linking to at least one competitor and not to the target, most
// competitors first, then by DR.
func (c *Client) LinkIntersect(ctx context.Context, o LinkIntersectOptions) (*LinkIntersectResult, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	target, err := c.collectReferringDomains(ctx, o.Target, 0, maxReferringPage, math.MaxInt, false)
	if err != nil {
		return nil, err
	}
	result := &LinkIntersectResult{Target: SiteScan{Domain: o.Target, ReferringDomains: target.Total, Read: len(target.Rows)}, Rows: []IntersectDomain{}}
	excluded := map[string]bool{o.Target: true}
	for _, row := range target.Rows {
		excluded[row.Domain] = true
	}
	for _, competitor := range o.Competitors {
		excluded[competitor] = true
	}
	byDomain := map[string]*IntersectDomain{}
	for _, competitor := range o.Competitors {
		scan, err := c.collectReferringDomains(ctx, competitor, 0, min(o.Limit, maxReferringPage), o.Limit, true)
		if err != nil {
			return nil, fmt.Errorf("competitor %s: %w", competitor, err)
		}
		result.Competitors = append(result.Competitors, SiteScan{Domain: competitor, ReferringDomains: scan.Total, Read: len(scan.Rows)})
		for _, row := range scan.Rows {
			if excluded[row.Domain] {
				continue
			}
			entry := byDomain[row.Domain]
			if entry == nil {
				entry = &IntersectDomain{Domain: row.Domain, DomainRating: row.DomainRating, Traffic: row.Traffic}
				byDomain[row.Domain] = entry
			}
			entry.Links = append(entry.Links, CompetitorLink{Competitor: competitor, Example: row.Example})
		}
	}
	for _, entry := range byDomain {
		result.Rows = append(result.Rows, *entry)
	}
	rating := func(d IntersectDomain) float64 {
		if d.DomainRating == nil {
			return -1
		}
		return *d.DomainRating
	}
	slices.SortFunc(result.Rows, func(a, b IntersectDomain) int {
		return cmp.Or(cmp.Compare(len(b.Links), len(a.Links)), cmp.Compare(rating(b), rating(a)), strings.Compare(a.Domain, b.Domain))
	})
	return result, nil
}

// Ahrefs encodes 64-bit integers as JSON strings and other numbers natively.
func optionalInt(raw json.RawMessage) (*int64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid integer %q from Ahrefs", text)
		}
		return &n, nil
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
		return nil, fmt.Errorf("invalid integer from Ahrefs")
	}
	n := int64(f)
	return &n, nil
}

func optionalFloat(raw json.RawMessage) (*float64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid number %q from Ahrefs", text)
		}
		return &f, nil
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("invalid number from Ahrefs")
	}
	return &f, nil
}

func optionalString(raw json.RawMessage) (*string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil, fmt.Errorf("invalid text from Ahrefs")
	}
	return &text, nil
}

type BacklinkOptions struct {
	Domain string
	Limit  int
	Offset int
	All    bool
}

func (o BacklinkOptions) Validate() error {
	return ReferringDomainOptions{Domain: o.Domain, Limit: o.Limit, Offset: o.Offset}.Validate()
}

type Backlink struct {
	URL          string   `json:"url"`
	Title        string   `json:"title"`
	Domain       string   `json:"domain"`
	DomainRating *float64 `json:"domain_rating"`
	Target       string   `json:"target"`
	Anchor       string   `json:"anchor"`
	Dofollow     bool     `json:"dofollow"`
	FirstSeen    *string  `json:"first_seen"`
}

type BacklinksResult struct {
	Total      int64      `json:"total"`
	Offset     int        `json:"offset"`
	NextOffset *int       `json:"next_offset,omitempty"`
	Rows       []Backlink `json:"rows"`
}

// Every live backlink ("All links" grouping), highest-DR linking domains first.
func (c *Client) Backlinks(ctx context.Context, o BacklinkOptions) (*BacklinksResult, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	shape := shapeOf(
		direct("page", "url", "URL"),
		direct("page", "page", "title"),
		direct("domain name", "root name"),
		direct("domain", "DR"),
		targetURL,
		direct("link", "link info", "anchor"),
		direct("link", "link info", "is dofollow"),
		direct("link", "link crawl", "first seen"),
	)
	orderBy := []any{
		[]any{"Desc", direct("domain", "DR")},
		[]any{"Desc", direct("page", "search", "traffic")},
	}
	result := &BacklinksResult{Offset: o.Offset, Rows: []Backlink{}}
	next := o.Offset
	for {
		input := map[string]any{
			"aggregation":       "AllLinks",
			"se_params":         seParams(o.Domain),
			"params":            map[string]any{"size": o.Limit, "offset": next, "order_by": orderBy, "shape": shape},
			"best_links_filter": "showAll",
		}
		var raw struct {
			Data struct {
				Rows  [][]json.RawMessage `json:"rows"`
				Stats struct {
					Total json.RawMessage `json:"total"`
				} `json:"stats"`
			} `json:"data"`
		}
		if err := c.get(ctx, "seBacklinks", input, &raw); err != nil {
			return nil, err
		}
		total, err := optionalInt(raw.Data.Stats.Total)
		if err != nil || total == nil {
			return nil, fmt.Errorf("backlinks from Ahrefs have no total")
		}
		result.Total = *total
		for _, cells := range raw.Data.Rows {
			if len(cells) != 8 {
				return nil, fmt.Errorf("backlink row from Ahrefs has %d cells; expected 8", len(cells))
			}
			var link Backlink
			if json.Unmarshal(cells[0], &link.URL) != nil || json.Unmarshal(cells[2], &link.Domain) != nil || json.Unmarshal(cells[4], &link.Target) != nil || link.URL == "" || link.Target == "" {
				return nil, fmt.Errorf("backlink row from Ahrefs has no source or target URL")
			}
			for _, field := range []struct {
				raw json.RawMessage
				out *string
			}{{cells[1], &link.Title}, {cells[5], &link.Anchor}} {
				value, err := optionalString(field.raw)
				if err != nil {
					return nil, err
				}
				if value != nil {
					*field.out = *value
				}
			}
			if link.DomainRating, err = optionalFloat(cells[3]); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(cells[6], &link.Dofollow); err != nil {
				return nil, fmt.Errorf("backlink row from Ahrefs has an invalid dofollow flag")
			}
			if link.FirstSeen, err = optionalString(cells[7]); err != nil {
				return nil, err
			}
			result.Rows = append(result.Rows, link)
		}
		next += len(raw.Data.Rows)
		if int64(next) >= *total {
			return result, nil
		}
		if len(raw.Data.Rows) == 0 {
			return nil, fmt.Errorf("backlinks pagination from Ahrefs returned an empty page before total %d", *total)
		}
		if !o.All {
			result.NextOffset = &next
			return result, nil
		}
	}
}
