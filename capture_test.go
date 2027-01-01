package emu

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"oddparts.dev/unifi-emu/informtest"
)

// captureFile gives d a capture sink writing to a fresh file and returns the
// file's path. The sink is per device, so no other test sees it.
func captureFile(t *testing.T, d *device) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "capture.ndjson")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d.capture = &captureSink{w: f}
	return path
}

// A command answer goes out on one inform only. The capture used to build the
// payload a second time after EncodeInform had taken the answer, so the
// record of the inform that carried it showed an inform without it.
func TestCaptureRecordsThePayloadThatWasSent(t *testing.T) {
	c := informtest.New(t)
	c.Reply(informtest.JSON(`{"_type":"cmd","cmd":"set-adopt","key":"` + adoptKey + `"}`))
	d, err := newDevice(ugwSpec(), c.URL())
	if err != nil {
		t.Fatal(err)
	}
	d.informOnce(context.Background()) // adopted by the reply
	path := captureFile(t, d)
	d.applyResponse([]byte(`{"_type":"cmd","cmd":"wg-genkeypair","request_id":"r1"}`))
	d.informOnce(context.Background())

	last, ok := c.LastInform()
	if !ok || last.Key != adoptKey {
		t.Fatalf("the controller decoded no adopted inform: %+v", last)
	}
	sent := last.Payload
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var rec captureRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Direction == "inform" {
			break
		}
	}
	if rec.Direction != "inform" {
		t.Fatal("no inform record in the capture")
	}
	if !bytes.Equal(rec.Body, sent) {
		t.Errorf("captured inform differs from the one sent:\ncaptured %s\nsent     %s", rec.Body, sent)
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body, &m); err != nil {
		t.Fatal(err)
	}
	if m["notif_reason"] != "cmd" {
		t.Errorf("captured inform has no command answer: notif_reason = %v", m["notif_reason"])
	}
}

func TestWithCaptureWriter(t *testing.T) {
	c := informtest.New(t)
	adoptAll(c)
	var buf bytes.Buffer
	spec := uapSpec()
	e := startFleet(t, c, spec, WithCaptureWriter(&buf))
	if err := e.WaitState(waitCtx(t, 2*time.Second), spec.MAC, StateConnected); err != nil {
		t.Fatal(err)
	}
	e.Stop()

	var sawInform, sawResponse bool
	sc := bufio.NewScanner(&buf)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var rec captureRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("bad capture line %q: %v", sc.Text(), err)
		}
		if rec.MAC != spec.MAC {
			t.Errorf("record MAC = %q, want %q", rec.MAC, spec.MAC)
		}
		switch rec.Direction {
		case "inform":
			sawInform = true
		case "response":
			sawResponse = true
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if !sawInform || !sawResponse {
		t.Errorf("capture saw inform=%v response=%v, want both", sawInform, sawResponse)
	}
}
