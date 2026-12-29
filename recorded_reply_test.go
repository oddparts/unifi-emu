package emu

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The fixtures have the shape of a controller's adoption and config replies,
// keeping the config lines this package reads. Every value in them is made up.
func TestRecordedRepliesAdoptAndConfigure(t *testing.T) {
	const key = "7a3e91c05d2b4f68a1c4e7093bd5f216"
	for _, c := range []struct {
		model, cfgversion string
		check             func(t *testing.T, m map[string]any)
	}{
		{"U7PRO", "3333333333333333", func(t *testing.T, m map[string]any) {
			radios := rowsBy(t, m, "radio_table", "name")
			for _, want := range []struct {
				phy, field string
				value      any
			}{
				{"wifi-6e", "channel", 69.0}, {"wifi-6e", "ht", "160"},
				{"wifi-na", "channel", 44.0}, {"wifi-na", "tx_power", 17.0}, {"wifi-na", "ht", "80"},
				{"wifi-ng", "ht", "20"},
			} {
				if got := radios[want.phy][want.field]; got != want.value {
					t.Errorf("%s %s = %v, want %v", want.phy, want.field, got, want.value)
				}
			}
			var wlans []string
			for _, row := range table(t, m, "vap_table") {
				vap := row.(map[string]any)
				wlans = append(wlans, vap["name"].(string)+" "+vap["essid"].(string))
			}
			if want := []string{"ath0 fixture-wlan", "ath1 fixture-wlan"}; !slices.Equal(wlans, want) {
				t.Errorf("vap_table = %v, want %v", wlans, want)
			}
		}},
		{"US8P150", "4444444444444444", func(t *testing.T, m map[string]any) {
			ports := rowsBy(t, m, "port_table", "port_idx")
			for _, want := range []struct {
				port  float64
				field string
				value any
			}{
				{2, "name", "fixture-off"}, {2, "poe_mode", "off"}, {2, "poe_enable", false},
				{3, "name", "fixture-slow"}, {3, "autoneg", false}, {3, "speed", 100.0}, {3, "full_duplex", true},
				{9, "name", "SFP 1"},
			} {
				if got := ports[want.port][want.field]; got != want.value {
					t.Errorf("port %v %s = %v, want %v", want.port, want.field, got, want.value)
				}
			}
		}},
	} {
		t.Run(c.model, func(t *testing.T) {
			d := mustDevice(t, DeviceSpec{MAC: "00:27:22:e0:00:41", Model: c.model, IP: "10.0.0.41"})
			apply := func(phase string) {
				t.Helper()
				body, err := os.ReadFile("testdata/replies/" + strings.ToLower(c.model) + "-" + phase + ".json")
				if err != nil {
					t.Fatal(err)
				}
				d.applyResponse(body)
			}

			apply("adopt")
			if s := d.State(); s != StateAdopting || d.session.AuthKey() != key || !d.session.UseAESGCM() {
				t.Fatalf("after the adoption reply: state %v, key %s, gcm %v", s, d.session.AuthKey(), d.session.UseAESGCM())
			}

			apply("config")
			m := decodePayload(t, d)
			if m["cfgversion"] != c.cfgversion {
				t.Errorf("cfgversion = %v, want %s", m["cfgversion"], c.cfgversion)
			}
			if got := d.session.State().BlockedSTA; !slices.Equal(got, []string{"02:00:00:00:b1:01"}) {
				t.Errorf("blocked clients = %v", got)
			}
			c.check(t, m)
		})
	}
}

// rowsBy keys a payload table's rows by one of their fields.
func rowsBy(t *testing.T, m map[string]any, name, field string) map[any]map[string]any {
	t.Helper()
	rows := map[any]map[string]any{}
	for _, row := range table(t, m, name) {
		fields := row.(map[string]any)
		rows[fields[field]] = fields
	}
	return rows
}
