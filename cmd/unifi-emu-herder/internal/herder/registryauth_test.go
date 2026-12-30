package herder

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/pkg/authconfig"
	"github.com/moby/moby/api/types/image"
)

const (
	privateImage   = "registry.example/lab/emu:1.0.0"
	registrySecret = "s3cr3t-registry-token"
)

// dockerLogin installs a docker config file, as `docker login` writes it.
func dockerLogin(t *testing.T, config string) {
	t.Helper()
	previous := resolveLogin
	resolveLogin = loginFor
	t.Cleanup(func() { resolveLogin = previous })
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("DOCKER_AUTH_CONFIG", "")
	// A registry the config does not name goes to the platform's helper.
	for _, helper := range []string{"pass", "secretservice", "osxkeychain"} {
		stub := "#!/bin/sh\necho 'credentials not found in native keychain'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(dir, "docker-credential-"+helper), []byte(stub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
}

func basicLogin(host string) string {
	pair := base64.StdEncoding.EncodeToString([]byte("robot:" + registrySecret))
	return `{"auths":{"` + host + `":{"auth":"` + pair + `"}}}`
}

// credentialHelper puts a docker-credential-lab program on PATH.
func credentialHelper(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "docker-credential-lab")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dockerLogin(t, `{"credHelpers":{"registry.example":"lab"}}`)
}

func pullOne(t *testing.T, ref string, api *fakeDocker) error {
	t.Helper()
	return PullAndInspect(context.Background(), api, buildPlan(t, ids("USM8P"), RuntimeConfig{}, ref))
}

func TestPullSendsTheDockerLogin(t *testing.T) {
	const helperReply = `echo '{"Username":"robot","Secret":"` + registrySecret + `"}'`
	cases := map[string]struct {
		ref   string
		setup func(*testing.T)
		user  string
		token bool
	}{
		"config file": {ref: privateImage, user: "robot",
			setup: func(t *testing.T) { dockerLogin(t, basicLogin("registry.example")) }},
		"Docker Hub": {ref: "lab/emu:1.0.0", user: "robot",
			setup: func(t *testing.T) { dockerLogin(t, basicLogin("https://index.docker.io/v1/")) }},
		"environment": {ref: privateImage, user: "robot",
			setup: func(t *testing.T) {
				dockerLogin(t, `{}`)
				t.Setenv("DOCKER_AUTH_CONFIG", basicLogin("registry.example"))
			}},
		"credential helper": {ref: privateImage, user: "robot",
			setup: func(t *testing.T) { credentialHelper(t, helperReply) }},
		"identity token": {ref: privateImage, token: true,
			setup: func(t *testing.T) {
				credentialHelper(t, strings.Replace(helperReply, "robot", "<token>", 1))
			}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tc.setup(t)
			api := &fakeDocker{images: map[string]image.InspectResponse{tc.ref: healthyImage()}}
			if err := pullOne(t, tc.ref, api); err != nil {
				t.Fatal(err)
			}
			got, err := authconfig.Decode(api.pullAuth[0])
			if err != nil {
				t.Fatal(err)
			}
			secret := got.Password
			if tc.token {
				secret = got.IdentityToken
			}
			if got.Username != tc.user || secret != registrySecret {
				t.Error("the pull did not carry the stored login")
			}
		})
	}
}

// Another registry's login must not leave with the pull.
func TestPullWithoutALoginIsAnonymous(t *testing.T) {
	dockerLogin(t, basicLogin("other.example"))
	for _, ref := range []string{privateImage, "localhost/emu:dev", "lab/emu:1.0.0"} {
		api := &fakeDocker{images: map[string]image.InspectResponse{ref: healthyImage()}}
		if err := pullOne(t, ref, api); err != nil {
			t.Fatal(err)
		}
		if api.pullAuth[0] != "" {
			t.Errorf("pull of %s carried a login for another registry", ref)
		}
	}
}

func TestPullFailureNeverShowsTheLogin(t *testing.T) {
	dockerLogin(t, basicLogin("registry.example"))
	login, err := loginFor(context.Background(), privateImage)
	if err != nil {
		t.Fatal(err)
	}
	api := &fakeDocker{pullErr: errors.New("denied: " + login.header + " " + registrySecret)}
	err = pullOne(t, privateImage, api)
	assertFailure(t, err, CodeImagePullFailed, PhasePull)
	assertNoLogin(t, err, login.header)
}

// A credential helper that fails may print the credential first.
func TestUnreadableLoginIsReportedWithoutItsOutput(t *testing.T) {
	credentialHelper(t, "echo "+registrySecret+"; echo "+registrySecret+" >&2; exit 1")
	api := &fakeDocker{pullErr: errors.New("unauthorized")}
	err := pullOne(t, privateImage, api)
	assertFailure(t, err, CodeImagePullFailed, PhasePull)
	assertNoLogin(t, err)
	if !strings.Contains(err.Error(), "docker login is not readable") {
		t.Errorf("error %q does not say the login was the problem", err)
	}
}

// A keychain waiting to be unlocked never answers, and one that floods
// stdout must not be read without end.
func TestStuckCredentialHelperDoesNotOutlastStartup(t *testing.T) {
	for name, script := range map[string]string{
		"hangs":         "exec sleep 30",
		"hangs, forked": "sleep 30",
		"floods":        "exec yes",
	} {
		t.Run(name, func(t *testing.T) {
			credentialHelper(t, script)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			api := &fakeDocker{images: map[string]image.InspectResponse{privateImage: healthyImage()}}
			plan := buildPlan(t, ids("USM8P"), RuntimeConfig{}, privateImage)
			started := time.Now()
			err := PullAndInspect(ctx, api, plan)
			if took := time.Since(started); took > 5*time.Second {
				t.Fatalf("the pull took %s", took)
			}
			if name != "floods" {
				assertFailure(t, err, CodeStartupTimeout, PhasePull)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func assertNoLogin(t *testing.T, err error, more ...string) {
	t.Helper()
	for ; err != nil; err = errors.Unwrap(err) {
		for _, secret := range append(more, registrySecret) {
			if strings.Contains(err.Error(), secret) {
				t.Fatal("the error shows the login")
			}
		}
	}
}
