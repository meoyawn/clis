package service_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meoyawn/clis/habr-career/internal/domain"
	"github.com/meoyawn/clis/habr-career/internal/service"
)

// Owns the deletion contract: one exact row, one native form post, a recoverable
// backup, and no success report unless only that row is gone.
func TestDeleteCourseRemovesOnlyTheSelectedRow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deletes int
		wantErr bool
	}{
		{"preview", 0, false}, {"delete", 1, false}, {"last-course", 1, false},
		{"unknown-course", 0, true}, {"university-id", 0, true}, {"wrong-account", 0, true},
		{"still-present", 1, true}, {"other-course-gone", 1, true}, {"other-section-changed", 1, true},
		{"signed-out", 1, true}, {"uncertain", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const alias = "synthetic-user"
			courses := map[string]string{"21": "Course to delete", "22": "Course to keep"}
			if tc.name == "last-course" {
				delete(courses, "22")
			}
			deletes, about := 0, "Unchanged summary"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/frontend_v1/users/me":
					owner := alias
					if tc.name == "wrong-account" {
						owner = "another-user"
					}
					_ = json.NewEncoder(w).Encode(service.Object{"user": service.Object{"alias": owner}})
				case "GET /profile/educations":
					writePage(w, service.Object{})
					fmt.Fprintf(w, `<a id="top_avatar" href="/%s">Owner</a><div class="info"><div class="specialization">Degree</div><a data-method="delete" href="/profile/university_educations/11">Delete</a></div>`, alias)
					for _, id := range []string{"21", "22"} {
						if title := courses[id]; title != "" {
							fmt.Fprintf(w, `<div class="info"><div class="specialization">%s</div><div class="period">2013</div><div class="description">Details</div><a href="/profile/additional_educations/%s/edit">Edit</a><a data-method="delete" href="/profile/additional_educations/%s">Delete</a></div>`, title, id, id)
						}
					}
				case "POST /profile/additional_educations/21":
					deletes++
					if err := r.ParseForm(); err != nil || r.PostForm.Encode() != "_method=delete&authenticity_token=SYNTHETIC_CSRF" || r.Header.Get("Origin") != service.Origin {
						t.Errorf("deletion differs from the native Rails form: %v %v", r.PostForm, err)
					}
					switch tc.name {
					case "signed-out":
						w.Header().Set("Location", service.Origin+"/users/sign_in")
						w.WriteHeader(http.StatusFound)
						return
					case "uncertain":
						w.WriteHeader(http.StatusInternalServerError)
						return
					case "other-course-gone":
						delete(courses, "22")
					case "other-section-changed":
						about = "Unintended edit"
					}
					if tc.name != "still-present" {
						delete(courses, "21")
					}
					w.Header().Set("Location", service.Origin+"/profile/educations")
					w.WriteHeader(http.StatusFound)
				case "GET /" + alias:
					rows := []any{}
					for id, title := range courses {
						rows = append(rows, service.Object{"id": json.Number(id), "title": title, "message": "Details"})
					}
					groups := []any{}
					if len(rows) > 0 {
						groups = append(groups, service.Object{"title": "Synthetic Platform", "courses": rows})
					}
					writePage(w, service.Object{"placeholder": nil, "user": service.Object{"id": alias, "title": "Synthetic Applicant", "isOwner": true, "shouldDisplayInfo": true, "print": service.Object{"html": service.Origin + "/" + alias + "/print"}}, "resume": service.Object{"about": service.Object{"value": about}, "additionalEducation": service.Object{"items": groups}}})
				case "GET /" + alias + "/print":
					fmt.Fprintf(w, `<div class="content"><h1 class="full_name">Synthetic Applicant</h1><a href="%s/%s">Profile</a></div>`, service.Origin, alias)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			target, _ := url.Parse(server.URL)
			httpClient := server.Client()
			httpClient.Transport = routeTransport{target: target, transport: httpClient.Transport}
			resume, _ := domain.NewResumeIDFromValue(alias)
			id := map[string]string{"unknown-course": "99", "university-id": "11"}[tc.name]
			if id == "" {
				id = "21"
			}
			course, _ := domain.NewCourseIDFromValue(id)
			dir := t.TempDir()
			result, err := service.NewClient(httpClient).DeleteCourse(t.Context(), resume, course, tc.name != "preview", dir)
			if (err != nil) != tc.wantErr || (result != nil) == tc.wantErr || deletes != tc.deletes {
				t.Fatalf("result=%v err=%v deletes=%d", result, err, deletes)
			}
			if !tc.wantErr && result["verified"] != (map[bool]any{true: true, false: nil}[deletes == 1]) {
				t.Fatalf("wrong verification report: %v", result)
			}
			backups, _ := filepath.Glob(filepath.Join(dir, "*.json"))
			if len(backups) != tc.deletes {
				t.Fatalf("got %d backups for %d deletions", len(backups), tc.deletes)
			}
			for _, path := range backups {
				b, err := os.ReadFile(path)
				if err != nil || !strings.Contains(string(b), "Course to delete") || strings.Contains(string(b), "SYNTHETIC_CSRF") {
					t.Fatalf("backup lost the course or leaked CSRF: %v", err)
				}
			}
		})
	}
}
