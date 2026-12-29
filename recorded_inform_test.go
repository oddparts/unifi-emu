package emu

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures hold the field names and value types that real devices sent,
// limited to fields this package models. Every value in them is made up.
func TestInformsMatchRecordedFieldTypes(t *testing.T) {
	files, err := filepath.Glob("testdata/informs/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no recorded informs found: %v", err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var recorded map[string]any
			if err := json.Unmarshal(raw, &recorded); err != nil {
				t.Fatal(err)
			}
			model, phase, _ := strings.Cut(name, "-")
			d := mustDevice(t, DeviceSpec{MAC: "00:27:22:e0:00:41", Model: strings.ToUpper(model), IP: "10.0.0.41"})
			if phase == "adopted" {
				markAdopted(d)
			}
			for _, diff := range typeDiffs("inform", recorded, decodePayload(t, d)) {
				t.Error(diff)
			}
		})
	}
}

func typeDiffs(path string, recorded, sent any) []string {
	if r, s := jsonType(recorded), jsonType(sent); r != s {
		return []string{fmt.Sprintf("%s is %s, a real device sends %s", path, s, r)}
	}
	var diffs []string
	switch r := recorded.(type) {
	case map[string]any:
		for key, value := range r {
			got, ok := sent.(map[string]any)[key]
			if !ok {
				diffs = append(diffs, fmt.Sprintf("%s.%s is missing, a real device sends it", path, key))
				continue
			}
			diffs = append(diffs, typeDiffs(path+"."+key, value, got)...)
		}
	case []any:
		if len(r) == 0 {
			break
		}
		// A fixture row merges the fields of every recorded row.
		merged := map[string]any{}
		for _, row := range sent.([]any) {
			if fields, ok := row.(map[string]any); ok {
				for key, value := range fields {
					merged[key] = value
				}
			}
		}
		diffs = append(diffs, typeDiffs(path+"[]", r[0], merged)...)
	}
	return diffs
}

func jsonType(v any) string {
	switch v := v.(type) {
	case float64:
		if v < 0 {
			return "a negative number"
		}
		return "a number"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return "null"
}
