package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oddparts.dev/unifi-emu/catalog"
)

func TestReport(t *testing.T) {
	// U7PRO's capability bits were captured from real firmware; BZ2's were not.
	shard := filepath.Join(t.TempDir(), "sweep-report.json")
	err := os.WriteFile(shard, []byte(`{"tier":"adoption","outcomes":[
		{"model":"U7PRO","registered":true,"adopted":true},
		{"model":"BZ2","registered":true,"adopted":true},
		{"model":"UGW3","registered":true,"adopted":false,"note":"adopt | timed out"}
	]}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := report(&out, []string{shard}, []string{"BZ2", "U7PRO", "UGW3", "USM8P"}, []string{"U7E"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"1 real, 1 emulated, 3 missing",
		"| U7PRO | real |",
		"| BZ2 | emulated |",
		"| UGW3 | missing | adopt / timed out |",
		"| USM8P | missing | not measured in this run |",
		"| U7E | missing | excluded from the catalogue",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}

func TestReportRejectsNoInput(t *testing.T) {
	if err := report(&strings.Builder{}, nil, catalog.Models(), nil); err == nil {
		t.Error("no shard reports should be an error, not a table of missing models")
	}
}
