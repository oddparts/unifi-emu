package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"oddparts.dev/unifi-emu"
	"oddparts.dev/unifi-emu/catalog"
)

const defaultConnectTimeout = 30 * time.Second

// resolveVersion prefers the release stamp, then the module version `go
// install` records, which no ldflags reach.
func resolveVersion(stamped string, info *debug.BuildInfo) string {
	if stamped != "dev" || info == nil {
		return stamped
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return strings.TrimPrefix(v, "v")
	}
	return stamped
}

func listModels(w io.Writer) {
	for _, m := range catalog.Models() {
		p, _ := catalog.Profile(m)
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", m, p.Type, p.ModelDisplay)
	}
}

// checkModels rejects a model the catalogue lacks, naming the closest one.
func checkModels(specs []emu.DeviceSpec) error {
	models := catalog.Models()
	for _, s := range specs {
		if slices.Contains(models, s.Model) {
			continue
		}
		hint := ""
		if m := closestModel(s.Model, models); m != "" {
			hint = fmt.Sprintf("; did you mean %s?", m)
		}
		return fmt.Errorf("unknown model %q%s (-list-models shows them all)", s.Model, hint)
	}
	return nil
}

// closestModel returns the model within two edits of name, ignoring case.
// Ties go to the longer shared prefix: a model number is usually cut short.
func closestModel(name string, models []string) string {
	name = strings.ToUpper(name)
	best, bestDist, bestPrefix := "", 3, -1
	for _, m := range models {
		up := strings.ToUpper(m)
		d, prefix := editDistance(name, up), 0
		for prefix < min(len(name), len(up)) && name[prefix] == up[prefix] {
			prefix++
		}
		if d < bestDist || (d == bestDist && d < 3 && prefix > bestPrefix) {
			best, bestDist, bestPrefix = m, d, prefix
		}
	}
	return best
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diag := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			diag, row[j] = row[j], min(row[j]+1, row[j-1]+1, diag+cost)
		}
	}
	return row[len(b)]
}

// probeClient does not follow redirects: a redirect is already an answer, and
// where it points need not work for the inform POST to.
var probeClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// waitController blocks until anything answers at informURL, so a wrong
// address fails the run. A timeout of 0 skips the check.
func waitController(ctx context.Context, informURL string, timeout time.Duration) error {
	if timeout <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, informURL, nil)
		if err != nil {
			return err
		}
		resp, err := probeClient.Do(req)
		if err == nil {
			return resp.Body.Close()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("controller unreachable after %s: %w", timeout, err)
		case <-time.After(min(time.Second, timeout)):
		}
	}
}

// markReady writes the readiness marker. Outside a container the default
// path is usually unwritable and nothing probes it, so that only warns.
func markReady(path string, chosen bool) error {
	err := writeReady(path)
	if err != nil && !chosen {
		log.Printf("no readiness marker: %v", err)
		return nil
	}
	return err
}
