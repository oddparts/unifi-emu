package herder

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRuntimeConfigWireShape(t *testing.T) {
	b, err := json.Marshal(RuntimeConfig{
		Version: RuntimeConfigVersion,
		Models:  map[string]ModelRuntime{"U7PRO": {Image: "r/i@sha256:00", CapAdd: []string{"MKNOD"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"models":{"U7PRO":{"image":"r/i@sha256:00","cap_add":["MKNOD"]}}}`
	if string(b) != want {
		t.Errorf("RuntimeConfig = %s, want %s", b, want)
	}
}

func TestCheckImage(t *testing.T) {
	digest := strings.Repeat("0123456789abcdef", 4)
	if err := CheckImage("reg.example/device@sha256:" + digest); err != nil {
		t.Errorf("a digest-pinned reference: %v", err)
	}
	for _, image := range []string{
		"device:test",
		"@sha256:" + digest,
		"device@sha256:" + digest[:63],
		"device@sha256:" + strings.ToUpper(digest),
		"device@md5:" + digest,
	} {
		if CheckImage(image) == nil {
			t.Errorf("CheckImage accepted %q", image)
		}
	}
}

func TestCapabilityAllowed(t *testing.T) {
	if !CapabilityAllowed("MKNOD") || CapabilityAllowed("ALL") || CapabilityAllowed("SYS_MODULE") {
		t.Error("the capability allowlist changed")
	}
}
