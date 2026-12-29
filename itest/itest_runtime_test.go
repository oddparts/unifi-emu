//go:build integration

package itest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"oddparts.dev/unifi-containers/testkit"
	emu "oddparts.dev/unifi-emu"
	"oddparts.dev/unifi-emu/internal/adopt"
	"oddparts.dev/unifi-emu/internal/dockerhost"
)

type itestHarness struct {
	t            *testing.T
	ctx          context.Context
	cancel       context.CancelFunc
	network      string
	controller   testcontainers.Container
	emulator     testcontainers.Container
	evidence     string
	apiURL       string
	apiPort      string // controller API port inside the network, e.g. "8443"
	controllerIP string
	pending      []adopt.Device
	final        []adopt.Device
	// emulatorImage, when set before the emulator starts, is used instead of
	// building the image from the checkout. A single test builds once anyway,
	// but a sweep starts one emulator per batch over tens of minutes, and
	// rebuilding each time would make every batch depend on the working tree
	// still holding what the run started with.
	emulatorImage string
}

// images resolves the images this harness should use: the environment's, with
// a prebuilt emulator image overriding the from-checkout build when one was
// handed to the harness.
func (h *itestHarness) images() itestImages {
	images := loadITestImages()
	if h.emulatorImage != "" {
		images.emulator = h.emulatorImage
	}
	return images
}

func startClassicHarness(t *testing.T) *itestHarness {
	t.Helper()
	return startHarness(t, loadITestImages().classic, 12*time.Minute)
}

func startUOSHarness(t *testing.T) *itestHarness {
	t.Helper()
	return startHarness(t, loadITestImages().uos, 15*time.Minute)
}

// startHarness boots a controller image and returns a harness whose context
// allows work for the test itself: testkit bounds the boot on its own.
func startHarness(t *testing.T, image string, work time.Duration) *itestHarness {
	t.Helper()
	configureContainerRuntime(t)
	evidence := evidenceDir(t.Name())
	if err := os.RemoveAll(evidence); err != nil {
		t.Fatalf("clear evidence directory %s: %v", evidence, err)
	}
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		t.Fatalf("create evidence directory %s: %v", evidence, err)
	}
	c := testkit.Start(t, testkit.Options{Image: image})
	ctx, cancel := context.WithTimeout(context.Background(), work)
	h := &itestHarness{
		t:            t,
		ctx:          ctx,
		cancel:       cancel,
		evidence:     evidence,
		network:      c.Network,
		controller:   c.Container,
		apiURL:       c.BaseURL,
		apiPort:      "8443",
		controllerIP: c.IP,
	}
	if c.RootURL != "" {
		h.apiURL, h.apiPort = c.RootURL, "443"
	}
	// Runs before testkit removes the controller and its network.
	t.Cleanup(h.close)
	return h
}

func configureContainerRuntime(t *testing.T) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("resolve home directory for container runtime discovery: %v", err)
	}
	host, err := discoverDockerHost(os.Getenv, home, func(path string) bool {
		info, statErr := os.Stat(path)
		return statErr == nil && info.Mode()&os.ModeSocket != 0
	})
	if err != nil {
		t.Fatalf("find the container runtime: %v", err)
	}
	if host != "" && os.Getenv("DOCKER_HOST") == "" {
		if err := os.Setenv("DOCKER_HOST", host); err != nil {
			t.Fatalf("select discovered container runtime %s: %v", host, err)
		}
	}
	if override := dockerhost.SocketOverride(host); override != "" &&
		os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE") == "" {
		if err := os.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", override); err != nil {
			t.Fatalf("configure container runtime socket override %s: %v", override, err)
		}
	}
}

func (h *itestHarness) startEmulator(specs []emu.DeviceSpec) {
	h.t.Helper()
	informURL := "http://" + h.controllerIP + ":8080/inform"
	request := emulatorContainerRequest(h.network, h.images(), informURL, specs)
	emulator, err := testcontainers.GenericContainer(h.ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: request,
		Started:          true,
	})
	h.emulator = emulator
	if err != nil {
		h.t.Fatalf("start emulator container: %v", err)
	}
}

// startEmulatorAdopting launches the emulator with adoption switched on, so
// it informs and then adopts its own fleet without the test doing either.
// The adopt URL is the controller's API port at the same on-network address
// the inform URL uses, because only the API port is mapped to the host and
// the emulator container cannot reach that.
func (h *itestHarness) startEmulatorAdopting(specs []emu.DeviceSpec) {
	h.t.Helper()
	informURL := "http://" + h.controllerIP + ":8080/inform"
	adoptURL := "https://" + h.controllerIP + ":" + h.apiPort
	request := emulatorAdoptRequest(
		h.network, loadITestImages(), informURL, specs,
		adoptURL, itestControllerUser, itestControllerPassword,
	)
	emulator, err := testcontainers.GenericContainer(h.ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: request,
		Started:          true,
	})
	h.emulator = emulator
	if err != nil {
		h.t.Fatalf("start emulator container: %v", err)
	}
}

// startEmulatorModels launches the emulator from a terse SIM_MODELS list so
// this integration test exercises the CLI selector and MAC/IP expansion end to end.
func (h *itestHarness) startEmulatorModels(modelsCSV string) {
	h.t.Helper()
	informURL := "http://" + h.controllerIP + ":8080/inform"
	request := emulatorModelsRequest(h.network, h.images(), informURL, modelsCSV)
	emulator, err := testcontainers.GenericContainer(h.ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: request,
		Started:          true,
	})
	h.emulator = emulator
	if err != nil {
		h.t.Fatalf("start emulator container: %v", err)
	}
}

func (h *itestHarness) recordPending(device adopt.Device) {
	h.pending = append(h.pending, device)
	if err := writeJSON(filepath.Join(h.evidence, "pending-devices.json"), h.pending); err != nil {
		h.t.Errorf("write pending device evidence: %v", err)
	}
}

// recordListing dumps every device the controller lists into the evidence
// directory and summarises it for the failure message. When the device under
// test never appears, "not found" is the only clue the poll loop has; what the
// controller did list is what separates "it dropped this one device" from "it
// was listing nothing at all".
func (h *itestHarness) recordListing(client adopter, site string) string {
	// The caller's context is spent -- its expiry is why this runs -- so use
	// a fresh one, the same way close() does for container logs.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	list, err := client.Devices(ctx, site)
	if err != nil {
		return fmt.Sprintf("controller listing unavailable: %v", err)
	}
	if err := writeJSON(filepath.Join(h.evidence, "devices-at-timeout.json"), list); err != nil {
		h.t.Errorf("write device listing evidence: %v", err)
	}
	if len(list) == 0 {
		return "controller listed no devices at all"
	}
	summary := make([]string, 0, len(list))
	for _, d := range list {
		summary = append(summary, fmt.Sprintf("%s/%s state=%d", d.MAC, d.Model, d.State))
	}
	return fmt.Sprintf("controller listed %d devices: %s", len(list), strings.Join(summary, ", "))
}

func (h *itestHarness) recordFinal(device adopt.Device) {
	h.final = append(h.final, device)
	if err := writeJSON(filepath.Join(h.evidence, "final-devices.json"), h.final); err != nil {
		h.t.Errorf("write final device evidence: %v", err)
	}
}

func (h *itestHarness) requireEmulatorRunning() {
	h.t.Helper()
	if h.emulator == nil {
		h.t.Fatal("emulator container was not started")
	}
	state, err := h.emulator.State(h.ctx)
	if err != nil {
		h.t.Fatalf("inspect emulator container: %v", err)
	}
	if !state.Running {
		h.t.Fatalf("emulator container stopped: status=%s exit=%d error=%s",
			state.Status, state.ExitCode, state.Error)
	}
}

func (h *itestHarness) close() {
	captureCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	h.captureEvidence(captureCtx)
	if h.emulator != nil {
		if err := h.emulator.Terminate(captureCtx); err != nil {
			h.t.Errorf("terminate emulator container: %v", err)
		}
	}
	h.cancel()
}

func (h *itestHarness) captureEvidence(ctx context.Context) {
	if err := writeJSON(filepath.Join(h.evidence, "pending-devices.json"), h.pending); err != nil {
		h.writeEvidenceError("pending-devices.json", err)
	}
	if err := writeJSON(filepath.Join(h.evidence, "final-devices.json"), h.final); err != nil {
		h.writeEvidenceError("final-devices.json", err)
	}
	h.captureLogs(ctx, h.controller, "controller.log")
	h.captureLogs(ctx, h.emulator, "emulator.log")
	h.captureServerLog(ctx)
}

func (h *itestHarness) captureLogs(ctx context.Context, target testcontainers.Container, name string) {
	if target == nil {
		h.writeEvidenceError(name, errors.New("container was not started"))
		return
	}
	logs, err := target.Logs(ctx)
	if err != nil {
		h.writeEvidenceError(name, err)
		return
	}
	defer logs.Close()
	h.writeEvidenceReader(name, logs)
}

func (h *itestHarness) captureServerLog(ctx context.Context) {
	if h.controller == nil {
		h.writeEvidenceError("server.log", errors.New("controller container was not started"))
		return
	}
	var errs []error
	for _, source := range []string{
		"/usr/lib/unifi/logs/server.log",
		"/unifi/logs/server.log",
	} {
		reader, err := h.controller.CopyFileFromContainer(ctx, source)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", source, err))
			continue
		}
		h.writeEvidenceReader("server.log", reader)
		reader.Close()
		return
	}
	h.writeEvidenceError("server.log", errors.Join(errs...))
}

func (h *itestHarness) writeEvidenceReader(name string, reader io.Reader) {
	path := filepath.Join(h.evidence, name)
	file, err := os.Create(path)
	if err != nil {
		h.writeEvidenceError(name, err)
		return
	}
	if _, err := io.Copy(file, reader); err != nil {
		h.writeEvidenceError(name, err)
	}
	if err := file.Close(); err != nil {
		h.writeEvidenceError(name, err)
	}
}

func (h *itestHarness) writeEvidenceError(name string, err error) {
	if err == nil {
		return
	}
	path := filepath.Join(h.evidence, name+".error.txt")
	if writeErr := os.WriteFile(path, []byte(err.Error()+"\n"), 0o644); writeErr != nil {
		h.t.Errorf("write evidence error %s: %v", path, writeErr)
	}
}
