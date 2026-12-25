package handler

import "strings"

// betaPrefixes prepares the configured list for suppliedBetas. An empty entry
// is dropped because it would match every name.
func betaPrefixes(configured []string) []string {
	var out []string
	for _, p := range configured {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// suppliedBetas returns the anthropic-beta value a catalog route sends on. A
// catalog price has one band, and a beta can put a request on a dearer one at
// the supplier, so the names that start with a blocked prefix are left out.
// The request itself goes ahead on the supplier's standard terms. The client
// may spread the names over several header lines, and every line is read.
func suppliedBetas(sent, blocked []string) string {
	var keep []string
	for _, line := range sent {
	names:
		for _, name := range strings.Split(line, ",") {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			for _, prefix := range blocked {
				if strings.HasPrefix(strings.ToLower(name), prefix) {
					continue names
				}
			}
			keep = append(keep, name)
		}
	}
	return strings.Join(keep, ",")
}
