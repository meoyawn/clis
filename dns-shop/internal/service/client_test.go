package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/meoyawn/clis/dns-shop/internal/domain"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testClient(srv *httptest.Server) *Client {
	return &Client{http: srv.Client(), origin: srv.URL, session: Session{UserAgent: BrowserUserAgent}}
}

// The storefront redirects a bare query to its category and drops the sort,
// page and filters; prices arrive only from the product-buy POST.
func TestSearchRestoresDroppedParamsAndMergesPrices(t *testing.T) {
	var pages []url.Values
	var buy url.Values
	var csrf string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/":
			q := r.URL.Query()
			pages = append(pages, q)
			if q.Get("category") == "" {
				http.Redirect(w, r, "/search/?"+url.Values{"q": {q.Get("q")}, "category": {"17a8a26516404e77"}}.Encode(), http.StatusFound)
				return
			}
			_, _ = w.Write(fixture(t, "search.html"))
		case "/ajax-state/product-buy/":
			_ = r.ParseForm()
			buy, csrf = r.PostForm, r.Header.Get("X-CSRF-Token")
			_, _ = w.Write([]byte(`{"result":true,"data":{"states":[
				{"id":"as-EIa6ho","data":{"price":{"current":199,"previous":249}}},
				{"id":"as-nMLirI","data":{"price":{"current":160}}}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	o := Options{Page: 2, Limit: 1, Sort: mustSort(t, "price-asc"), Filters: url.Values{"brand": {"aceline", "dexp"}}}
	r, err := testClient(srv).Search(context.Background(), "кабель micro usb", o)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 {
		t.Fatalf("page requests=%d, want redirect target plus one re-request", len(pages))
	}
	final := pages[2]
	if final.Get("order") != "price-asc" || final.Get("p") != "2" || final.Get("brand") != "aceline-dexp" || final.Get("category") != "17a8a26516404e77" {
		t.Fatalf("re-request lost parameters: %v", final)
	}
	var payload struct {
		Hash       string      `json:"hash"`
		Containers []container `json:"containers"`
	}
	if err = json.Unmarshal([]byte(buy.Get("data")), &payload); err != nil || payload.Hash != "0123456789abcdef" || len(payload.Containers) != 2 || csrf != "synthetic-csrf-token" {
		t.Fatalf("price request payload=%q csrf=%q", buy.Get("data"), csrf)
	}
	if r.Total == nil || *r.Total != 424 || r.Category != "Кабели для мобильных устройств" || !r.HasMore || r.PageSize != 2 || len(r.Products) != 1 {
		t.Fatalf("result=%+v", r)
	}
	p := r.Products[0]
	if p.Code != "9086540" || p.Price == nil || *p.Price != 160 || p.OldPrice != nil || p.Rating == nil || *p.Rating != 4.83 || p.ReviewCount == nil || *p.ReviewCount != 660 {
		t.Fatalf("first product=%+v", p)
	}
	if !strings.HasPrefix(p.URL, srv.URL+"/product/") || p.Title != "Кабель Aceline micro USB-B - USB Type-A белый" || len(p.Images) != 1 || len(p.Characteristics) == 0 {
		t.Fatalf("card fields=%+v", p)
	}
}

// Some queries open the category's own page, which also drops the query.
func TestSearchKeepsQueryAfterCatalogRedirect(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options Options
		pages   int
	}{
		{"plain", Options{Page: 1}, 1},
		{"sort", Options{Page: 1, Sort: mustSort(t, "opinion")}, 2},
		{"filters", Options{Page: 1, IncludeFilters: true}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var searches []url.Values
			var filters url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/search/":
					q := r.URL.Query()
					searches = append(searches, q)
					if q.Get("category") == "" {
						http.Redirect(w, r, "/catalog/17a8a26516404e77/kabeli/?order=popular", http.StatusFound)
						return
					}
					_, _ = w.Write(fixture(t, "search.html"))
				case "/catalog/17a8a26516404e77/kabeli/":
					_, _ = w.Write(fixture(t, "search.html"))
				case "/catalog/search/filters/":
					filters = r.URL.Query()
					http.NotFound(w, r)
				default:
					_, _ = w.Write([]byte(`{"result":true,"data":{"states":[]}}`))
				}
			}))
			defer srv.Close()
			_, err := testClient(srv).Search(context.Background(), "кабель", tc.options)
			if (err != nil) != tc.options.IncludeFilters {
				t.Fatal(err)
			}
			if len(searches) != tc.pages {
				t.Fatalf("searches=%v", searches)
			}
			final := searches[len(searches)-1]
			if tc.pages == 2 && (final.Get("q") != "кабель" || final.Get("category") != "17a8a26516404e77" || final.Get("order") != tc.options.Sort.String()) {
				t.Fatalf("re-request lost parameters: %v", final)
			}
			if tc.options.IncludeFilters && (filters.Get("q") != "кабель" || filters.Get("category") != "17a8a26516404e77") {
				t.Fatalf("filters request lost the category: %v", filters)
			}
		})
	}
}

func TestSearchKeepsCrossedOutPriceAndShortenedReviewCount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"result":true,"data":{"states":[{"id":"as-EIa6ho","data":{"price":{"current":199,"previous":249}}}]}}`))
			return
		}
		_, _ = w.Write(bytes.Replace(fixture(t, "search.html"), []byte("660 отзывов"), []byte("2.7k отзывов"), 1))
	}))
	defer srv.Close()
	r, err := testClient(srv).Search(context.Background(), "кабель", Options{Page: 1, Category: "17a8a26516404e77"})
	if err != nil {
		t.Fatal(err)
	}
	second := r.Products[1]
	if r.Products[0].Price != nil || second.Code != "9086545" || second.OldPrice == nil || *second.OldPrice != 249 || *second.Price != 199 {
		t.Fatalf("products=%+v", r.Products)
	}
	if n := r.Products[0].ReviewCount; n == nil || *n != 2700 {
		t.Fatalf("shortened review count=%v", n)
	}
}

func TestDetailsCombinesCharacteristicsAndMicrodata(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch {
		case strings.HasPrefix(r.URL.Path, "/product/characteristics/"):
			_, _ = w.Write(fixture(t, "characteristics.json"))
		case r.URL.Path == "/pwa/pwa/get-product/" && r.URL.Query().Get("id") == "ec2cd41a-774d-4160-8007-16571c119831":
			// Only this response has "Макс. ток"; only the page fragment has "Заводские данные".
			_, _ = w.Write([]byte(`{"result":true,"data":{"characteristics":{"Общие параметры":[{"title":"Тип","value":"кабель"}],"Дополнительно":[{"title":"Макс. ток","value":"2 А"}]}}}`))
		case r.URL.Path == "/product/microdata/ec2cd41a-774d-4160-8007-16571c119831/":
			_, _ = w.Write(fixture(t, "microdata.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	d, err := testClient(srv).Details(context.Background(), srv.URL+"/product/ec2cd41a774d1983/kabel-aceline-micro-usb-b-usb-type-a-belyj/")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 3 || d.HTTPRequests != 3 {
		t.Fatalf("paths=%v", paths)
	}
	if d.Code != "9086540" || d.Brand != "Aceline" || d.Price == nil || *d.Price != 160 || d.Availability != "InStock" || len(d.Images) != 3 || d.Description == "" {
		t.Fatalf("details=%+v", d.Product)
	}
	full := []domain.Characteristic{{Group: "Общие параметры", Name: "Тип", Value: "кабель"}, {Group: "Дополнительно", Name: "Макс. ток", Value: "2 А"}}
	country := domain.Characteristic{Group: "Заводские данные", Name: "Страна-производитель", Value: "Китай"}
	if n := len(d.Characteristics) - len(full); n < 1 || !slices.Equal(d.Characteristics[n:], full) || !slices.Contains(d.Characteristics[:n], country) {
		t.Fatalf("characteristics=%+v", d.Characteristics)
	}
	for _, c := range d.Characteristics[:len(d.Characteristics)-len(full)] {
		if c.Group != country.Group {
			t.Fatalf("repeated fragment specification %+v", c)
		}
	}
}

func TestReviewsFiltersByRatingAndKeepsFollowUps(t *testing.T) {
	const productPath = "/product/ec2cd41a774d1983/kabel-aceline-micro-usb-b-usb-type-a-belyj/"
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/product/characteristics/"):
			_, _ = w.Write(fixture(t, "characteristics.json"))
		case r.URL.Path == "/v1/opinion/get-product-opinions":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			form = r.MultipartForm.Value
			// The site pins a review and repeats it in the list.
			pinned := `{"id":"a","rating":1,"insertStamp":"2026-01-05T18:07:43","period":"Более года","plus":"<p>Дёшево</p>","minus":"","comment":"","characteristicGrades":[{"title":"Мощность","value":2}],"votes":{"positive":3,"negative":1},"additions":[{"insertStamp":"2026-05-15 15:07:13.1 +0000 UTC","text":"Сломался\r\nчерез год"}]}`
			_, _ = w.Write([]byte(`{"message":"","data":{"filtersCount":{"grades":[{"grade":1,"count":12},{"grade":5,"count":300}]},"characteristicGrades":[{"title":"Мощность","value":4.6}],"totalCount":21,"opinions":[` + pinned + `,` + pinned + `,{"id":"b","rating":2,"insertStamp":"2026-02-01T00:00:00"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := testClient(srv)
	c.api = srv.URL
	c.session.Cookies = []SavedCookie{{Name: "current_path", Value: url.QueryEscape(`{"city":"55506b55-0565-11df-9cf0-00151716f9f5","cityName":"Казань"}`)}}
	r, err := c.Reviews(context.Background(), srv.URL+productPath, ReviewOptions{Page: 2, Sort: domain.ReviewsByPopular(), Ratings: []int{1, 2}})
	if err != nil {
		t.Fatal(err)
	}
	if form.Get("objectId") != "ec2cd41a-774d-4160-8007-16571c119831" || form.Get("cityId") != "55506b55-0565-11df-9cf0-00151716f9f5" || form.Get("offset") != "10" || form.Get("sort") != "2" || !slices.Equal(form["grades[]"], []string{"1", "2"}) {
		t.Fatalf("form=%v", form)
	}
	if r.Total != 21 || !r.HasMore || r.RatingCounts["5"] != 300 || r.Grades["Мощность"] != 4.6 || len(r.Reviews) != 2 {
		t.Fatalf("reviews=%+v", r)
	}
	first := r.Reviews[0]
	if first.Date != "2026-01-05" || first.Pros != "Дёшево" || first.UsedFor != "Более года" || first.Grades["Мощность"] != 2 || first.Helpful != 3 ||
		!slices.Equal(first.Additions, []domain.ReviewAddition{{Date: "2026-05-15", Text: "Сломался через год"}}) {
		t.Fatalf("first review=%+v", first)
	}
}

func TestProtectionStopsAfterOneRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{{"unauthorized", 401, "<html>qrator</html>"}, {"challenge", 200, `<script src="/__qrator/qauth_utm_v2.js"></script>`}} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := testClient(srv).Search(context.Background(), "кабель", Options{Page: 1})
			var blocked *BlockedError
			if !errors.As(err, &blocked) || !strings.HasPrefix(blocked.URL, srv.URL+"/search/") || requests != 1 {
				t.Fatalf("err=%v requests=%d", err, requests)
			}
		})
	}
}

func TestSessionStaysPrivateAndRejectsAccountCookies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "session.json")
	s := Session{UserAgent: BrowserUserAgent, ImportedAt: time.Now(), Profile: "Default", Cookies: []SavedCookie{{Name: "qrator_jsid2", Value: "synthetic-secret", Domain: ".dns-shop.ru", Path: "/"}}}
	if err := SaveSession(path, s); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("stat=%v err=%v", info, err)
	}
	if restored, err := LoadSession(path); err != nil || len(restored.Cookies) != 1 {
		t.Fatalf("round trip=%+v err=%v", restored, err)
	}
	s.Cookies[0].Name = "auth_access_token"
	if err := SaveSession(path, s); err == nil {
		t.Fatal("account cookie was saved")
	}
}

func TestRequireCityReadsSignedCityCookie(t *testing.T) {
	// Synthetic Yii-signed value with the structure the storefront sets.
	signed := "deadbeef" + url.QueryEscape(`a:2:{i:0;s:12:"current_path";i:1;s:96:"{"city":"55506b55-0565-11df-9cf0-00151716f9f5","cityName":"Казань","method":"manual"}";}`)
	s := Session{Cookies: []SavedCookie{{Name: "current_path", Value: signed}, {Name: "city_path", Value: "kazan"}}}
	if got := SessionCity(s); got.Name != "Казань" || got.Slug != "kazan" {
		t.Fatalf("city=%+v", got)
	}
	if err := RequireCity(s, "kazan"); err != nil {
		t.Fatal(err)
	}
	if err := RequireCity(s, "moscow"); err == nil || !strings.Contains(err.Error(), "auth login") {
		t.Fatalf("mismatched city err=%v", err)
	}
	// The unsigned slug alone does not select the city on the server.
	if err := RequireCity(Session{Cookies: s.Cookies[1:]}, "kazan"); err == nil {
		t.Fatal("accepted a session without the signed city cookie")
	}
}

func TestSaveLoginKeepsOnlyAnonymousCookiesAndRejectsUnfinishedCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "session.json")
	protection := &http.Cookie{Name: "qrator_jsid2", Value: "synthetic", Domain: ".dns-shop.ru", Path: "/", Expires: time.Now().Add(time.Hour)}
	account := &http.Cookie{Name: "auth_access_token", Value: "synthetic", Domain: ".dns-shop.ru", Path: "/"}
	if err := SaveLogin(path, "engine", []*http.Cookie{protection, account}); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSession(path)
	if err != nil || s.UserAgent != "engine" || len(s.Cookies) != 1 || s.Cookies[0].Name != "qrator_jsid2" {
		t.Fatalf("session=%+v err=%v", s, err)
	}
	expired := *protection
	expired.Expires = time.Now().Add(-time.Hour)
	for _, cookies := range [][]*http.Cookie{nil, {account}, {&expired}} {
		if err := SaveLogin(path, "other", cookies); err == nil {
			t.Fatalf("saved an unfinished check: %v", cookies)
		}
	}
	if s, err = LoadSession(path); err != nil || s.UserAgent != "engine" {
		t.Fatalf("unfinished check replaced the session: %+v err=%v", s, err)
	}
}

func TestRenewProtectionKeepsCityCookiesAndRejectsPrivateCookies(t *testing.T) {
	now := time.Now().UTC()
	past := now.Add(-time.Minute)
	future := now.Add(15 * time.Minute)
	imported := now.Add(-time.Hour)
	signed := "deadbeef" + url.QueryEscape(`a:2:{i:0;s:12:"current_path";i:1;s:96:"{\"city\":\"55506b55-0565-11df-9cf0-00151716f9f5\",\"cityName\":\"Казань\",\"method\":\"manual\"}";}`)
	s := Session{
		UserAgent: "saved-agent", ImportedAt: imported, Profile: "Default",
		Cookies: []SavedCookie{
			{Name: "current_path", Value: signed, Domain: ".dns-shop.ru", Path: "/", Expires: &future},
			{Name: "city_path", Value: "kazan", Domain: ".dns-shop.ru", Path: "/"},
			{Name: "lang", Value: "ru", Domain: ".dns-shop.ru", Path: "/"},
			{Name: ProtectionCookie, Value: "stale", Domain: ".dns-shop.ru", Path: "/", Expires: &past},
			{Name: "qrator_jsr", Value: "old-seed", Domain: ".dns-shop.ru", Path: "/"},
		},
	}
	fresh := []*http.Cookie{
		{Name: ProtectionCookie, Value: "fresh", Domain: ".dns-shop.ru", Path: "/", Expires: future, Secure: true, HttpOnly: true},
		{Name: "qrator_jsr", Value: "new-seed", Domain: "www.dns-shop.ru", Path: "/", MaxAge: 3600},
		{Name: ProtectionCookie, Value: "wrong-domain", Domain: ".example.com", Path: "/", Expires: future},
		{Name: "qrator_ssid2", Value: "expired", Domain: ".dns-shop.ru", Path: "/", Expires: past},
		{Name: "qrator_jsid", Value: "deleted", Domain: ".dns-shop.ru", Path: "/", MaxAge: -1, Expires: future},
		{Name: "qrator_unknown", Value: "not-allowlisted", Domain: ".dns-shop.ru", Path: "/", Expires: future},
		{Name: "auth_access_token", Value: "private", Domain: ".dns-shop.ru", Path: "/", Expires: future},
		{Name: "current_path", Value: "webview-city", Domain: ".dns-shop.ru", Path: "/", Expires: future},
		{Name: "lang", Value: "en", Domain: ".dns-shop.ru", Path: "/", Expires: future},
		{Name: "PHPSESSID", Value: "private-session", Domain: "www.dns-shop.ru", Path: "/"},
	}
	got, err := RenewProtection(s, fresh, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserAgent != "saved-agent" || !got.ImportedAt.Equal(imported) || got.Profile != "Default" {
		t.Fatalf("renewal changed session metadata: %+v", got)
	}
	byName := map[string]SavedCookie{}
	for _, c := range got.Cookies {
		if _, ok := byName[c.Name]; ok {
			t.Fatalf("duplicate cookie %q", c.Name)
		}
		byName[c.Name] = c
	}
	if len(byName) != 5 || byName["current_path"].Value != signed || byName["city_path"].Value != "kazan" || byName["lang"].Value != "ru" {
		t.Fatalf("city or language cookies changed: %+v", got.Cookies)
	}
	protection := byName[ProtectionCookie]
	if protection.Value != "fresh" || !protection.Secure || !protection.HTTPOnly || protection.Expires == nil || !protection.Expires.After(now.Add(14*time.Minute)) {
		t.Fatalf("fresh protection cookie = %+v", protection)
	}
	seed := byName["qrator_jsr"]
	if seed.Value != "new-seed" || seed.Domain != "www.dns-shop.ru" || seed.Expires == nil || seed.Expires.Before(time.Now().Add(59*time.Minute)) {
		t.Fatalf("fresh challenge seed = %+v", seed)
	}
	if err = SaveSession(filepath.Join(t.TempDir(), "session.json"), got); err != nil {
		t.Fatal(err)
	}
}

func TestRenewProtectionFailureDoesNotChangeSession(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	soon := time.Now().Add(10 * time.Second)
	city := SavedCookie{Name: "city_path", Value: "kazan", Domain: ".dns-shop.ru", Path: "/"}
	old := SavedCookie{Name: ProtectionCookie, Value: "stale", Domain: ".dns-shop.ru", Path: "/", Expires: &past}
	s := Session{UserAgent: BrowserUserAgent, ImportedAt: time.Now().UTC(), Cookies: []SavedCookie{city, old}}
	before := append([]SavedCookie(nil), s.Cookies...)
	for _, tc := range []struct {
		name  string
		fresh []*http.Cookie
	}{
		{"no protection cookie", []*http.Cookie{{Name: "auth_access_token", Value: "private", Domain: ".dns-shop.ru", Path: "/", Expires: time.Now().Add(time.Hour)}}},
		{"expiring inside margin", []*http.Cookie{{Name: ProtectionCookie, Value: "soon", Domain: ".dns-shop.ru", Path: "/", Expires: soon}}},
		{"wrong site", []*http.Cookie{{Name: ProtectionCookie, Value: "other", Domain: ".example.com", Path: "/", Expires: time.Now().Add(time.Hour)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := RenewProtection(s, tc.fresh, time.Minute); err == nil {
				t.Fatal("renewal succeeded without a fresh protection cookie")
			}
			if !slices.Equal(s.Cookies, before) {
				t.Fatalf("failed renewal changed the session: %+v", s.Cookies)
			}
		})
	}
}

func TestFreshProtectionHonorsMargin(t *testing.T) {
	soon := time.Now().Add(10 * time.Second)
	s := Session{Cookies: []SavedCookie{{Name: ProtectionCookie, Value: "soon", Domain: ".dns-shop.ru", Path: "/", Expires: &soon}}}
	if got := FreshProtection(s, time.Minute); got != "" {
		t.Fatalf("cookie expiring inside margin accepted: %q", got)
	}
	if got := FreshProtection(s, time.Second); got != "soon" {
		t.Fatalf("fresh cookie rejected: %q", got)
	}
}

func TestSearchRenewsProtectionAndRetriesRejectedRequest(t *testing.T) {
	for _, blockedPath := range []string{"/search/", "/ajax-state/product-buy/"} {
		t.Run(blockedPath, func(t *testing.T) {
			var gets, posts, renewals atomic.Int32
			future := time.Now().Add(15 * time.Minute)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/search/":
					n := gets.Add(1)
					if blockedPath == r.URL.Path && n == 1 {
						w.WriteHeader(http.StatusUnauthorized)
						_, _ = w.Write([]byte("<html>qrator</html>"))
						return
					}
					if blockedPath == r.URL.Path {
						http.SetCookie(w, &http.Cookie{Name: ProtectionCookie, Value: "rotated", Domain: ".dns-shop.ru", Path: "/", Expires: future})
					}
					_, _ = w.Write(fixture(t, "search.html"))
				case "/ajax-state/product-buy/":
					n := posts.Add(1)
					if blockedPath == r.URL.Path && n == 1 {
						w.WriteHeader(http.StatusUnauthorized)
						_, _ = w.Write([]byte("<html>qrator</html>"))
						return
					}
					if blockedPath == r.URL.Path {
						http.SetCookie(w, &http.Cookie{Name: ProtectionCookie, Value: "rotated", Domain: ".dns-shop.ru", Path: "/", Expires: future})
					}
					_, _ = w.Write([]byte(`{"result":true,"data":{"states":[]}}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := testClient(srv)
			c.protection = func(context.Context) ([]*http.Cookie, error) {
				renewals.Add(1)
				return []*http.Cookie{{Name: ProtectionCookie, Value: "fresh", Domain: ".dns-shop.ru", Path: "/", Expires: future}}, nil
			}
			result, err := c.Search(context.Background(), "кабель", Options{Page: 1, Category: "17a8a26516404e77"})
			if err != nil {
				t.Fatal(err)
			}
			wantGets, wantPosts := int32(1), int32(1)
			if blockedPath == "/search/" {
				wantGets = 2
			} else {
				wantPosts = 2
			}
			if gets.Load() != wantGets || posts.Load() != wantPosts || renewals.Load() != 1 || result.HTTPRequests != int(wantGets+wantPosts) {
				t.Fatalf("gets=%d posts=%d renewals=%d requests=%d", gets.Load(), posts.Load(), renewals.Load(), result.HTTPRequests)
			}
			if got := FreshProtection(c.Session(), time.Minute); got != "rotated" {
				t.Fatalf("rotated protection cookie was not kept: %q", got)
			}
		})
	}
}

func TestSearchDoesNotRetryWhenRenewalFailsOrIsRejectedAgain(t *testing.T) {
	for _, tc := range []struct {
		name         string
		fresh        bool
		wantRequests int32
		wantText     string
	}{
		{"renewal failure", false, 1, "web view unavailable"},
		{"renewed rejected", true, 2, "rejected too"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests, renewals atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("<html>qrator</html>"))
			}))
			defer srv.Close()
			c := testClient(srv)
			c.protection = func(context.Context) ([]*http.Cookie, error) {
				renewals.Add(1)
				if !tc.fresh {
					return nil, errors.New("web view unavailable")
				}
				return []*http.Cookie{{Name: ProtectionCookie, Value: "fresh", Domain: ".dns-shop.ru", Path: "/", Expires: time.Now().Add(time.Hour)}}, nil
			}
			_, err := c.Search(context.Background(), "кабель", Options{Page: 1, Category: "17a8a26516404e77"})
			var blocked *BlockedError
			if !errors.As(err, &blocked) || !strings.Contains(err.Error(), tc.wantText) || requests.Load() != tc.wantRequests || renewals.Load() != 1 {
				t.Fatalf("err=%v requests=%d renewals=%d", err, requests.Load(), renewals.Load())
			}
		})
	}
}

func TestSearchRenewsAtMostOnceAcrossRequests(t *testing.T) {
	var gets, posts, filters, renewals atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/":
			gets.Add(1)
			_, _ = w.Write(fixture(t, "search.html"))
		case "/ajax-state/product-buy/":
			if posts.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"result":true,"data":{"states":[]}}`))
		case "/catalog/search/filters/":
			filters.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := testClient(srv)
	c.protection = func(context.Context) ([]*http.Cookie, error) {
		renewals.Add(1)
		return []*http.Cookie{{Name: ProtectionCookie, Value: "fresh", Domain: ".dns-shop.ru", Path: "/", Expires: time.Now().Add(time.Hour)}}, nil
	}
	_, err := c.Search(context.Background(), "кабель", Options{Page: 1, Category: "17a8a26516404e77", IncludeFilters: true})
	var blocked *BlockedError
	if !errors.As(err, &blocked) || !strings.Contains(err.Error(), "rejected too") || renewals.Load() != 1 || gets.Load() != 1 || posts.Load() != 2 || filters.Load() != 1 {
		t.Fatalf("err=%v gets=%d posts=%d filters=%d renewals=%d", err, gets.Load(), posts.Load(), filters.Load(), renewals.Load())
	}
}

func mustSort(t *testing.T, v string) domain.Sort {
	t.Helper()
	s, err := domain.NewSort(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
