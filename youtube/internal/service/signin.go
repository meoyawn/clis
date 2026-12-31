package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/meoyawn/clis/youtube/internal/domain"
)

const uploadScope = "https://www.googleapis.com/auth/youtube.upload"

// SignIn trades the account's refresh token for an access token. Errors never
// hold a value from the file.
func (c *Client) SignIn(ctx context.Context, home string, account domain.Account) error {
	path := filepath.Join(home, ".secrets", account.String(), "youtube.env")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read the sign-in of account %q: %w", account, err)
	}
	keys := map[string]string{}
	for line := range strings.Lines(string(data)) {
		name, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && !strings.HasPrefix(name, "#") {
			keys[name] = strings.Trim(value, `"'`)
		}
	}
	form := url.Values{"grant_type": {"refresh_token"}}
	for name, field := range map[string]string{
		"YOUTUBE_CLIENT_ID":     "client_id",
		"YOUTUBE_CLIENT_SECRET": "client_secret",
		"YOUTUBE_REFRESH_TOKEN": "refresh_token",
	} {
		if keys[name] == "" {
			return fmt.Errorf("%s has no %s", path, name)
		}
		form.Set(field, keys[name])
	}
	body := form.Encode()
	got, err := c.send(ctx, http.MethodPost, tokenURL, http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, strings.NewReader(body), int64(len(body)))
	if err != nil {
		return fmt.Errorf("sign in to YouTube: %w", err)
	}
	if got.status != http.StatusOK {
		return fmt.Errorf("YouTube refused the sign-in of account %q: %w", account, got.why())
	}
	var token struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	if json.Unmarshal(got.body, &token) != nil || token.AccessToken == "" {
		return errors.New("YouTube answered the sign-in without an access token")
	}
	if !slices.Contains(strings.Fields(token.Scope), uploadScope) {
		return fmt.Errorf("the sign-in of account %q can't upload to YouTube", account)
	}
	c.token = token.AccessToken
	return nil
}
