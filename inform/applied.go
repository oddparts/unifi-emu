package inform

import (
	"slices"
	"strconv"
	"strings"
)

// configValues splits a system_cfg into its key=value lines. It is read on
// every build, so a dropped line stops being reported.
func configValues(cfg string) map[string]string {
	v := map[string]string{}
	for _, line := range strings.Split(cfg, "\n") {
		if k, val, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			v[k] = val
		}
	}
	return v
}

// indexes returns the n of every "<prefix><n>." key, ascending.
func indexes(cfg map[string]string, prefix string) []int {
	seen := map[int]bool{}
	var out []int
	for k := range cfg {
		rest, ok := strings.CutPrefix(k, prefix)
		if !ok {
			continue
		}
		s, _, ok := strings.Cut(rest, ".")
		if n, err := strconv.Atoi(s); ok && err == nil && n > 0 && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// poeModes maps a switch.port.<n>.poe value to the controller's poe_mode.
var poeModes = map[string]string{
	"auto": "auto", "shutdown": "off", "passive24v": "pasv24", "passthrough": "passthrough",
}

// applyPortSettings overlays each switch.port.<n> and switch.vlan.<v> line of
// the running config onto the port_table rows.
func applyPortSettings(table []map[string]any, cfg map[string]string) {
	vlans := indexes(cfg, "switch.vlan.")
	for _, row := range table {
		idx, _ := row["port_idx"].(int)
		p := "switch.port." + strconv.Itoa(idx) + "."
		opmode, ok := cfg[p+"opmode"]
		if !ok {
			continue
		}
		row["op_mode"] = opmode
		if name, ok := cfg[p+"name"]; ok {
			row["name"] = name
		}
		if n, err := strconv.Atoi(cfg[p+"mirror_port"]); err == nil {
			row["mirror_port_idx"] = n
		}
		if cfg[p+"autoneg"] == "disabled" {
			row["autoneg"] = false
			row["full_duplex"] = cfg[p+"duplex"] == "enabled"
			if n, err := strconv.Atoi(cfg[p+"speed"]); err == nil {
				row["speed"] = n
			}
		}
		if mode, ok := poeModes[cfg[p+"poe"]]; ok && row["port_poe"] == true {
			row["poe_mode"], row["poe_enable"] = mode, mode != "off"
		}
		enabled := cfg[p+"status"] != "disabled"
		row["enable"] = enabled
		if !enabled {
			row["up"], row["speed"] = false, 0
		}

		// A VLAN's mode applies to every port that has no line of its own.
		native, tagged := 0, []int{}
		for _, v := range vlans {
			prefix := "switch.vlan." + strconv.Itoa(v) + "."
			id, err := strconv.Atoi(cfg[prefix+"id"])
			if err != nil {
				continue
			}
			mode, ok := cfg[prefix+"port."+strconv.Itoa(idx)+".mode"]
			if !ok {
				mode = cfg[prefix+"mode"]
			}
			switch mode {
			case "untagged":
				native = id
			case "tagged":
				tagged = append(tagged, id)
			}
		}
		if n, err := strconv.Atoi(cfg[p+"pvid"]); err == nil {
			native = n
		}
		if native != 0 {
			row["pvid"] = native
		}
		if len(vlans) > 0 {
			slices.Sort(tagged)
			row["tagged_vlans"] = tagged
		}
	}
}
