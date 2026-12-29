package service

import (
	"net/url"
	"reflect"
	"slices"
	"testing"
)

func TestPrintedProfessionalSkillsMustMatchTheOrderedForm(t *testing.T) {
	rows := []any{Object{"id": float64(1), "title": "Go"}, Object{"id": float64(2), "title": "Docker"}}
	for _, tc := range []struct {
		line string
		want bool
	}{{"Go • Docker", true}, {"Docker • Go", false}, {"Go", false}} {
		r := &Resume{User: Object{"skills": rows}, Text: "Профессиональные навыки\n" + tc.line + "\nЗнание языков\n"}
		err := verifyProfileSkillNames(r, []string{"", "1", "2"}, []any{"Docker"}, nil)
		if (err == nil) != tc.want {
			t.Errorf("%q: %v", tc.line, err)
		}
	}
}

func TestRemovedSkillsLeaveTheRestInOrder(t *testing.T) {
	rows := []any{Object{"id": float64(1), "title": "Golang"}, Object{"id": float64(2), "title": "Rust"}, Object{"id": float64(3), "title": "SQLite"}}
	selected := func() url.Values { return url.Values{profileSkillsField: {"", "1", "2", "3"}} }

	fields := selected()
	if err := removeProfileSkills(fields, rows, []any{"rust"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"", "1", "3"}; !slices.Equal(fields[profileSkillsField], want) {
		t.Errorf("got %q, want %q", fields[profileSkillsField], want)
	}
	if err := removeProfileSkills(selected(), rows, []any{"Haskell"}); err == nil {
		t.Error("removing a skill the profile lacks must fail before any write")
	}

	r := &Resume{User: Object{"skills": rows}, Text: "Профессиональные навыки\nGolang • Rust • SQLite\nЗнание языков\n"}
	if err := verifyProfileSkillNames(r, []string{"", "1", "2", "3"}, nil, []any{"Rust"}); err == nil {
		t.Error("a skill still shown after removal must fail verification")
	}
	if _, err := NormalizeSpecializationPatch(Object{"add_skills": []any{"Go"}, "remove_skills": []any{"go"}}); err == nil {
		t.Error("adding and removing the same skill must be rejected")
	}
}

func TestEmployerBlogCountersAreNotProfileChanges(t *testing.T) {
	resume := func(subscribers int, message string) *Resume {
		return &Resume{User: Object{}, Fields: Object{"companies": Object{"items": []any{Object{
			"title": "Employer", "habrahabr_info": Object{"subscribersCount": subscribers}, "positions": []any{Object{"message": message}},
		}}}}}
	}
	before := specializationResumeContent(resume(10, "Shipped the app."))
	if !reflect.DeepEqual(before, specializationResumeContent(resume(12, "Shipped the app."))) {
		t.Error("a changed subscriber counter must not count as a profile change")
	}
	if reflect.DeepEqual(before, specializationResumeContent(resume(10, "Something else."))) {
		t.Error("a changed job description must count as a profile change")
	}
}
