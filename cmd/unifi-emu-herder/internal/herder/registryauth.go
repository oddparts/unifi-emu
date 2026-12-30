package herder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/cpuguy83/dockercfg"
	"github.com/distribution/reference"
	"github.com/moby/moby/api/pkg/authconfig"
	"github.com/moby/moby/api/types/registry"
)

// registryLogin is what `docker login` stored for one registry. The zero
// value pulls anonymously.
type registryLogin struct {
	header string // the X-Registry-Auth value
	secret string
}

// resolveLogin is loginFor, replaced by tests that must not read real logins.
var resolveLogin = loginFor

// loginFor reads the login for ref's registry from DOCKER_AUTH_CONFIG or the
// docker config file, credential helpers included. Its errors carry no detail:
// a failed helper's error quotes the helper's output.
func loginFor(ctx context.Context, ref string) (registryLogin, error) {
	named, err := reference.ParseNormalizedNamed(ref)
	if err != nil {
		return registryLogin{}, nil // the daemon reports a bad reference better
	}
	host := dockercfg.ResolveRegistryHost(reference.Domain(named))
	cfg, err := dockerConfig()
	if errors.Is(err, fs.ErrNotExist) {
		return registryLogin{}, nil
	}
	if err != nil {
		return registryLogin{}, errors.New("the docker config file is not readable")
	}
	user, secret, err := credentials(ctx, cfg, host)
	if err != nil {
		return registryLogin{}, errors.New("the stored docker login is not readable")
	}
	if secret == "" {
		return registryLogin{}, nil
	}
	auth := registry.AuthConfig{ServerAddress: host, Username: user, Password: secret}
	if user == "" {
		auth = registry.AuthConfig{ServerAddress: host, IdentityToken: secret}
	}
	header, err := authconfig.Encode(auth)
	if err != nil {
		return registryLogin{}, errors.New("the stored docker login is not usable")
	}
	return registryLogin{header: header, secret: secret}, nil
}

func dockerConfig() (dockercfg.Config, error) {
	if env := os.Getenv("DOCKER_AUTH_CONFIG"); env != "" {
		var cfg dockercfg.Config
		return cfg, json.Unmarshal([]byte(env), &cfg)
	}
	return dockercfg.LoadDefaultConfig()
}

// maxHelperReply bounds what is read from a credential helper.
const maxHelperReply = 64 << 10

// credentials is cfg.GetRegistryCredentials with helpers run under ctx:
// dockercfg cannot stop one, and a locked keychain can hold it forever.
func credentials(ctx context.Context, cfg dockercfg.Config, host string) (string, string, error) {
	if helper, ok := cfg.CredentialHelpers[host]; ok {
		return askHelper(ctx, helper, host)
	}
	if cfg.CredentialsStore != "" {
		user, secret, err := askHelper(ctx, cfg.CredentialsStore, host)
		if err != nil || user != "" || secret != "" {
			return user, secret, err
		}
	}
	if _, ok := cfg.AuthConfigs[host]; !ok {
		return askHelper(ctx, platformHelper(), host)
	}
	// What is left is in the file itself, so no helper runs.
	cfg.CredentialHelpers, cfg.CredentialsStore = nil, ""
	return cfg.GetRegistryCredentials(host)
}

func platformHelper() string {
	switch runtime.GOOS {
	case "linux":
		if _, err := exec.LookPath("pass"); err == nil {
			return "pass"
		}
		return "secretservice"
	case "darwin":
		return "osxkeychain"
	case "windows":
		return "wincred"
	}
	return ""
}

// askHelper runs docker-credential-<name> get. A helper that is not
// installed, or has nothing for host, is no login rather than an error.
func askHelper(ctx context.Context, name, host string) (string, string, error) {
	path, err := exec.LookPath("docker-credential-" + name)
	if errors.Is(err, exec.ErrNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	reply := &cappedBuffer{}
	cmd := exec.CommandContext(ctx, path, "get")
	cmd.Stdin = strings.NewReader(host)
	cmd.Stdout = reply
	// A helper's own children can hold the pipe open after it is killed.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if strings.TrimSpace(reply.String()) == "credentials not found in native keychain" {
			return "", "", nil
		}
		return "", "", err
	}
	var got struct{ Username, Secret string }
	if err := json.Unmarshal(reply.Bytes(), &got); err != nil {
		return "", "", err
	}
	if got.Username == "<token>" {
		got.Username = "" // the secret is an identity token
	}
	return got.Username, got.Secret, nil
}

type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxHelperReply {
		return 0, errors.New("the credential helper's reply is too long")
	}
	return b.Buffer.Write(p)
}

// ReadFrom would otherwise be promoted and fill the buffer past the cap.
func (b *cappedBuffer) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, r)
}

// scrub removes the login from an error a daemon or registry sent back.
func (l registryLogin) scrub(err error) error {
	if err == nil || l.secret == "" {
		return err
	}
	clean := strings.NewReplacer(l.header, redactedSecret, l.secret, redactedSecret).Replace(err.Error())
	if clean == err.Error() {
		return err
	}
	return errors.New(clean)
}
