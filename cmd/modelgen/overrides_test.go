package main

import "testing"

func TestApplyOverrideEth(t *testing.T) {
	m := &catalogModel{Model: "U7PRO", Type: "uap"}
	applyOverride(m, modelOverride{Eth: &ethOverride{Count: 1, Media: "2.5GbE"}})
	if len(m.Ports) != 1 || m.Ports[0].Media != "2.5GbE" {
		t.Fatalf("eth override not applied: %+v", m.Ports)
	}
}

func TestStaleOverrideRejected(t *testing.T) {
	ov := overrides{Models: map[string]modelOverride{"GHOST": {}}}
	if err := checkStaleOverrides(ov, map[string]bool{"U7PRO": true}); err == nil {
		t.Fatal("stale override accepted, want error")
	}
}

func TestApplyOverrideChannelWidths(t *testing.T) {
	m := catalogModel{Radios: []catalogRadio{{Radio: "na"}, {Radio: "6e"}}}
	applyOverride(&m, modelOverride{Radios: map[string]radioOverride{
		"6e": {HasHT160: true, HasEHT320: true},
	}})
	if m.Radios[0].HasHT160 || !m.Radios[1].HasHT160 || !m.Radios[1].HasEHT320 || m.Radios[1].HasEHT240 {
		t.Errorf("radios = %+v, want the 160 and 320 flags on 6e only", m.Radios)
	}
}
