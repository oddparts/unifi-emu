package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"oddparts.dev/unifi-emu"
	"oddparts.dev/unifi-emu/catalog"
)

func TestResolveVersion(t *testing.T) {
	info := &debug.BuildInfo{Main: debug.Module{Version: "v0.8.0"}}
	for _, tc := range []struct {
		stamped string
		info    *debug.BuildInfo
		want    string
	}{
		{"0.7.0", info, "0.7.0"},
		{"dev", info, "0.8.0"},
		{"dev", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "dev"},
		{"dev", nil, "dev"},
	} {
		if got := resolveVersion(tc.stamped, tc.info); got != tc.want {
			t.Errorf("resolveVersion(%q) = %q, want %q", tc.stamped, got, tc.want)
		}
	}
}

func TestListModels(t *testing.T) {
	var out bytes.Buffer
	listModels(&out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(catalog.Models()) {
		t.Fatalf("%d lines, want one per model (%d)", len(lines), len(catalog.Models()))
	}
	if !strings.Contains(out.String(), "USM8P\tusw\t") {
		t.Errorf("no USM8P line in:\n%s", out.String())
	}
}

func TestCheckModels(t *testing.T) {
	if err := checkModels([]emu.DeviceSpec{{Model: "USM8P"}}); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"usm8p": "USM8P",
		"USM8":  "USM8P",
		"U7PR0": "U7PRO",
	} {
		err := checkModels([]emu.DeviceSpec{{Model: in}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("checkModels(%q) = %v, want a suggestion of %s", in, err, want)
		}
	}
	err := checkModels([]emu.DeviceSpec{{Model: "XXXXXXXXXXXX"}})
	if err == nil || strings.Contains(err.Error(), "did you mean") || !strings.Contains(err.Error(), "-list-models") {
		t.Errorf("err = %v, want a pointer at -list-models and no guess", err)
	}
}

func TestWaitController(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest) // any answer means it is there
	}))
	defer ok.Close()
	ctx := context.Background()
	if err := waitController(ctx, ok.URL+"/inform", time.Second); err != nil {
		t.Errorf("reachable: %v", err)
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	login := httptest.NewServer(http.RedirectHandler(gone.URL+"/login", http.StatusFound))
	defer login.Close()
	if err := waitController(ctx, login.URL+"/inform", time.Second); err != nil {
		t.Errorf("redirecting proxy: %v", err)
	}
	if err := waitController(ctx, gone.URL+"/inform", 50*time.Millisecond); err == nil {
		t.Error("unreachable controller reported reachable")
	}
	if err := waitController(ctx, gone.URL+"/inform", 0); err != nil {
		t.Errorf("zero timeout must not check: %v", err)
	}
}

func TestMarkReady(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no", "such", "marker")
	if err := markReady(missing, false); err != nil {
		t.Errorf("default path: %v, want a warning only", err)
	}
	if err := markReady(missing, true); err == nil {
		t.Error("a path the operator named must be fatal when unwritable")
	}
}
