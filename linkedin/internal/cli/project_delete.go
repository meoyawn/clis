package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"strings"

	"github.com/meoyawn/clis/linkedin/internal/service"
)

const deleteProject = "com.linkedin.sdui.requests.profile.deleteProfileProjectForm"
const projectDeleteHelp = `Usage:
  linkedin profile project-delete <profile> --project-id ID --name NAME [--apply]

Preview or delete one project from your own profile. The exact project name guards
the deletion. LinkedIn has no undo: --apply first saves the project's form, cards and
the whole project list privately, sends one request, then verifies that only this
project left the list. Never retry an uncertain deletion without reading the list.
`

func runProjectDelete(ctx context.Context, args []string, store authStore, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("profile project-delete", flag.ContinueOnError)
	fs.SetOutput(errOut)
	id := fs.String("project-id", "", "exact project ID")
	name := fs.String("name", "", "exact project name")
	apply := fs.Bool("apply", false, "delete the requested project")
	args, err := parseFlags(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(out, projectDeleteHelp)
		return err
	}
	if err != nil {
		return err
	}
	if len(args) != 1 || !digits.MatchString(*id) || strings.HasPrefix(*id, "0") || *name == "" {
		return fmt.Errorf("one profile and the exact --project-id and --name are required; got ID %q and name %q", *id, *name)
	}
	ref, err := parseProfile(args[0])
	if err != nil {
		return err
	}
	c, err := newLinkedinClient(store)
	if err != nil {
		return err
	}
	result, err := c.deleteProfileProject(ctx, ref, *id, *name, *apply, profileBackupDir(store))
	if err != nil {
		return err
	}
	return writeJSON(out, result)
}

func (c *linkedinClient) deleteProfileProject(ctx context.Context, ref profileRef, id, name string, apply bool, backupDir string) (map[string]any, error) {
	self, err := c.mailbox(ctx)
	if err != nil {
		return nil, err
	}
	owner, err := c.profile(ctx, ref)
	if err != nil {
		return nil, err
	}
	if self != owner.ProfileURN {
		return nil, fmt.Errorf("project deletion only supports the signed-in owner")
	}
	projectsURL := owner.URL + "details/projects/"
	list, err := c.profileDocument(ctx, projectsURL)
	if err != nil {
		return nil, err
	}
	projects, err := projectIDs(list, owner.URL)
	if err != nil {
		return nil, err
	}
	if !projects[id] {
		return nil, fmt.Errorf("project %s is not in the owner's project list", id)
	}
	cards, err := projectMediaLinks(list, owner.URL, id)
	if err != nil {
		return nil, err
	}
	document, err := c.profileDocument(ctx, projectsURL+"edit/forms/"+id+"/")
	if err != nil {
		return nil, err
	}
	form, err := readProfileForm(document)
	if err != nil {
		return nil, err
	}
	media, err := profileFormAction(form.data, uploadProjectMedia)
	if err != nil {
		return nil, err
	}
	fields, _, err := projectEditFields(form, media, owner, id)
	if err != nil {
		return nil, err
	}
	if fields["name"] != name {
		return nil, fmt.Errorf("project %s is named %q, not %q; nothing deleted", id, fields["name"], name)
	}
	arguments, _ := media["requestedArguments"].(map[string]any)
	payload, _ := arguments["payload"].(map[string]any)
	if existing, ok := payload["existingMedia"].([]any); !ok || len(existing) != len(cards) {
		return nil, fmt.Errorf("project form has %d cards, rendered profile has %d; nothing deleted", len(existing), len(cards))
	}
	action, err := profileFormAction(form.data, deleteProject)
	if err != nil {
		return nil, err
	}
	if err := checkFormOwner(action, owner); err != nil {
		return nil, err
	}
	if bound := jsonStringAt(action, "requestedArguments", "payload", "projectId"); bound != id {
		return nil, fmt.Errorf("native deletion binds project %q, not %q; nothing deleted", bound, id)
	}
	result := map[string]any{"profile_url": owner.URL, "project_id": id, "name": name, "description": fields["description"], "cards": cards, "deleted": false}
	if !apply {
		return result, nil
	}
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(backupDir, "project-delete-*.json")
	if err != nil {
		return nil, err
	}
	record := f.Name()
	writeErr := writeJSON(f, map[string]any{"profile": owner, "project_id": id, "fields": fields, "cards": cards, "form": document, "projects": list})
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	response, err := c.sendProfileAction(ctx, form, action, projectEditScreen)
	if err != nil {
		return nil, fmt.Errorf("project deletion outcome uncertain; inspect %q before retrying: %w", record, err)
	}
	if err := os.WriteFile(record+".receipt", response, 0600); err != nil {
		return nil, err
	}
	if err := service.ValidateExperienceResponse(response); err != nil {
		return nil, fmt.Errorf("project deletion unconfirmed; inspect %q before retrying: %w", record, err)
	}
	after, err := c.profile(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("project deletion acknowledged but readback failed; do not resend: %w", err)
	}
	if !reflect.DeepEqual(owner.person, after.person) || owner.Summary != after.Summary {
		return nil, fmt.Errorf("project deleted but profile identity/About changed; inspect %q", record)
	}
	list, err = c.profileDocument(ctx, projectsURL)
	if err != nil {
		return nil, fmt.Errorf("project deletion acknowledged but readback failed; do not resend: %w", err)
	}
	remaining, err := projectIDs(list, owner.URL)
	if err != nil {
		return nil, err
	}
	delete(projects, id)
	if !maps.Equal(projects, remaining) {
		return nil, fmt.Errorf("project list after deletion is %v, expected %v; inspect %q", remaining, projects, record)
	}
	result["deleted"], result["verified"], result["record_path"] = true, true, record
	return result, os.WriteFile(record+".verified.json", mustJSON(result), 0600)
}

func projectIDs(document, ownerURL string) (map[string]bool, error) {
	urls, err := projectFormURLs(document, ownerURL)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for u := range urls {
		ids[strings.Trim(strings.TrimPrefix(u, ownerURL+"details/projects/edit/forms/"), "/")] = true
	}
	return ids, nil
}
