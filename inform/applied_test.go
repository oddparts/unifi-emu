package inform

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// push applies a setparam recorded from Network 10.6.111, secrets removed.
func push(t *testing.T, s *Session, fixture string) {
	t.Helper()
	body, err := os.ReadFile("testdata/" + fixture)
	if err != nil {
		t.Fatal(err)
	}
	s.Apply(testClock, body)
}

func switchDesc(ports int) Descriptor {
	d := uswDesc()
	d.Ports = nil
	for i := 1; i <= ports; i++ {
		d.Ports = append(d.Ports, Port{
			IfName: fmt.Sprintf("eth%d", i-1), Name: fmt.Sprintf("Port %d", i), PortIdx: i, Media: "GE",
		})
	}
	return d
}

// rows indexes a payload table by one of its fields.
func rows(t *testing.T, s *Session, table, key string) map[string]map[string]any {
	t.Helper()
	list, ok := decode(t, s)[table].([]any)
	if !ok {
		t.Fatalf("no %s in the payload", table)
	}
	out := map[string]map[string]any{}
	for _, v := range list {
		row := v.(map[string]any)
		out[fmt.Sprint(row[key])] = row
	}
	return out
}

func wantFields(t *testing.T, what string, row, want map[string]any) {
	t.Helper()
	b, _ := json.Marshal(want)
	var norm map[string]any
	_ = json.Unmarshal(b, &norm)
	for k, v := range norm {
		if !reflect.DeepEqual(row[k], v) {
			t.Errorf("%s: %s = %v, want %v", what, k, row[k], v)
		}
	}
}

func TestPortTableReportsPushedSettings(t *testing.T) {
	s := NewSession(switchDesc(10), testInformURL, testClock)
	adopt(s)
	push(t, s, "usw-ports.json")

	ports := rows(t, s, "port_table", "port_idx")
	for idx, want := range map[string]map[string]any{
		"1": {"name": "Port 1", "op_mode": "switch", "enable": true},
		"2": {"name": "emu-renamed-2"},
		"3": {"name": "emu-trunk-3"},
		"4": {"name": "emu-off-4", "enable": false, "up": false, "speed": 0},
		"5": {"name": "emu-fixed-5", "autoneg": false, "speed": 100, "full_duplex": true},
		"7": {"op_mode": "mirror", "mirror_port_idx": 2},
		"9": {"name": "SFP 1", "speed": 1000},
	} {
		wantFields(t, "port "+idx, ports[idx], want)
	}
}

// No key a switch informs a port's VLANs under is known, so none is reported;
// the pushed lines stay readable in the session state.
func TestPortVLANsAreKeptNotReported(t *testing.T) {
	s := NewSession(switchDesc(10), testInformURL, testClock)
	adopt(s)
	push(t, s, "usw-ports.json")

	for idx, row := range rows(t, s, "port_table", "port_idx") {
		for _, k := range []string{"pvid", "tagged_vlans"} {
			if v, ok := row[k]; ok {
				t.Errorf("port %s: %s = %v, want no such key", idx, k, v)
			}
		}
	}
	if want := "switch.port.2.pvid=20\n"; !strings.Contains(s.State().SystemCfg, want) {
		t.Errorf("state lost %q", want)
	}
}

func TestPortSettingsSurviveRestartAndFactoryReset(t *testing.T) {
	s := NewSession(switchDesc(10), testInformURL, testClock)
	adopt(s)
	push(t, s, "usw-ports.json")

	saved, err := json.Marshal(s.State())
	if err != nil {
		t.Fatal(err)
	}
	var st SessionState
	if err := json.Unmarshal(saved, &st); err != nil {
		t.Fatal(err)
	}
	r := NewSessionWith(switchDesc(10), testInformURL, testClock, SessionOptions{Resume: &st})
	wantFields(t, "resumed port 2", rows(t, r, "port_table", "port_idx")["2"],
		map[string]any{"name": "emu-renamed-2"})

	r.Apply(testClock, []byte(`{"_type":"cmd","cmd":"setdefault"}`))
	adopt(r)
	wantFields(t, "reset port 2", rows(t, r, "port_table", "port_idx")["2"],
		map[string]any{"name": "Port 2"})
}

func TestPortTableReportsPushedPoEMode(t *testing.T) {
	d := switchDesc(10)
	for i := range d.Ports[:8] {
		d.Ports[i].PoECaps = 7
	}
	s := NewSession(d, testInformURL, testClock)
	adopt(s)

	// Without port_poe the controller never renders a poe line at all.
	ports := rows(t, s, "port_table", "port_idx")
	wantFields(t, "PoE port", ports["1"], map[string]any{"port_poe": true, "poe_enable": true})
	if _, ok := ports["9"]["port_poe"]; ok {
		t.Error("a port that sources no PoE claims port_poe")
	}

	push(t, s, "usw-poe.json")
	ports = rows(t, s, "port_table", "port_idx")
	for idx, want := range map[string]map[string]any{
		"1": {"poe_mode": "auto", "poe_enable": true},
		"3": {"poe_mode": "pasv24", "poe_enable": true},
		"6": {"poe_mode": "off", "poe_enable": false},
	} {
		wantFields(t, "port "+idx, ports[idx], want)
	}

	// The push recorded after the overrides were removed.
	push(t, s, "usw-default.json")
	wantFields(t, "port 6 after reset", rows(t, s, "port_table", "port_idx")["6"],
		map[string]any{"name": "Port 6", "poe_mode": "auto", "poe_enable": true})
}

func apDesc() Descriptor {
	d := uapDesc()
	d.Model = "U7PRO"
	d.Radios = []Radio{
		{Name: "wifi-ng", Radio: "ng", HT: "20", MaxTxPower: 22},
		{Name: "wifi-na", Radio: "na", HT: "40", MaxTxPower: 26},
		{Name: "wifi-6e", Radio: "6e", HT: "160", MaxTxPower: 26},
	}
	return d
}

func vaps(t *testing.T, s *Session) []string {
	t.Helper()
	var out []string
	for _, v := range decode(t, s)["vap_table"].([]any) {
		row := v.(map[string]any)
		out = append(out, fmt.Sprintf("%v/%v ch%v %vdBm", row["essid"], row["radio"], row["channel"], row["tx_power"]))
	}
	slices.Sort(out)
	return out
}

func TestAPReportsPushedRadiosAndWLANs(t *testing.T) {
	s := NewSession(apDesc(), testInformURL, testClock)
	adopt(s)
	push(t, s, "uap-wlans.json")

	radios := rows(t, s, "radio_table", "name")
	stats := rows(t, s, "radio_table_stats", "name")
	for name, want := range map[string]map[string]any{
		"wifi-ng": {"channel": 6, "tx_power": 10, "ht": "20"},
		"wifi-na": {"channel": 44, "tx_power": 17, "ht": "40"},
		// 6 GHz is pushed as a frequency, and "high" power as "auto".
		"wifi-6e": {"channel": 37, "tx_power": 26, "ht": "40"},
	} {
		wantFields(t, name, radios[name], want)
		delete(want, "ht")
		wantFields(t, name+" stats", stats[name], want)
	}

	want := []string{
		"emu-wlan-vlan20/na ch44 17dBm", "emu-wlan-vlan20/ng ch6 10dBm",
		"emu-wlan/na ch44 17dBm", "emu-wlan/ng ch6 10dBm",
		"wlan1/na ch44 17dBm", "wlan1/ng ch6 10dBm",
	}
	if got := vaps(t, s); !slices.Equal(got, want) {
		t.Errorf("vaps = %q\nwant %q", got, want)
	}
}

func TestAPAutoRadioKeepsDefaultsAndDropsRemovedWLANs(t *testing.T) {
	s := NewSession(apDesc(), testInformURL, testClock)
	adopt(s)
	push(t, s, "uap-wlans.json")
	// Recorded before any radio setting or extra WLAN.
	push(t, s, "uap-auto.json")

	wantFields(t, "wifi-na", rows(t, s, "radio_table", "name")["wifi-na"],
		map[string]any{"channel": 0, "tx_power": 26})
	want := []string{"wlan1/na ch0 26dBm", "wlan1/ng ch0 22dBm"}
	if got := vaps(t, s); !slices.Equal(got, want) {
		t.Errorf("vaps = %q, want %q", got, want)
	}
}

// The radio lines of a push that asked for 80 MHz on 5 GHz and 160 on 6 GHz.
func TestRadioTableReportsPushedWideChannels(t *testing.T) {
	s := NewSession(apDesc(), testInformURL, testClock)
	adopt(s)
	push(t, s, "uap-wide.json")

	radios := rows(t, s, "radio_table", "name")
	wantFields(t, "wifi-na", radios["wifi-na"], map[string]any{"channel": 36, "ht": "80"})
	wantFields(t, "wifi-6e", radios["wifi-6e"], map[string]any{"channel": 37, "ht": "160"})
}

func TestRadioTableDeclaresChannelWidths(t *testing.T) {
	d := apDesc()
	d.Radios[1].HasHT160, d.Radios[1].HasEHT240 = true, true
	s := NewSession(d, testInformURL, testClock)
	adopt(s)

	radios := rows(t, s, "radio_table", "name")
	wantFields(t, "wifi-na", radios["wifi-na"], map[string]any{"has_ht160": true, "has_eht240": true})
	for _, k := range []string{"has_ht160", "has_eht240", "has_eht320"} {
		if v, ok := radios["wifi-ng"][k]; ok {
			t.Errorf("wifi-ng claims %s = %v", k, v)
		}
	}
}

// A disabled radio, or wireless switched off altogether, broadcasts nothing.
func TestAPDisabledRadioHasNoVAPs(t *testing.T) {
	const cfg = `radio.1.phyname=wifi-ng\nradio.2.phyname=wifi-na\n` +
		`wireless.1.parent=wifi-ng\nwireless.1.ssid=two\nwireless.2.parent=wifi-na\nwireless.2.ssid=five\n`
	for name, tc := range map[string]struct {
		off  string
		want []string
	}{
		"one radio":    {`radio.2.status=disabled`, []string{"two"}},
		"all radios":   {`radio.status=disabled`, nil},
		"all wireless": {`wireless.status=disabled`, nil},
	} {
		s := NewSession(apDesc(), testInformURL, testClock)
		adopt(s)
		s.Apply(testClock, []byte(`{"_type":"setparam","cfgversion":"c","system_cfg":"`+cfg+tc.off+`\n"}`))
		var got []string
		for _, v := range decode(t, s)["vap_table"].([]any) {
			got = append(got, v.(map[string]any)["essid"].(string))
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s disabled: vaps = %q, want %q", name, got, tc.want)
		}
	}
}

func TestPortSettingsApplyWithoutOpmode(t *testing.T) {
	s := NewSession(switchDesc(2), testInformURL, testClock)
	adopt(s)
	s.Apply(testClock, []byte(`{"_type":"setparam","cfgversion":"c","system_cfg":"switch.port.2.status=disabled\nswitch.port.2.name=spare\n"}`))
	ports := rows(t, s, "port_table", "port_idx")
	wantFields(t, "port 2", ports["2"], map[string]any{"name": "spare", "enable": false, "up": false, "speed": 0})
	wantFields(t, "port 1", ports["1"], map[string]any{"name": "Port 1", "enable": nil, "up": true})
}
