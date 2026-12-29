package service_test

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/meoyawn/clis/habr-career/internal/domain"
	"github.com/meoyawn/clis/habr-career/internal/service"
)

func TestExperienceDescriptionNativeFormPreservationAndReadback(t *testing.T) {
	for _, scenario := range []string{"preview", "apply", "unclassified-job", "fill-classification", "unknown-classification", "change-specialization", "wrong-owner", "unknown-field", "wrong-form", "missing-date-state", "missing-skills-state", "metadata-drift", "other-job-drift", "missing-print", "rate-limit", "position-preview", "position", "position-drift"} {
		t.Run(scenario, func(t *testing.T) {
			const alias = "synthetic-user"
			const newDescription = "<p>Built end-to-end tests.</p><p>Implemented system-wide observability.</p>\n"
			const newPosition = "Staff Engineer"
			// Position scenarios omit the description, which must keep the saved passage.
			changingPosition := strings.HasPrefix(scenario, "position")
			description, posts := "<p>Previous description</p>", 0
			originalMetadata := url.Values{
				"_method": {"patch"}, "experience[company_name]": {"Synthetic Product"}, "experience[position]": {"Engineer"},
				"experience[specialization_id]": {"4", "4"}, "experience[qualification_id]": {"5"}, "presentTime": {"on"},
				"experience[experience_skills_ids][]": {"", "101", "537"},
				"experience[start_date(1i)]":          {"2020"}, "experience[start_date(2i)]": {"10"}, "experience[start_date(3i)]": {"1"},
				"experience[end_date(1i)]": {""}, "experience[end_date(2i)]": {""}, "experience[end_date(3i)]": {"1"},
			}
			if scenario == "unclassified-job" {
				originalMetadata["experience[specialization_id]"] = []string{""}
			}
			var classification service.ExperienceClassification
			classifying := scenario == "fill-classification" || scenario == "unknown-classification"
			if classifying {
				originalMetadata["experience[specialization_id]"] = []string{""}
				originalMetadata.Set("experience[qualification_id]", "")
				classification = service.ExperienceClassification{SpecializationID: 5, QualificationID: 4}
				if scenario == "unknown-classification" {
					classification.QualificationID = 77
				}
			}
			// A classified job keeps its grade when only the specialization is requested.
			changingSpecialization := scenario == "change-specialization"
			if changingSpecialization {
				classification = service.ExperienceClassification{SpecializationID: 5}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/frontend_v1/users/me":
					owner := alias
					if scenario == "wrong-owner" {
						owner = "another-user"
					}
					_ = json.NewEncoder(w).Encode(service.Object{"user": service.Object{"alias": owner}})
				case "/profile/experiences/123/edit":
					state := service.Object{
						"fieldName": "experience", "startDate": "2020-10-01", "endDate": nil, "isPresentTime": true,
						"skillsFieldName": "experience[experience_skills_ids][]", "selectedSkills": []any{service.Object{"value": 101}, service.Object{"value": 537}},
						"categoryFieldName": "experience[specialization_id]", "selectedCategories": []any{4},
					}
					if scenario == "missing-date-state" {
						delete(state, "startDate")
					}
					if originalMetadata.Get("experience[specialization_id]") == "" {
						state["selectedCategories"] = []any{nil}
					} else if originalMetadata.Get("experience[specialization_id]") == "5" {
						state["selectedCategories"] = []any{5}
					}
					state["groups"] = []any{service.Object{"children": []any{service.Object{"id": 5, "hidden": false}}}}
					if scenario == "missing-skills-state" {
						delete(state, "selectedSkills")
					}
					writePage(w, state)
					formID := "edit_experience_123"
					if scenario == "wrong-form" {
						formID = "edit_experience_456"
					}
					fmt.Fprintf(w, `<a id="top_avatar" href="/%s">Owner</a><form id="%s" action="/profile/experiences/123" method="post" data-remote="true">`, alias, formID)
					for key, values := range originalMetadata {
						if key == "experience[qualification_id]" || key == "presentTime" || key == "experience[experience_skills_ids][]" || strings.Contains(key, "_date(") {
							continue
						}
						if key == "experience[specialization_id]" {
							values = values[:1]
						}
						for _, value := range values {
							fmt.Fprintf(w, `<input type="hidden" name="%s" value="%s">`, html.EscapeString(key), html.EscapeString(value))
						}
					}
					qualification := originalMetadata.Get("experience[qualification_id]")
					if posts > 0 && scenario == "metadata-drift" {
						qualification = "6"
					}
					fmt.Fprintf(w, `<select name="experience[qualification_id]"><option value="4">Middle</option><option value="%s" selected>Current selection</option></select><input type="radio" name="experience[specialization_id]" value="UNSELECTED"><input name="unrelated" disabled><textarea name="experience[description]">%s</textarea>`, qualification, html.EscapeString(description))
					if scenario == "unknown-field" {
						fmt.Fprint(w, `<input name="experience[visibility]" value="public">`)
					}
					fmt.Fprint(w, `<input name="commit" type="submit" value="Save"></form>`)
				case "/profile/experiences/123":
					posts++
					if r.Method != http.MethodPost || r.Header.Get("X-CSRF-Token") != "SYNTHETIC_CSRF" || r.Header.Get("X-Requested-With") != "XMLHttpRequest" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || !strings.Contains(r.Header.Get("Accept"), "text/javascript") {
						t.Error("profile update did not use the captured native AJAX contract")
					}
					if err := r.ParseForm(); err != nil {
						t.Error(err)
					}
					wantDescription := newDescription
					if changingPosition || changingSpecialization {
						wantDescription = description
					}
					if r.PostForm.Get("experience[description]") != wantDescription {
						t.Error("description bytes changed in transport")
					}
					delete(r.PostForm, "experience[description]")
					if changingPosition {
						if r.PostForm.Get("experience[position]") != newPosition {
							t.Error("requested position was not posted")
						}
						r.PostForm.Set("experience[position]", originalMetadata.Get("experience[position]"))
					}
					if classifying {
						if !reflect.DeepEqual(r.PostForm["experience[specialization_id]"], []string{"", "5"}) || r.PostForm.Get("experience[qualification_id]") != "4" {
							t.Fatal("imported role did not post the selected native radio and grade")
						}
						originalMetadata["experience[specialization_id]"] = []string{"5", "5"}
						originalMetadata.Set("experience[qualification_id]", "4")
						r.PostForm["experience[specialization_id]"] = []string{"5", "5"}
					}
					if changingSpecialization {
						if !reflect.DeepEqual(r.PostForm["experience[specialization_id]"], []string{"4", "5"}) {
							t.Fatalf("changed specialization was not posted after the saved one: %v", r.PostForm)
						}
						originalMetadata["experience[specialization_id]"] = []string{"5", "5"}
						r.PostForm["experience[specialization_id]"] = []string{"5", "5"}
					}
					if !reflect.DeepEqual(r.PostForm, originalMetadata) {
						t.Errorf("native repeated fields or unrelated values changed: %v", r.PostForm)
					}
					if scenario == "rate-limit" {
						w.Header().Set("Retry-After", "120")
						w.WriteHeader(429)
						return
					}
					if changingPosition && scenario != "position-drift" {
						originalMetadata.Set("experience[position]", newPosition)
					}
					description = strings.TrimRight(wantDescription, "\r\n")
					fmt.Fprint(w, `window.location = "/profile/experiences";`)
				case "/" + alias:
					other := "Unchanged previous job"
					if posts > 0 && scenario == "other-job-drift" {
						other = "Unintended edit"
					}
					writePage(w, service.Object{"placeholder": nil, "user": service.Object{"id": alias, "title": "Synthetic Applicant", "isOwner": true, "shouldDisplayInfo": true, "print": service.Object{"html": service.Origin + "/" + alias + "/print"}}, "resume": service.Object{"about": service.Object{"value": "Unchanged summary"}, "companies": service.Object{"items": []any{
						service.Object{"title": "Synthetic Product", "positions": []any{service.Object{"title": originalMetadata.Get("experience[position]"), "duration": "2020–present", "message": description}}},
						service.Object{"title": "Previous Employer", "positions": []any{service.Object{"title": "Engineer", "message": other}}},
					}}}})
				case "/" + alias + "/print":
					content := description
					if posts > 0 && scenario == "missing-print" {
						content = "Previous description only"
					}
					fmt.Fprintf(w, `<div class="content"><h1 class="full_name">Synthetic Applicant</h1><a href="%s/%s">Profile</a><p>%s</p>%s</div>`, service.Origin, alias, html.EscapeString(originalMetadata.Get("experience[position]")), content)
				default:
					t.Errorf("unexpected profile request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			target, _ := url.Parse(server.URL)
			httpClient := server.Client()
			httpClient.Transport = routeTransport{target: target, transport: httpClient.Transport}
			client := service.NewClient(httpClient)
			resume, _ := domain.NewResumeIDFromValue(alias)
			experience, _ := domain.NewExperienceIDFromValue("123")
			dir := t.TempDir()
			requestedDescription, requestedPosition := newDescription, ""
			if changingPosition {
				requestedDescription, requestedPosition = "", newPosition
			}
			if changingSpecialization {
				requestedDescription = ""
			}
			result, err := client.UpdateExperience(t.Context(), resume, experience, requestedDescription, requestedPosition, classification, scenario != "preview" && scenario != "position-preview", dir)
			if scenario == "preview" {
				if err != nil || posts != 0 || result["after"] != newDescription || result["applied"] != false {
					t.Fatalf("preview wrote or changed the package: %v %v", result, err)
				}
				return
			}
			if scenario == "position-preview" {
				if err != nil || posts != 0 || result["position"] != "Engineer" || result["position_after"] != newPosition || result["after"] != description || result["applied"] != false {
					t.Fatalf("position preview wrote or changed the package: %v %v", result, err)
				}
				return
			}
			if scenario == "apply" || scenario == "unclassified-job" || scenario == "fill-classification" || changingSpecialization || scenario == "position" {
				if err != nil || posts != 1 || result["verified"] != true || result["applied"] != true {
					t.Fatalf("profile update not verified: %v %v posts=%d", result, err, posts)
				}
				if scenario == "position" && (result["position"] != newPosition || result["description_html"] != "<p>Previous description</p>") {
					t.Fatalf("position update changed the wrong fields: %v", result)
				}
				info, err := os.Stat(result["backup_path"].(string))
				if err != nil || info.Mode().Perm() != 0600 {
					t.Fatalf("private backup missing/unsafe: %v %v", info, err)
				}
				b, _ := os.ReadFile(result["backup_path"].(string))
				if strings.Contains(string(b), "SYNTHETIC_CSRF") || !strings.Contains(string(b), "Previous description") {
					t.Fatal("backup leaked CSRF or failed to preserve previous content")
				}
				return
			}
			if err == nil || result != nil {
				t.Fatalf("unsafe or unverified profile update reported success: %v %v", result, err)
			}
			wantPosts := 1
			if scenario == "wrong-owner" || scenario == "unknown-field" || scenario == "wrong-form" || scenario == "missing-date-state" || scenario == "missing-skills-state" || scenario == "unknown-classification" {
				wantPosts = 0
			}
			if posts != wantPosts {
				t.Fatalf("guard failed or update retried: %v posts=%d", err, posts)
			}
		})
	}
}

func TestUpdateExistingApplicationNeverCreatesAnotherResponse(t *testing.T) {
	for _, scenario := range []string{"preview", "apply", "not-editable", "wrong-author", "wrong-readback", "uncertain"} {
		t.Run(scenario, func(t *testing.T) {
			letter, patches := "Existing letter", 0
			const replacement = "New letter\nhttps://example.test/work\n"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/vacancies/1000000000" {
					author := "synthetic-user"
					if scenario == "wrong-author" {
						author = "another-user"
					}
					message := letter
					if patches > 0 && scenario == "wrong-readback" {
						message = "Unexpected different text"
					}
					writePage(w, service.Object{"userLogin": "synthetic-user", "visitor": service.Object{"login": "synthetic-user"}, "vacancy": service.Object{"id": 1000000000, "href": "/vacancies/1000000000", "title": "Synthetic Role", "description": "<p>Build tools</p>", "archived": false, "hidden": false, "company": service.Object{"id": 77, "title": "Synthetic Employer"}}, "createResponse": service.Object{"vacancyId": 1000000000, "response": service.Object{"id": 8101, "author": service.Object{"id": author}, "message": message, "canUpdate": scenario != "not-editable"}}})
					return
				}
				if r.Method != http.MethodPatch || r.URL.Path != "/api/frontend/vacancies/1000000000/responses/8101" {
					t.Errorf("letter edit attempted creation or a different destination: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				patches++
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Error(err)
				}
				if len(r.MultipartForm.Value) != 1 || r.FormValue("body") != replacement || r.Header.Get("X-CSRF-Token") != "SYNTHETIC_CSRF" {
					t.Error("letter edit changed salary/fields/text or omitted CSRF protection")
				}
				letter = strings.TrimRight(r.FormValue("body"), "\r\n")
				if scenario == "uncertain" {
					w.WriteHeader(500)
					return
				}
				fmt.Fprint(w, `{}`)
			}))
			defer server.Close()
			target, _ := url.Parse(server.URL)
			httpClient := server.Client()
			httpClient.Transport = routeTransport{target: target, transport: httpClient.Transport}
			client := service.NewClient(httpClient)
			vacancy, _ := domain.NewVacancyIDFromValue("1000000000")
			resume, _ := domain.NewResumeIDFromValue("synthetic-user")
			dir := t.TempDir()
			result, err := client.UpdateApplication(t.Context(), vacancy, resume, replacement, scenario != "preview", dir)
			if scenario == "preview" || scenario == "apply" {
				wantPatches := 0
				if scenario == "apply" {
					wantPatches = 1
				}
				if err != nil || patches != wantPatches || result["response_id"] != "8101" || result["previous_letter"] != "Existing letter" || scenario == "apply" && result["verified"] != true {
					t.Fatalf("existing-response update = %v %v patches=%d", result, err, patches)
				}
				if scenario == "apply" {
					backups, _ := filepath.Glob(filepath.Join(dir, "*.json"))
					if len(backups) != 1 {
						t.Fatal("letter revision did not preserve its old version")
					}
				}
				return
			}
			if err == nil || result != nil || patches > 1 {
				t.Fatalf("unsafe/uncertain letter edit reported success or retried: %v %v patches=%d", result, err, patches)
			}
			if (scenario == "not-editable" || scenario == "wrong-author") && patches != 0 {
				t.Fatal("uneditable or foreign response was changed")
			}
			if scenario == "uncertain" {
				readback, err := client.Application(t.Context(), vacancy, resume)
				if err != nil || readback["letter"] != strings.TrimRight(replacement, "\r\n") || patches != 1 {
					t.Fatal("uncertain update cannot be inspected without another write")
				}
			}
		})
	}
}

func TestDeleteOwnApplicationWithBackupAndIndependentReadback(t *testing.T) {
	for _, scenario := range []string{"preview", "delete", "not-deletable", "wrong-author", "wrong-account", "absent", "still-present", "uncertain"} {
		t.Run(scenario, func(t *testing.T) {
			const alias = "synthetic-user"
			present, deletes := scenario != "absent", 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/vacancies/1000000000" {
					login, author := alias, alias
					if scenario == "wrong-account" {
						login = "another-user"
					}
					if scenario == "wrong-author" {
						author = "another-user"
					}
					var response any
					if present {
						response = service.Object{"id": 8101, "author": service.Object{"id": author}, "message": "Existing letter", "canDelete": scenario != "not-deletable"}
					}
					writePage(w, service.Object{"userLogin": login, "visitor": service.Object{"login": login}, "vacancy": service.Object{"id": 1000000000, "href": "/vacancies/1000000000", "title": "Synthetic Role", "description": "<p>Build tools</p>", "archived": false, "hidden": false, "company": service.Object{"id": 77, "title": "Synthetic Employer"}}, "createResponse": service.Object{"vacancyId": 1000000000, "response": response}})
					return
				}
				if r.Method != http.MethodDelete || r.URL.Path != "/api/frontend/vacancies/1000000000/responses/8101" {
					t.Errorf("withdrawal changed another record or used the wrong method: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				deletes++
				if r.ContentLength != 0 || r.Header.Get("Content-Type") != "" || r.Header.Get("X-CSRF-Token") != "SYNTHETIC_CSRF" || r.Header.Get("Origin") != service.Origin {
					t.Error("withdrawal differs from the native bodyless DELETE with CSRF protection")
				}
				if scenario != "still-present" {
					present = false
				}
				if scenario == "uncertain" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				fmt.Fprint(w, `{}`)
			}))
			defer server.Close()
			target, _ := url.Parse(server.URL)
			httpClient := server.Client()
			httpClient.Transport = routeTransport{target: target, transport: httpClient.Transport}
			client := service.NewClient(httpClient)
			vacancy, _ := domain.NewVacancyIDFromValue("1000000000")
			resume, _ := domain.NewResumeIDFromValue(alias)
			dir := t.TempDir()
			result, err := client.DeleteApplication(t.Context(), vacancy, resume, scenario != "preview", dir)
			if scenario == "preview" {
				if err != nil || deletes != 0 || result["applied"] != false || result["response_id"] != "8101" {
					t.Fatalf("withdrawal preview wrote or selected the wrong response: %v %v", result, err)
				}
				return
			}
			if scenario == "delete" || scenario == "still-present" || scenario == "uncertain" {
				if deletes != 1 {
					t.Fatalf("withdrawal was skipped or retried: deletes=%d err=%v", deletes, err)
				}
				backups, _ := filepath.Glob(filepath.Join(dir, "*.json"))
				if len(backups) != 1 {
					t.Fatal("withdrawal did not back up the existing application")
				}
				b, readErr := os.ReadFile(backups[0])
				info, statErr := os.Stat(backups[0])
				if readErr != nil || statErr != nil || info.Mode().Perm() != 0600 || !strings.Contains(string(b), "Existing letter") || strings.Contains(string(b), "SYNTHETIC_CSRF") {
					t.Fatal("withdrawal backup lost the letter, leaked CSRF or has unsafe permissions")
				}
			}
			if scenario == "delete" {
				if err != nil || result["deleted"] != true || result["verified"] != true || result["response_id"] != "8101" {
					t.Fatalf("withdrawal was not verified: %v %v", result, err)
				}
				return
			}
			if err == nil || result != nil {
				t.Fatalf("unsafe or uncertain withdrawal reported success: %v %v", result, err)
			}
			if scenario == "uncertain" {
				readback, readErr := client.Application(t.Context(), vacancy, resume)
				if readErr != nil || readback["submitted"] != false || deletes != 1 {
					t.Fatalf("uncertain deletion cannot be inspected without another write: %v %v", readback, readErr)
				}
			} else if scenario != "still-present" && deletes != 0 {
				t.Fatal("withdrawal wrote without an owned deletable existing response")
			}
		})
	}
}
