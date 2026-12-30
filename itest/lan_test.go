package itest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"oddparts.dev/unifi-emu/internal/adopt"
)

// renameDefaultLAN renames the site's built-in LAN and reads the name back.
// The controller can refuse a write with HTTP 200 and rc=error.
func renameDefaultLAN(ctx context.Context, client *adopt.Client, name string) error {
	const path = "/api/s/default/rest/networkconf"
	type network struct {
		ID       string `json:"_id"`
		HiddenID string `json:"attr_hidden_id"`
		Name     string `json:"name"`
	}
	call := func(method, path string, payload any) ([]network, error) {
		status, body, err := client.DoRaw(ctx, method, path, payload)
		if err != nil {
			return nil, err
		}
		var reply struct {
			Meta struct {
				RC  string `json:"rc"`
				Msg string `json:"msg"`
			} `json:"meta"`
			Data []network `json:"data"`
		}
		if err := json.Unmarshal(body, &reply); err != nil || status != http.StatusOK || reply.Meta.RC != "ok" {
			return nil, fmt.Errorf("%s %s: HTTP %d: %s", method, path, status, body)
		}
		return reply.Data, nil
	}
	networks, err := call(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	for _, n := range networks {
		if n.HiddenID != "LAN" {
			continue
		}
		if _, err := call(http.MethodPut, path+"/"+n.ID, map[string]any{"name": name}); err != nil {
			return err
		}
		after, err := call(http.MethodGet, path+"/"+n.ID, nil)
		if err != nil {
			return err
		}
		if len(after) != 1 || after[0].Name != name {
			return fmt.Errorf("the rename to %q did not stick: %+v", name, after)
		}
		return nil
	}
	return fmt.Errorf("no default LAN among %+v", networks)
}

func TestRenameDefaultLAN(t *testing.T) {
	for _, tc := range []struct {
		name, put, readBack string
		ok                  bool
	}{
		{name: "renamed", put: "ok", readBack: "Renamed", ok: true},
		{name: "refused with 200", put: "error", readBack: "Default"},
		{name: "silently ignored", put: "ok", readBack: "Default"},
	} {
		var written string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rc, data := "ok", ""
			switch {
			case r.Method == http.MethodPut:
				written, rc = r.URL.Path, tc.put
			case written != "":
				data = `{"_id":"lan","name":"` + tc.readBack + `"}`
			default:
				data = `{"_id":"other","name":"IoT"},{"_id":"lan","attr_hidden_id":"LAN","name":"Default"}`
			}
			_, _ = io.WriteString(w, `{"meta":{"rc":"`+rc+`"},"data":[`+data+`]}`)
		}))
		err := renameDefaultLAN(context.Background(), adopt.New(server.URL, adopt.Classic), "Renamed")
		server.Close()
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", tc.name, err)
		}
		if want := "/api/s/default/rest/networkconf/lan"; written != want {
			t.Errorf("%s: wrote %q, want %q", tc.name, written, want)
		}
	}
}
