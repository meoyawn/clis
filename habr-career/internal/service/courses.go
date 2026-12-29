package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"

	"github.com/meoyawn/clis/habr-career/internal/domain"
	"golang.org/x/net/html"
)

const educationsPath = "/profile/educations"
const coursesPath = "/profile/additional_educations/"

var courseLink = regexp.MustCompile(`^` + coursesPath + `([1-9][0-9]*)$`)

// courseRows reads the additional-education rows that offer a native delete link.
func courseRows(p *page) ([]Object, error) {
	rows := []Object{}
	for _, link := range findAll(p.doc, func(n *html.Node) bool { return n.Data == "a" && attr(n, "data-method") == "delete" }) {
		match := courseLink.FindStringSubmatch(attr(link, "href"))
		if match == nil {
			continue
		}
		row := link.Parent
		for row != nil && !hasClass(row, "info") {
			row = row.Parent
		}
		if row == nil {
			return nil, fmt.Errorf("course %s has no recognizable native row; stopped", match[1])
		}
		course := Object{"id": match[1]}
		for key, class := range map[string]string{"title": "specialization", "period": "period", "description": "description"} {
			if n := find(row, func(n *html.Node) bool { return n.Data == "div" && hasClass(n, class) }); n != nil {
				course[key] = nodeText(n)
			}
		}
		if course["title"] == nil || course["title"] == "" {
			return nil, fmt.Errorf("course %s has no title; stopped", match[1])
		}
		rows = append(rows, course)
	}
	return rows, nil
}

// Courses lists the account's additional-education rows with their native IDs.
func (c *Client) Courses(ctx context.Context, id domain.ResumeID) (Object, error) {
	p, err := c.ownProfilePage(ctx, id, educationsPath)
	if err != nil {
		return nil, err
	}
	rows, err := courseRows(p)
	if err != nil {
		return nil, err
	}
	return Object{"resume_id": id.String(), "courses": rows}, nil
}

// profileExceptCourse is everything a course deletion must leave unchanged.
// It flattens the public course groups, because an emptied group disappears.
func profileExceptCourse(r *Resume, id string) (Object, bool) {
	content := otherAboutContent(r)
	content["about"] = object(object(r.Fields)["about"])["value"]
	groups, _ := object(content["additionalEducation"])["items"].([]any)
	others, found := []any{}, false
	for _, group := range groups {
		courses, _ := object(group)["courses"].([]any)
		for _, course := range courses {
			if number(object(course)["id"]) == id {
				found = true
				continue
			}
			others = append(others, Object{"platform": object(group)["title"], "course": course})
		}
	}
	content["additionalEducation"] = others
	return content, found
}

// DeleteCourse removes one additional-education row. The backup keeps its public
// title, dates, description and skills, so the row can be entered again.
func (c *Client) DeleteCourse(ctx context.Context, id domain.ResumeID, courseID domain.CourseID, apply bool, backupDir string) (Object, error) {
	p, err := c.ownProfilePage(ctx, id, educationsPath)
	if err != nil {
		return nil, err
	}
	rows, err := courseRows(p)
	if err != nil {
		return nil, err
	}
	var course Object
	others := []Object{}
	for _, row := range rows {
		if row["id"] == courseID.String() {
			course = row
		} else {
			others = append(others, row)
		}
	}
	if course == nil || p.csrf == "" {
		return nil, fmt.Errorf("resume %q has no deletable course %s; no write attempted", id.String(), courseID.String())
	}
	result := Object{"resume_id": id.String(), "course": course, "applied": false}
	if !apply {
		return result, nil
	}
	before, err := c.Resume(ctx, id)
	if err != nil {
		return nil, err
	}
	baseline, found := profileExceptCourse(before, courseID.String())
	if !found {
		return nil, fmt.Errorf("course %s is missing from the public profile; no write attempted", courseID.String())
	}
	backup, err := saveBackup(backupDir, "course-"+courseID.String(), Object{"course": course, "resume": before})
	if err != nil {
		return nil, err
	}
	// The native link submits a hidden Rails form as a document navigation.
	form := url.Values{"_method": {"delete"}, "authenticity_token": {p.csrf}}
	if err := c.postDocument(ctx, coursesPath+courseID.String(), educationsPath, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), educationsPath, "/"+id.String()); err != nil {
		return nil, fmt.Errorf("deleting course %s may be uncertain: %w; backup %q; use resume courses before any retry", courseID.String(), err, backup)
	}
	p, err = c.ownProfilePage(ctx, id, educationsPath)
	if err != nil {
		return nil, fmt.Errorf("course %s delete sent but readback failed: %w; backup %q; do not repeat", courseID.String(), err, backup)
	}
	saved, err := courseRows(p)
	if err != nil || !reflect.DeepEqual(saved, others) {
		return nil, fmt.Errorf("course %s deletion is not confirmed by the native list (%v); backup %q; inspect before retrying", courseID.String(), err, backup)
	}
	after, err := c.Resume(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("course %s was deleted but the profile readback failed: %w; backup %q", courseID.String(), err, backup)
	}
	current, found := profileExceptCourse(after, courseID.String())
	if found || !reflect.DeepEqual(baseline, current) {
		return nil, fmt.Errorf("course %s is still public or another profile section changed; compare with backup %q", courseID.String(), backup)
	}
	result["applied"], result["deleted"], result["verified"], result["backup_path"] = true, true, true, backup
	return result, nil
}

// postDocument submits a native form the way a page navigation does. Habr answers
// with a redirect; only a landing page of this form counts as success.
func (c *Client) postDocument(ctx context.Context, path, referer, contentType string, body io.Reader, landings ...string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, Origin+path, body)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Accept", "text/html")
	request.Header.Set("Origin", Origin)
	request.Header.Set("Referer", Origin+referer)
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		return nil
	}
	if response.StatusCode == http.StatusFound || response.StatusCode == http.StatusSeeOther {
		next, err := request.URL.Parse(response.Header.Get("Location"))
		if response.Header.Get("Location") != "" && err == nil && next.Scheme == "https" && next.Host == "career.habr.com" && next.User == nil {
			for _, landing := range landings {
				if next.Path == landing {
					return nil
				}
			}
		}
	}
	return &HTTPError{Method: http.MethodPost, URL: Origin + path, Status: response.StatusCode, RetryAfter: response.Header.Get("Retry-After")}
}
