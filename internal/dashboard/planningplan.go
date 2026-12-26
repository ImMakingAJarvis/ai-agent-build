// Package dashboard: the plan page (/planning/plans/{id}) shows what the night
// planner wrote for one plan (specs/planner.md): the design document, the task
// cards and each mock-up beside its design notes.
package dashboard

import "strings"

// splitPlanDoc separates the design text from the per-page notes written by
// the night planner. A page block starts with "# Page: " and may include a
// "Mock-up: " line before its notes.
func splitPlanDoc(src string) (string, map[string]string) {
	lines := strings.Split(src, "\n")
	notes := map[string]string{}
	designEnd := len(lines)

	for i := 0; i < len(lines); {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "# Page: ") {
			i++
			continue
		}

		if designEnd == len(lines) {
			designEnd = i
		}
		name := strings.TrimSpace(strings.TrimPrefix(trimmed, "# Page: "))

		end := i + 1
		for end < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[end]), "# Page: ") {
			end++
		}
		body := lines[i+1 : end]

		for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
			body = body[1:]
		}
		if len(body) > 0 && strings.HasPrefix(strings.TrimSpace(body[0]), "Mock-up: ") {
			body = body[1:]
			for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
				body = body[1:]
			}
		}

		notes[name] = strings.TrimSpace(strings.Join(body, "\n"))
		i = end
	}

	return strings.TrimSpace(strings.Join(lines[:designEnd], "\n")), notes
}
