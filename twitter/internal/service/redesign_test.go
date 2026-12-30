package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/meoyawn/clis/twitter/internal/domain"
)

func TestRedesignedSessionReadsConversation(t *testing.T) {
	const user = `{"__typename":"User","rest_id":"42","core":{"name":"Example Author","screen_name":"example"},"relationship_counts":{"followers":12}}`
	const focal = `{"__typename":"Tweet","rest_id":"123","core":{"user_results":{"result":` + user + `}},"details":{"full_text":"Wake the agent https://t.co/article https://t.co/photo","created_at_ms":1000},"counts":{"favorite_count":7,"reply_count":0},"url_entities":[{"url":"https://t.co/article","expanded_url":"https://example.com/ci"}],"media_entities2":[{"id_str":"456","type":"photo","indices":[36,54],"media_url_https":"https://pbs.twimg.com/media/example.png"}],"views":{"count":"0"}}`
	const reply = `{"__typename":"Tweet","rest_id":"124","core":{"user_results":{"result":` + user + `}},"details":{"full_text":"Try again","created_at_ms":2000},"reply_to_results":{"__typename":"TweetResults","rest_id":"123"}}`
	for _, tc := range []struct {
		name         string
		wrongAccount bool
		redirect     string
		denyRedirect bool
	}{
		{name: "current page"},
		{name: "different account", wrongAccount: true},
		{name: "canonical post redirect", redirect: "/example/status/123"},
		{name: "foreign redirect is refused", redirect: "https://example.net/example/status/123", denyRedirect: true},
		{name: "different post redirect is refused", redirect: "/example/status/999", denyRedirect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := `<script>window.__INITIAL_DATA__={"viewerId":"42","viewerScreenName":"example"};</script>`
			document := func(data string) string {
				encoded, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				return initial + `<script>($R=>$R[1]={kind:"Result.Ok",value:` + string(encoded) + `})($R["tsr"]);</script>`
			}
			postReads := 0
			transport := timelineTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Host != "x.com" {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				}
				if !strings.Contains(r.Header.Get("Cookie"), "auth_token=synthetic-auth") {
					t.Fatal("account request lost the selected session")
				}
				var body string
				switch r.URL.Path {
				case "/home":
					body = document(`{"data":{"viewer":{"user_results":{"result":` + user + `}}}}`)
				case "/example/status/123":
					postReads++
					body = document(`{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"entries":[{"content":{"itemContent":{"tweet_results":{"result":` + focal + `}}}},{"content":{"itemContent":{"tweet_results":{"result":` + reply + `}}}}]}]},"tweet_result_by_rest_id":{"result":` + focal + `}}}`)
				case "/i/status/123":
					postReads++
					return &http.Response{StatusCode: 307, Header: http.Header{"Location": {tc.redirect}}, Body: io.NopCloser(strings.NewReader(""))}, nil
				default:
					t.Fatalf("unexpected page %s", r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			twid := "u%3D42"
			if tc.wrongAccount {
				twid = "u%3D99"
			}
			httpClient := HTTPClient()
			httpClient.Transport = transport
			client := NewClient(httpClient, Session{AuthToken: "synthetic-auth", CSRF: "synthetic-csrf", TWID: twid})
			owner, err := client.Bootstrap(context.Background())
			if tc.wrongAccount {
				if err == nil || postReads != 0 {
					t.Fatal("a different account was accepted or used for reading")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if owner.ID != "42" || owner.Handle != "example" || owner.Followers != 12 {
				t.Fatalf("wrong selected profile: %+v", owner)
			}
			postURL := "https://x.com/example/status/123"
			wantReads := 1
			if tc.redirect != "" {
				postURL = "https://x.com/i/status/123"
				wantReads = 2
			}
			ref, err := domain.NewPostRef(postURL)
			if err != nil {
				t.Fatal(err)
			}
			conversation, err := client.ReadConversation(context.Background(), ref)
			if tc.denyRedirect {
				if err == nil || postReads != 1 {
					t.Fatal("an unrelated redirect was followed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			post := conversation.Post
			if postReads != wantReads || post.ID != "123" || post.Author.ID != owner.ID || post.Text != "Wake the agent https://example.com/ci" || post.CreatedAt != "Thu Jan 01 00:00:01 +0000 1970" || post.Likes != 7 || post.Views == nil || *post.Views != 0 {
				t.Fatalf("redesigned page changed the post or its counters: %+v", post)
			}
			if len(post.MediaIDs) != 1 || post.MediaIDs[0] != "456" || len(post.ImageURLs) != 1 || post.ImageURLs[0] != "https://pbs.twimg.com/media/example.png" || !conversation.ParentsComplete || len(conversation.Parents) != 0 || len(conversation.Replies) != 1 || conversation.Replies[0].ReplyTo != post.ID {
				t.Fatalf("redesigned conversation lost media or invented relatives: %+v", conversation)
			}
		})
	}
}

// Both pages carry the same synthetic conversation in formats captured from
// x-web. x-web-post.html is from 18 December 2026: router-dehydrated Relay
// messages carry result:{kind:0,value:"JSON"}. x-web-post-stream.html is from
// 30 December 2026: JSON data blocks carry the messages, including a failed and
// an unfinished request. In both, TweetDetail arrives in a later chunk.
func TestXWebPostPageReadsConversation(t *testing.T) {
	for _, fixture := range []string{"x-web-post.html", "x-web-post-stream.html"} {
		t.Run(fixture, func(t *testing.T) { testXWebPostPage(t, fixture) })
	}
}

func testXWebPostPage(t *testing.T, fixture string) {
	page, err := os.ReadFile("testdata/" + fixture)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := HTTPClient()
	httpClient.Transport = timelineTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Host != "x.com" || (r.URL.Path != "/home" && r.URL.Path != "/author/status/123") {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(page)))}, nil
	})
	client := NewClient(httpClient, Session{AuthToken: "synthetic-auth", CSRF: "synthetic-csrf", TWID: "u%3D42"})
	owner, err := client.Bootstrap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := (domain.Profile{ID: "42", Handle: "example", Name: "Example Viewer", URL: "https://x.com/example", Followers: 12}); owner != want {
		t.Fatalf("signed-in profile = %+v, want %+v", owner, want)
	}
	ref, err := domain.NewPostRef("https://x.com/author/status/123")
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.ReadConversation(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	views := func(n int64) *int64 { return &n }
	author := domain.Profile{ID: "7", Handle: "author", Name: "Example Author", URL: "https://x.com/author", Followers: 900}
	want := domain.Conversation{
		Post: domain.Post{ID: "123", URL: "https://x.com/author/status/123", Author: author,
			Text:      "Part two of the synthetic thread & its notes.\n\n- first point\n\n- second point, with the guide at https://example.com/guide\n\n- third point that only the long-form note contains",
			CreatedAt: "Fri Dec 18 07:47:40 +0000 2026", ReplyTo: "100", MediaIDs: []string{"456"}, ImageURLs: []string{"https://pbs.twimg.com/media/Synthetic456.jpg"},
			Views: views(1500), Likes: 30, Replies: 3, Reposts: 2, Quotes: 1, Bookmarks: 5},
		Parents: []domain.Post{{ID: "100", URL: "https://x.com/author/status/100", Author: author, Text: "Part one of the synthetic thread",
			CreatedAt: "Fri Dec 18 07:46:40 +0000 2026", MediaIDs: []string{}, ImageURLs: []string{}, Views: views(800), Likes: 10, Replies: 2, Reposts: 1, Bookmarks: 1}},
		Replies: []domain.Post{
			{ID: "124", URL: "https://x.com/reader/status/124", Author: domain.Profile{ID: "9", Handle: "reader", Name: "Example Reader", URL: "https://x.com/reader", Followers: 5},
				Text: "@author Nice", CreatedAt: "Fri Dec 18 07:48:40 +0000 2026", ReplyTo: "123", MediaIDs: []string{"457"}, ImageURLs: []string{"https://pbs.twimg.com/media/Synthetic457.jpg"},
				Views: views(90), Likes: 4, Replies: 1},
			{ID: "126", URL: "https://x.com/author/status/126", Author: author, Text: "Part three: details at https://example.org/notes",
				CreatedAt: "Fri Dec 18 07:50:40 +0000 2026", ReplyTo: "123", MediaIDs: []string{}, ImageURLs: []string{}, Views: views(300), Likes: 7, Reposts: 1},
		},
		ParentsComplete: true,
	}
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		wantJSON, _ := json.MarshalIndent(want, "", "  ")
		t.Fatalf("conversation =\n%s\nwant\n%s", gotJSON, wantJSON)
	}
}
