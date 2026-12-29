package herder

import (
	"errors"
	"strings"
)

// RuntimeConfigVersion is the only runtime-config version the herder accepts.
const RuntimeConfigVersion = 1

// RuntimeConfig is the --runtime-config file: the models that run their own
// image instead of the synthetic one. The herder strict-decodes it.
type RuntimeConfig struct {
	Version int                     `json:"version"`
	Models  map[string]ModelRuntime `json:"models"`
}

// ModelRuntime routes one model to a digest-pinned image and the smallest
// capability set Docker must restore on top of a full drop.
type ModelRuntime struct {
	Image  string   `json:"image"`
	CapAdd []string `json:"cap_add"`
}

// CheckImage requires a repository@sha256:<64 lowercase hex> reference. A tag
// can move under the runner; a digest cannot.
func CheckImage(image string) error {
	repo, digest, ok := strings.Cut(image, "@")
	if !ok || repo == "" {
		return errors.New("has no digest-pinned image")
	}
	hex, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hex) != 64 {
		return errors.New("needs a sha256 digest of 64 lowercase hexadecimal characters")
	}
	if strings.Trim(hex, "0123456789abcdef") != "" {
		return errors.New("image digest is not lowercase hexadecimal")
	}
	return nil
}

// Adding an entry is a public code review: the runtime file decides which
// models get an image of their own, never what that image may do.
var capabilities = map[string]bool{
	"CHOWN": true, "DAC_OVERRIDE": true, "DAC_READ_SEARCH": true, "FOWNER": true,
	"KILL": true, "MKNOD": true, "NET_ADMIN": true, "NET_BIND_SERVICE": true,
	"NET_RAW": true, "SETGID": true, "SETUID": true, "SYS_ADMIN": true,
	"SYS_CHROOT": true, "SYS_PTRACE": true, "SYS_RESOURCE": true,
}

// CapabilityAllowed reports whether a ModelRuntime may ask for the capability.
func CapabilityAllowed(name string) bool { return capabilities[name] }
