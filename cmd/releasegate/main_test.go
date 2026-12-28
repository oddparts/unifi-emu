package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

// The fixtures are real answers cut down to the fields the gate reads: the
// forge's statuses for one commit and GitHub's ci run for another.
const (
	recorded = "b41f44b791017a5b344d782453053f3381a2eccf"
	mirrored = "e803247dc8d1903eb5429a25f356d10440372af8"
)

func fixture(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func recordedStatuses(t *testing.T) []status {
	t.Helper()
	var statuses []status
	if err := json.Unmarshal(fixture(t, "testdata/statuses.json"), &statuses); err != nil {
		t.Fatal(err)
	}
	return statuses
}

// api serves one page of statuses, then empty pages, and the given workflow
// runs.
func api(t *testing.T, statuses []status, runs []byte) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/runs") {
			_, _ = w.Write(runs)
			return
		}
		page := statuses
		if r.URL.Query().Get("page") != "1" {
			page = []status{}
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(server.Close)
	t.Setenv("GITHUB_API_URL", server.URL)
	t.Setenv("GITHUB_REPOSITORY", "owner/repo")
}

func TestMissingChecks(t *testing.T) {
	statuses := recordedStatuses(t)
	later := func(context, state string) []status {
		return append(slices.Clone(statuses), status{ID: 1 << 40, Context: context, Status: state})
	}

	for _, tc := range []struct {
		name     string
		statuses []status
		want     []string
	}{
		{"push run still going after the pull request passed", statuses, []string{"ci / test: pending"}},
		{"newest status wins", later("ci / test (push)", "success"), nil},
		{"skipped is not success", later("ci / lint (push)", "skipped"), []string{"ci / test: pending", "ci / lint: skipped"}},
		{"nothing at all", []status{}, suffixed(requiredChecks, ": none")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api(t, tc.statuses, nil)
			got, err := missingChecks(recorded)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("missing %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLivePassed(t *testing.T) {
	green := fixture(t, "testdata/github-runs.json")
	for _, tc := range []struct {
		name, sha string
		runs      []byte
		want      string
	}{
		{"passed", mirrored, green, ""},
		{"run of another commit", recorded, green, "none"},
		{"still running", mirrored, []byte(`{"workflow_runs":[{"id":1,"head_sha":"` + mirrored + `"}]}`), "none"},
		{"failed", mirrored, []byte(`{"workflow_runs":[{"id":1,"conclusion":"failure","head_sha":"` + mirrored + `"}]}`), "failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api(t, nil, tc.runs)
			err := livePassed(tc.sha)
			if (err == nil) != (tc.want == "") || (err != nil && !strings.HasSuffix(err.Error(), tc.want)) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func suffixed(names []string, suffix string) (out []string) {
	for _, n := range names {
		out = append(out, n+suffix)
	}
	return out
}

func mustGit(t *testing.T, args ...string) string {
	t.Helper()
	out, err := git(args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// repository leaves the test in a clone whose main has one pushed commit.
func repository(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "test")
		t.Setenv("GIT_"+who+"_EMAIL", "test@example.invalid")
	}
	origin, clone := t.TempDir(), t.TempDir()
	mustGit(t, "init", "-q", "--bare", "-b", "main", origin)
	mustGit(t, "clone", "-q", origin, clone)
	t.Chdir(clone)
	mustGit(t, "commit", "-q", "--allow-empty", "-m", "one")
	mustGit(t, "push", "-q", "origin", "HEAD:main")
	return mustGit(t, "rev-parse", "HEAD")
}

func TestCut(t *testing.T) {
	sha := repository(t)
	var statuses []status
	for i, check := range requiredChecks {
		statuses = append(statuses, status{ID: int64(i + 1), Context: check + " (pull_request)", Status: "success"})
	}

	api(t, statuses[1:], nil)
	if err := cut("v1.2.3", sha); err == nil || !strings.Contains(err.Error(), requiredChecks[0]) {
		t.Fatalf("cut with a check missing: %v", err)
	}
	if tags := mustGit(t, "ls-remote", "--tags", "origin"); tags != "" {
		t.Fatalf("a refused cut pushed %s", tags)
	}

	api(t, statuses, []byte(`{"workflow_runs":[{"id":1,"conclusion":"failure","head_sha":"`+sha+`"}]}`))
	for _, bad := range [][2]string{{"1.2.3", sha}, {"v1.2.3", sha[:12]}} {
		if err := cut(bad[0], bad[1]); err == nil {
			t.Errorf("cut %v passed", bad)
		}
	}
	t.Setenv("RELEASE_NOTES", "- a note")
	for _, tag := range []string{"v1.2.3", "cmd/unifi-emu-herder/v1.2.3"} {
		if err := cut(tag, sha); err != nil {
			t.Fatal(err)
		}
	}
	if object := mustGit(t, "cat-file", "tag", "v1.2.3"); !strings.Contains(object, "\n- a note\n") {
		t.Errorf("notes missing from the tag:\n%s", object)
	}
	// The root tag waits for the mirror's live run; the herder tag does not.
	if err := verify("v1.2.3"); err == nil || !strings.Contains(err.Error(), liveWorkflow) {
		t.Errorf("verify with a failed live run: %v", err)
	}
	if err := verify("cmd/unifi-emu-herder/v1.2.3"); err != nil {
		t.Error(err)
	}
	api(t, statuses, []byte(`{"workflow_runs":[{"id":1,"conclusion":"success","head_sha":"`+sha+`"}]}`))
	if err := verify("v1.2.3"); err != nil {
		t.Error(err)
	}
}

func TestVerifyRefuses(t *testing.T) {
	sha := repository(t)
	checked := "Checked-commit: " + sha
	mustGit(t, "tag", "v1.0.0")
	mustGit(t, "tag", "-a", "v1.0.1", "-m", "by hand")
	mustGit(t, "tag", "-a", "v1.0.2", "-m", "Checked-commit: "+strings.Repeat("0", 40))
	mustGit(t, "tag", "-a", "v1.0.3", "-m", checked)
	mustGit(t, "update-ref", "refs/tags/v2.0.0", "refs/tags/v1.0.3")
	mustGit(t, "checkout", "-q", "-b", "side")
	mustGit(t, "commit", "-q", "--allow-empty", "-m", "off main")
	mustGit(t, "tag", "-a", "v1.0.4", "-m", "Checked-commit: "+mustGit(t, "rev-parse", "HEAD"))
	mustGit(t, "push", "-q", "origin", "--tags")

	for tag, want := range map[string]string{
		"v1.0.0": "not an annotated tag",
		"v1.0.1": "no Checked-commit line",
		"v1.0.2": "but says Checked-commit",
		"v2.0.0": "made for another name",
		"v1.0.3": "checked out",
		"v1.0.4": "not on main",
	} {
		if err := verify(tag); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("verify %s: %v, want %q", tag, err, want)
		}
	}
}
