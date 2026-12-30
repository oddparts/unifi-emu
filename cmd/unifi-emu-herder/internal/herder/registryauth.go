package herder

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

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
func loginFor(ref string) (registryLogin, error) {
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
	user, secret, err := cfg.GetRegistryCredentials(host)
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
