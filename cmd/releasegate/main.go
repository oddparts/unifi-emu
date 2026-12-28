// Command releasegate keeps a release on a commit whose checks passed.
//
//	releasegate cut <version> <commit>   on the forge: check, tag and push
//	                                     (RELEASE_NOTES goes in the tag)
//	releasegate verify <tag>             before publishing: refuse any other tag
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// requiredChecks are status contexts without their "(push)" or "(pull_request)"
// suffix.
var requiredChecks = []string{
	"ci / test",
	"ci / lint",
	"ci / yamllint",
}

// liveWorkflow boots real controllers in jobs that only the GitHub mirror runs
// on main, so verify asks GitHub for them rather than cut asking the forge.
const liveWorkflow = "ci.yaml"

var (
	versionRE = regexp.MustCompile(`^(cmd/unifi-emu-herder/)?v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)
	shaRE     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	checkedRE = regexp.MustCompile(`(?m)^Checked-commit: (.*)$`)
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "releasegate:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 3 && args[0] == "cut":
		return cut(args[1], args[2])
	case len(args) == 2 && args[0] == "verify":
		return verify(args[1])
	}
	return errors.New("usage: releasegate cut <version> <commit> | verify <tag>")
}

func cut(version, sha string) error {
	if !versionRE.MatchString(version) {
		return fmt.Errorf("%q is not a vX.Y.Z version", version)
	}
	if !shaRE.MatchString(sha) {
		return fmt.Errorf("%q is not a full commit sha", sha)
	}
	if err := onMain(sha); err != nil {
		return err
	}
	missing, err := missingChecks(sha)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("not tagging %s, %s lacks:\n  %s", version, sha, strings.Join(missing, "\n  "))
	}
	message := []string{"-m", version}
	if notes := os.Getenv("RELEASE_NOTES"); notes != "" {
		message = append(message, "-m", notes)
	}
	message = append(message, "-m", "Checked-commit: "+sha, sha)
	if _, err := git(append([]string{"tag", "-a", version}, message...)...); err != nil {
		return err
	}
	_, err = git("push", "origin", "refs/tags/"+version)
	return err
}

func verify(tag string) error {
	ref := "refs/tags/" + tag
	// actions/checkout can leave the tag it was triggered by lightweight.
	if _, err := git("fetch", "--force", "origin", ref+":"+ref); err != nil {
		return err
	}
	if kind, err := git("cat-file", "-t", ref); err != nil || kind != "tag" {
		return fmt.Errorf("%s is not an annotated tag (%s): cut releases with the cut release workflow", tag, kind)
	}
	object, err := git("cat-file", "tag", ref)
	if err != nil {
		return err
	}
	if !strings.Contains(object, "\ntag "+tag+"\n") {
		return fmt.Errorf("the tag object behind %s was made for another name", tag)
	}
	commit, err := git("rev-parse", ref+"^{commit}")
	if err != nil {
		return err
	}
	checked := checkedRE.FindAllStringSubmatch(object, -1)
	if len(checked) == 0 {
		return fmt.Errorf("%s has no Checked-commit line: cut releases with the cut release workflow", tag)
	}
	for _, line := range checked {
		if line[1] != commit {
			return fmt.Errorf("%s points at %s but says Checked-commit: %s", tag, commit, line[1])
		}
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != commit {
		return fmt.Errorf("checked out %s, but %s is %s", head, tag, commit)
	}
	if err := onMain(commit); err != nil {
		return err
	}
	// A herder tag publishes nothing, and its herder-module job checks it.
	if !strings.HasPrefix(tag, "v") {
		return nil
	}
	return livePassed(commit)
}

// livePassed reads the mirror's run of liveWorkflow on the push to main.
func livePassed(sha string) error {
	var runs struct {
		Runs []struct {
			ID         int64  `json:"id"`
			Conclusion string `json:"conclusion"`
			HeadSHA    string `json:"head_sha"`
		} `json:"workflow_runs"`
	}
	query := url.Values{"head_sha": {sha}, "branch": {"main"}, "event": {"push"}}
	if err := get("actions/workflows/"+liveWorkflow+"/runs?"+query.Encode(), &runs); err != nil {
		return err
	}
	var newest int64
	var conclusion string
	for _, r := range runs.Runs {
		if r.HeadSHA == sha && r.ID > newest {
			newest, conclusion = r.ID, r.Conclusion
		}
	}
	if conclusion != "success" {
		return fmt.Errorf("%s on main has not passed for %s: %s", liveWorkflow, sha, orNone(conclusion))
	}
	return nil
}

func onMain(sha string) error {
	if _, err := git("merge-base", "--is-ancestor", sha, "origin/main"); err != nil {
		return fmt.Errorf("%s is not on main: %w", sha, err)
	}
	return nil
}

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

type status struct {
	ID      int64  `json:"id"`
	Status  string `json:"status"`
	Context string `json:"context"`
}

// missingChecks lists what sha still needs. The newest result of each check
// wins, and only success counts.
func missingChecks(sha string) ([]string, error) {
	var statuses []status
	for page := 1; ; page++ {
		var batch []status
		if err := get(fmt.Sprintf("statuses/%s?limit=50&page=%d", sha, page), &batch); err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		statuses = append(statuses, batch...)
	}
	var missing []string
	for _, check := range requiredChecks {
		var newest status
		for _, s := range statuses {
			if (s.Context == check+" (push)" || s.Context == check+" (pull_request)") && s.ID > newest.ID {
				newest = s
			}
		}
		if newest.Status != "success" {
			missing = append(missing, check+": "+orNone(newest.Status))
		}
	}
	return missing, nil
}

func orNone(status string) string {
	if status == "" {
		return "none"
	}
	return status
}

// get reads from this repository's API, as the runner describes it.
func get(path string, into any) error {
	address := os.Getenv("GITHUB_API_URL") + "/repos/" + os.Getenv("GITHUB_REPOSITORY") + "/" + path
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "token "+os.Getenv("GITHUB_TOKEN"))
	client := &http.Client{Timeout: time.Minute}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", path, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(into)
}
