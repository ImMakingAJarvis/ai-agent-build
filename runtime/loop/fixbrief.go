// fixbrief.go is card m8-2c: the packed brief a fix side-task is
// spawned with (M8.1 spawn_task). It names the failing call and how
// many times it has failed, points at the saved error by handle — read
// back with search_output, never re-run just to reproduce — lists the
// approaches the parent already tried, and asks for ONE short result
// back. The brief is the child's first message, so it must stand alone.
package loop

import (
	"fmt"
	"strings"
)

// packFixBrief packs the fix side-task's brief: tool is the name of the
// failed tool call, errHandle the handle of its saved error text,
// repeats how many times the identical call has failed, this one
// included, and approaches the approaches the parent already tried
// (may be empty).
func packFixBrief(tool string, errHandle string, repeats int, approaches []string) string {
	var b strings.Builder
	b.WriteString("Fix side-task. Your parent job's tool call failed; diagnose it and, if you can, fix it.\n\n")
	fmt.Fprintf(&b, "The failing call is %s; it has failed %d times.\n", tool, repeats)
	fmt.Fprintf(&b, "Read the error by handle with search_output {\"handle\": \"%s\", \"pattern\": \"error\"} - do not re-run the call just to reproduce it.\n\n", errHandle)
	b.WriteString("Approaches the parent already tried (do not repeat them):")
	if len(approaches) == 0 {
		b.WriteString("\n- none recorded")
	} else {
		for _, a := range approaches {
			b.WriteString("\n- " + a)
		}
	}
	b.WriteString("\n\nReport back ONE short result (under about 300 words): the root cause and the exact next command or edit that fixes it, or why it can't be fixed here.")
	return b.String()
}
