package itest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	emu "oddparts.dev/unifi-emu"
	"oddparts.dev/unifi-emu/internal/dockerhost"
)

// repoRoot is the checkout root, relative to this package. The emulator image
// builds from there, and the evidence directory sits there so a failed run
// leaves it in the same place whichever package ran it.
const repoRoot = ".."

// Images from unifi-containers' pins.json, by digest because the tags are
// rebuilt in place. Network 11 ships only inside UniFi OS Server 6.
const (
	defaultClassicImage   = "ghcr.io/oddparts/unifi-network:10.6.111-sim@sha256:6aa8dacc2ee2c95a3873cd1fed19c36292ba9ee1a15316e6300832e1fbdbba1f"                // renovate: datasource=docker
	defaultUOSImage       = "ghcr.io/oddparts/unifi-os-server:10.6.109-uos6.0.24-seeded@sha256:3a6855d916ad342193e324ea31990a2e2fb9ba8a5f2fbf92085170da755f5152" // renovate: datasource=docker
	defaultNetwork11Image = "ghcr.io/oddparts/unifi-os-server:11.1.61-uos6.0.24-seeded@sha256:56199c44b76d9f2139602271b013cfd17fdb5cc1b7698e3632a53dc942f0fa50"  // renovate: datasource=docker
)

type itestImages struct {
	classic   string
	uos       string
	network11 string
	emulator  string
}

func loadITestImages() itestImages {
	return itestImages{
		classic:   envOrDefault("UNIFI_EMU_ITEST_CLASSIC_IMAGE", defaultClassicImage),
		uos:       envOrDefault("UNIFI_EMU_ITEST_UOS_IMAGE", defaultUOSImage),
		network11: envOrDefault("UNIFI_EMU_ITEST_NETWORK11_IMAGE", defaultNetwork11Image),
		emulator:  os.Getenv("UNIFI_EMU_ITEST_EMULATOR_IMAGE"),
	}
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func evidenceDir(testName string) string {
	var normalized strings.Builder
	underscore := false
	for _, r := range strings.ToLower(testName) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			normalized.WriteRune(r)
			underscore = false
			continue
		}
		if !underscore && normalized.Len() > 0 {
			normalized.WriteByte('_')
			underscore = true
		}
	}
	return filepath.Join(repoRoot, "tmp", "itest", strings.Trim(normalized.String(), "_"))
}

// discoverDockerHost finds the daemon the docker CLI would use, then falls
// back to colima's default socket for a colima host with no context set.
func discoverDockerHost(getenv func(string) string, home string, socketExists func(string) bool) (string, error) {
	ep, err := dockerhost.Resolve(getenv, home)
	if err != nil {
		return "", err
	}
	if ep.Host != "" {
		return ep.Host, nil
	}
	colima := filepath.Join(home, ".colima", "default", "docker.sock")
	if socketExists(colima) {
		return "unix://" + colima, nil
	}
	return "", nil
}

func writeJSON(path string, value any) error {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o644)
}

// baseEmulatorRequest builds the container request common to every launch
// mode: the shared network, the -inform command, and the emulator image
// (built from the checkout unless a prebuilt one is selected).
func baseEmulatorRequest(networkName string, images itestImages, informURL string) testcontainers.ContainerRequest {
	request := testcontainers.ContainerRequest{
		Networks: []string{networkName},
		Cmd:      []string{"-inform", informURL},
	}
	if images.emulator == "" {
		request.FromDockerfile = testcontainers.FromDockerfile{
			Context:    repoRoot,
			Dockerfile: "Containerfile",
			Repo:       "unifi-emu-itest",
			Tag:        strings.ReplaceAll(networkName, "_", "-"),
			BuildArgs:  emulatorBuildArgs(runtime.GOARCH),
		}
	} else {
		request.Image = images.emulator
	}
	return request
}

// itestMACBase and itestIPBase pin the emulator's SIM_MODELS expansion so the
// caller can predict each device's MAC (base + index + 1). They match the
// emulator's own defaults but are set explicitly to keep the contract local.
const (
	itestMACBase = "00:27:22:e0:00:00"
	itestIPBase  = "192.168.1.100"
)

// emulatorModelsRequest launches the emulator from a terse SIM_MODELS list,
// exercising the CLI's model-list selector and MAC/IP auto-expansion end to
// end. SIM_DEVICES would bypass both.
func emulatorModelsRequest(networkName string, images itestImages, informURL, modelsCSV string) testcontainers.ContainerRequest {
	request := baseEmulatorRequest(networkName, images, informURL)
	request.Env = map[string]string{
		"SIM_MODELS":   modelsCSV,
		"SIM_MAC_BASE": itestMACBase,
		"SIM_IP_BASE":  itestIPBase,
	}
	return request
}

// flagsExpress reports whether every field this spec sets has a matching
// single-device CLI flag. Add a DeviceSpec field with no flag and this
// returns false, which routes the spec to SIM_DEVICES rather than losing it.
func flagsExpress(spec emu.DeviceSpec) bool {
	return spec.FWCaps == nil && len(spec.SSIDs) == 0 && spec.Ports == 0
}

func emulatorContainerRequest(
	networkName string,
	images itestImages,
	informURL string,
	specs []emu.DeviceSpec,
) testcontainers.ContainerRequest {
	request := baseEmulatorRequest(networkName, images, informURL)

	// One device goes through the CLI flags, which is the point: it
	// exercises the single-device path end to end. But the flags cannot
	// express every spec field, and a field they drop is dropped in
	// silence -- a test then runs green having measured the default
	// instead of what it asked for. Anything the flags cannot carry
	// takes the SIM_DEVICES route instead.
	if len(specs) == 1 && flagsExpress(specs[0]) {
		spec := specs[0]
		request.Cmd = append(request.Cmd,
			"-mac", spec.MAC,
			"-model", spec.Model,
			"-ip", spec.IP,
		)
		if spec.Type != "" {
			request.Cmd = append(request.Cmd, "-type", spec.Type)
		}
		if spec.ModelDisplay != "" {
			request.Cmd = append(request.Cmd, "-model-display", spec.ModelDisplay)
		}
		if spec.Version != "" {
			request.Cmd = append(request.Cmd, "-version", spec.Version)
		}
		if spec.Name != "" {
			request.Cmd = append(request.Cmd, "-name", spec.Name)
		}
		return request
	}

	encoded, err := json.Marshal(specs)
	if err != nil {
		panic("marshal static integration device specs: " + err.Error())
	}
	request.Env = map[string]string{"SIM_DEVICES": string(encoded)}
	return request
}

// emulatorAdoptRequest launches the emulator with its own adoption switched
// on, so the container drives the fleet to connected and the test issues no
// adopt of its own.
//
// adoptURL is the controller's API port on the shared container network —
// a different port from the inform URL, and the one thing adoption needs
// that informing does not.
func emulatorAdoptRequest(
	networkName string,
	images itestImages,
	informURL string,
	specs []emu.DeviceSpec,
	adoptURL, user, password string,
) testcontainers.ContainerRequest {
	request := emulatorContainerRequest(networkName, images, informURL, specs)
	// A single-device fleet rides on the command line and leaves Env unset;
	// a multi-device one already holds SIM_DEVICES, which must survive.
	if request.Env == nil {
		request.Env = map[string]string{}
	}
	request.Env["SIM_ADOPT"] = "1"
	request.Env["SIM_ADOPT_URL"] = adoptURL
	request.Env["SIM_ADOPT_USERNAME"] = user
	request.Env["SIM_ADOPT_PASSWORD"] = password
	return request
}

func emulatorBuildArgs(goarch string) map[string]*string {
	buildPlatform := "linux/" + goarch
	targetOS := "linux"
	targetArch := goarch
	return map[string]*string{
		"BUILDPLATFORM": &buildPlatform,
		"TARGETOS":      &targetOS,
		"TARGETARCH":    &targetArch,
	}
}

func TestLoadITestImagesUsesOverrides(t *testing.T) {
	t.Setenv("UNIFI_EMU_ITEST_CLASSIC_IMAGE", "example/classic:test")
	t.Setenv("UNIFI_EMU_ITEST_UOS_IMAGE", "example/uos:test")
	t.Setenv("UNIFI_EMU_ITEST_NETWORK11_IMAGE", "example/network11:test")
	t.Setenv("UNIFI_EMU_ITEST_EMULATOR_IMAGE", "example/emu:test")

	got := loadITestImages()
	want := itestImages{
		classic:   "example/classic:test",
		uos:       "example/uos:test",
		network11: "example/network11:test",
		emulator:  "example/emu:test",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loadITestImages() = %#v, want %#v", got, want)
	}
}

var pinnedImage = regexp.MustCompile(`^ghcr\.io/oddparts/[a-z-]+:[^@]+@sha256:[0-9a-f]{64}$`)

func TestLoadITestImagesUsesDefaults(t *testing.T) {
	t.Setenv("UNIFI_EMU_ITEST_CLASSIC_IMAGE", "")
	t.Setenv("UNIFI_EMU_ITEST_UOS_IMAGE", "")
	t.Setenv("UNIFI_EMU_ITEST_NETWORK11_IMAGE", "")
	t.Setenv("UNIFI_EMU_ITEST_EMULATOR_IMAGE", "")

	got := loadITestImages()
	for _, image := range []string{got.classic, got.uos, got.network11} {
		if !pinnedImage.MatchString(image) {
			t.Errorf("default image %q has no digest: a tag slides under the tests", image)
		}
	}
	if got.emulator != "" {
		t.Fatalf("emulator image = %q, want source build", got.emulator)
	}
}
