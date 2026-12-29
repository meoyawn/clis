package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise SweetCookie's real JSON importer and the CLI's complete lifecycle;
// no browser access or HTTP is needed for cookie management.
func TestAuthCookieLifecycle(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LINKEDIN_CONFIG_DIR", filepath.Join(dir, "config"))
	file := filepath.Join(dir, "input.json")
	if err := os.WriteFile(file, []byte(`[
		{"name":"li_at","value":"secret-token","domain":".www.linkedin.com","path":"/","secure":true,"httpOnly":true},
		{"name":"JSESSIONID","value":"\"ajax:test\"","domain":".www.linkedin.com","path":"/","secure":true},
		{"name":"bcookie","value":"browser-identity","domain":".linkedin.com","path":"/","secure":true},
		{"name":"dfpfpt","value":"device-fingerprint","domain":".linkedin.com","path":"/","secure":true,"httpOnly":true},
		{"name":"unrelated","value":"must-not-be-saved","domain":".example.com","path":"/"}
	]`), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	invoke := func(args ...string) authStatus {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if err := run(context.Background(), args, &stdout, &stderr); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"secret-token", "ajax:test", "browser-identity", "device-fingerprint", "must-not-be-saved"} {
			if strings.Contains(stdout.String(), secret) {
				t.Fatalf("cookie value %q leaked to stdout", secret)
			}
		}
		var status authStatus
		if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	if invoke("auth", "status").Authenticated {
		t.Fatal("fresh config was authenticated")
	}
	if status := invoke("auth", "login", "--cookies-file", file); !status.Authenticated || status.Source != "inline" {
		t.Fatalf("import status = %+v", status)
	}
	store := authStore{dir: os.Getenv("LINKEDIN_CONFIG_DIR")}
	saved, err := store.load()
	if err != nil || saved.LIAT != "secret-token" || saved.JSessionID != "ajax:test" {
		t.Fatalf("saved session differs from imported cookies: %v", err)
	}
	names := map[string]string{}
	for _, c := range saved.Cookies {
		names[c.Name] = c.Value
	}
	if len(saved.Cookies) != 4 || names["li_at"] != "secret-token" || names["JSESSIONID"] != `"ajax:test"` || names["bcookie"] != "browser-identity" || names["dfpfpt"] != "device-fingerprint" {
		t.Fatalf("saved browser cookies = %d entries, names %v", len(saved.Cookies), names)
	}
	if _, ok := names["unrelated"]; ok {
		t.Fatal("saved a cookie for another site")
	}
	info, err := os.Stat(store.path())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("cookie file permissions = %o; want 600", info.Mode().Perm())
	}
	if !invoke("auth", "status").Authenticated {
		t.Fatal("saved cookies were not recognized")
	}
	if invoke("auth", "logout").Authenticated || invoke("auth", "status").Authenticated {
		t.Fatal("logout retained cookies")
	}
}

func TestInvalidInputsFailBeforeAuthentication(t *testing.T) {
	t.Setenv("LINKEDIN_CONFIG_DIR", t.TempDir())
	for _, args := range [][]string{
		{"companies", "people", "example-company", "--limit", "0"},
		{"companies", "people", "example-company", "--start=-1"},
		{"companies", "people", "https://example.com/company/test"},
		{"companies", "people", "example-company,other"},
		{"companies", "jobs"},
		{"companies", "jobs", "example-company", "second-company"},
		{"companies", "jobs", "example-company", "--limit=0"},
		{"companies", "jobs", "example-company", "--start=-1"},
		{"companies", "jobs", "https://example.com/company/test/jobs/"},
		{"people", "search"},
		{"people", "search", "valid query", "  "},
		{"people", "search", "example", "--limit=0"},
		{"people", "search", "example", "--limit=11"},
		{"people", "profile", "https://example.com/in/person"},
		{"people", "profile", "urn:li:fsd_profile:bad,id"},
		{"people", "profile", "https://www.linkedin.com/in/example-person/posts/"},
		{"people", "mutuals", "example-person", "--limit=0"},
		{"people", "mutuals", "example-person", "--limit=11"},
		{"people", "mutuals", "example-person,other"},
		{"people", "connect"},
		{"people", "connect", "example-person", "another-person"},
		{"people", "connect", "https://example.com/in/person", "--send"},
		{"auth", "login", "--browser", "unknown"},
		{"auth", "login", "--cookies-file", "file", "--browser", "chrome"},
		{"auth", "status", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := run(context.Background(), args, &out, &errOut)
			if err == nil || strings.Contains(err.Error(), "no saved cookies") || out.Len() != 0 {
				t.Fatalf("invalid input was not rejected before auth: %v; stdout=%s", err, out.String())
			}
		})
	}
}
