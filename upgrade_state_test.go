package emu

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"oddparts.dev/unifi-emu/inform"
)

// The state files and reported.json were written by, and sent by, the released
// v0.7.0 binary, with made-up MACs and key. Do not regenerate them from a newer one.
func TestStateFromLastReleaseStaysAdopted(t *testing.T) {
	const released = "testdata/state-v0.7.0"
	var reported []map[string]any
	readJSON(t, filepath.Join(released, "reported.json"), &reported)
	for _, want := range reported {
		mac, model, key := want["mac"].(string), want["model"].(string), want["x_authkey"].(string)
		t.Run(model, func(t *testing.T) {
			informs := make(chan map[string]any, 1)
			controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				pkt, err := inform.Decode(body, key)
				if err != nil {
					t.Errorf("inform does not decrypt with the saved key: %v", err)
					return
				}
				var fields map[string]any
				if err := json.Unmarshal(pkt.Payload, &fields); err != nil {
					t.Errorf("inform payload: %v", err)
				}
				select {
				case informs <- fields:
				default:
				}
				pkt.Payload = []byte(`{"_type":"noop"}`)
				reply, err := pkt.EncodeGCM(key)
				if err != nil {
					t.Errorf("encode reply: %v", err)
				}
				_, _ = w.Write(reply)
			}))
			defer controller.Close()

			dir, name := t.TempDir(), strings.ReplaceAll(mac, ":", "")+".json"
			var saved, kept map[string]any
			readJSON(t, filepath.Join(released, name), &saved)
			b, err := os.ReadFile(filepath.Join(released, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				t.Fatal(err)
			}

			fleet := New(controller.URL+"/inform", WithStateDir(dir))
			if err := fleet.Add(DeviceSpec{MAC: mac, Model: model, IP: "10.0.0.51"}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := fleet.Start(ctx); err != nil {
				t.Fatal(err)
			}
			defer fleet.Stop()
			if err := fleet.WaitState(ctx, mac, StateConnected); err != nil {
				t.Fatal(err)
			}

			got := <-informs
			for field, value := range want {
				if !reflect.DeepEqual(got[field], value) {
					t.Errorf("%s = %v, v0.7.0 reported %v", field, got[field], value)
				}
			}
			// Nothing the release saved may be lost. The inform URL is the new fleet's.
			readJSON(t, filepath.Join(dir, name), &kept)
			saved["inform_url"] = controller.URL + "/inform"
			if !maps.EqualFunc(saved, kept, func(a, b any) bool { return reflect.DeepEqual(a, b) }) {
				t.Errorf("state after resume = %v\nwant %v", kept, saved)
			}
		})
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
