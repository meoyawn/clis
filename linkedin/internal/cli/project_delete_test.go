package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestProjectDeleteRemovesOnlyTheNamedProjectOfTheOwner(t *testing.T) {
	const name = "Old experiment"
	for _, tc := range []struct {
		scenario, wantError string
		apply               bool
		posts               int
	}{
		{"preview", "", false, 0},
		{"apply", "", true, 1},
		{"wrong-name", "nothing deleted", true, 0},
		{"other-project-bound", "nothing deleted", true, 0},
		{"other-owner-bound", "signed-in profile", true, 0},
		{"card-not-rendered", "nothing deleted", true, 0},
		{"rejected", "unconfirmed", true, 1},
		{"still-listed", "project list after deletion", true, 1},
		{"another-project-gone", "project list after deletion", true, 1},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			deleted, posts := false, 0
			client := linkedinClient{session: session{LIAT: "synthetic", JSessionID: "ajax:synthetic"}}
			client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				client.lastRequestAt = time.Time{}
				switch r.URL.Path {
				case "/voyager/api/me":
					return jsonResponse([]byte(`{"data":{"*miniProfile":"urn:li:fs_miniProfile:ACoExamplePerson"}}`)), nil
				case "/voyager/api/identity/dash/profiles":
					return jsonResponse(fixture(t, "profile")), nil
				case "/in/example-person/details/projects/":
					ids := []string{"42", "77"}
					if deleted && tc.scenario != "still-listed" {
						ids = []string{"42"}
					}
					if deleted && tc.scenario == "another-project-gone" {
						ids = nil
					}
					var body strings.Builder
					for _, id := range ids {
						fmt.Fprintf(&body, `<div><h3>Project %s</h3><a href="/in/example-person/details/projects/edit/forms/%s/">Edit</a></div>`, id, id)
					}
					return jsonResponse([]byte(`<html><title>Example Person | LinkedIn</title><main><h2>Projects</h2>` + body.String() + `</main></html>`)), nil
				case "/in/example-person/details/projects/edit/forms/77/":
					saved, bound, owner := name, "77", "ACoExamplePerson"
					switch tc.scenario {
					case "wrong-name":
						saved = "Main product"
					case "other-project-bound":
						bound = "42"
					case "other-owner-bound":
						owner = "ACoAnotherPerson"
					}
					document := projectFormFixture(map[string]any{"name": saved, "description": "Published experiment."})
					document = strings.Replace(document, `\"existingMedia\"`, `\"entityId\":\"77\",\"existingMedia\"`, 1)
					if tc.scenario == "card-not-rendered" {
						document = strings.Replace(document, `\"existingMedia\":[]`, `\"existingMedia\":[{\"mediaId\":\"9\"}]`, 1)
					}
					action, _ := json.Marshal(map[string]any{"$type": "proto.sdui.actions.core.ServerRequest", "value": map[string]any{
						"requestId": deleteProject, "requestedArguments": map[string]any{"requestedStateKeys": []any{}, "payload": map[string]any{"profileId": owner, "projectId": bound, "vanityName": "example-person"}},
					}})
					chunk, _ := json.Marshal([]string{"1:" + string(action) + "\n"})
					document = strings.Replace(document, `];</script>`, `,`+strings.Trim(string(chunk), "[]")+`];</script>`, 1)
					return jsonResponse([]byte(document)), nil
				case "/flagship-web/rsc-action/actions/server-request":
					posts++
					var body struct {
						ServerRequest struct {
							RequestedArguments struct {
								Payload struct {
									ProjectID string `json:"projectId"`
								} `json:"payload"`
							} `json:"requestedArguments"`
						} `json:"serverRequest"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						return nil, err
					}
					if got := body.ServerRequest.RequestedArguments.Payload.ProjectID; r.URL.Query().Get("sduiid") != deleteProject || got != "77" {
						t.Fatalf("unexpected deletion %s of project %q", r.URL, got)
					}
					if tc.scenario == "rejected" {
						return jsonResponse([]byte(`0:{"response":{"errors":[{"message":"refused"}]}}`)), nil
					}
					deleted = true
					return jsonResponse([]byte(`0:{"response":{"errors":[],"completionAction":{"actions":[{"done":true}]}}}`)), nil
				default:
					return nil, fmt.Errorf("unexpected request %s", r.URL)
				}
			})}
			ref, _ := parseProfile("example-person")
			result, err := client.deleteProfileProject(context.Background(), ref, "77", name, tc.apply, t.TempDir())
			if posts != tc.posts {
				t.Fatalf("got %d deletion requests, want %d; error: %v", posts, tc.posts, err)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected %q, got %v", tc.wantError, err)
				}
				return
			}
			if err != nil || result["deleted"] != tc.apply {
				t.Fatalf("unexpected result %v: %v", result, err)
			}
		})
	}
}
