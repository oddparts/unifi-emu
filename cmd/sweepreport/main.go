// Command sweepreport merges the shard reports of a catalogue adoption sweep
// into one Markdown table: sweepreport SHARD-REPORT.json... > sweep.md
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"

	"oddparts.dev/unifi-emu/catalog"
)

const catalogFile = "catalog/model_profiles.json"

type outcome struct {
	Model      string `json:"model"`
	Registered bool   `json:"registered"`
	Adopted    bool   `json:"adopted"`
	Note       string `json:"note"`
}

func main() {
	excluded, err := excludedModels(catalogFile)
	if err == nil {
		err = report(os.Stdout, os.Args[1:], catalog.Models(), excluded)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// excludedModels reads the codes the controller knows that the catalogue
// leaves out. It runs from the repository root.
func excludedModels(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Excluded []struct {
			Model string `json:"model"`
		} `json:"excluded_models"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var out []string
	for _, m := range file.Excluded {
		out = append(out, m.Model)
	}
	return out, nil
}

func report(w io.Writer, shards, models, excluded []string) error {
	if len(shards) == 0 {
		return errors.New("no shard reports")
	}
	measured := map[string]outcome{}
	for _, path := range shards {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var shard struct {
			Outcomes []outcome `json:"outcomes"`
		}
		if err := json.Unmarshal(b, &shard); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		for _, o := range shard.Outcomes {
			measured[o.Model] = o
		}
	}

	count := map[string]int{}
	var rows strings.Builder
	row := func(model, status, note string) {
		count[status]++
		note = strings.NewReplacer("|", "/", "\n", " ").Replace(note)
		fmt.Fprintf(&rows, "| %s | %s | %s |\n", model, status, note)
	}
	for _, m := range slices.Sorted(slices.Values(models)) {
		o, ok := measured[m]
		profile, _ := catalog.Profile(m)
		switch {
		case !ok:
			row(m, "missing", "not measured in this run")
		case !o.Registered || !o.Adopted:
			row(m, "missing", o.Note)
		case profile.FWCaps != 0:
			row(m, "real", "")
		default:
			row(m, "emulated", "")
		}
	}
	for _, m := range excluded {
		row(m, "missing", "excluded from the catalogue: no controller adopts it")
	}

	_, err := fmt.Fprintf(w, `# Model sweep

%d real, %d emulated, %d missing.

- real: adopted, and reports capability bits captured from real firmware
- emulated: adopted on catalogue values alone
- missing: did not adopt, was not measured, or is not in the catalogue

| Model | Status | Note |
|---|---|---|
%s`, count["real"], count["emulated"], count["missing"], rows.String())
	return err
}
