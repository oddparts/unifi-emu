package inform

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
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
		"1": {"name": "Port 1", "op_mode": "switch", "pvid": 1, "tagged_vlans": []int{20, 30}, "enable": true},
		"2": {"name": "emu-renamed-2", "pvid": 20, "tagged_vlans": []int{}},
		"3": {"name": "emu-trunk-3", "pvid": 1, "tagged_vlans": []int{20}},
		"4": {"name": "emu-off-4", "enable": false, "up": false, "speed": 0},
		"5": {"name": "emu-fixed-5", "autoneg": false, "speed": 100, "full_duplex": true},
		"7": {"op_mode": "mirror", "mirror_port_idx": 2},
		"9": {"name": "SFP 1", "speed": 1000},
	} {
		wantFields(t, "port "+idx, ports[idx], want)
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
		map[string]any{"name": "emu-renamed-2", "pvid": 20})

	r.Apply(testClock, []byte(`{"_type":"cmd","cmd":"setdefault"}`))
	adopt(r)
	row := rows(t, r, "port_table", "port_idx")["2"]
	wantFields(t, "reset port 2", row, map[string]any{"name": "Port 2"})
	if _, ok := row["pvid"]; ok {
		t.Errorf("pvid = %v after factory reset, want none", row["pvid"])
	}
}
