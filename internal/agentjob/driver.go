package agentjob

// The one place that decides which model runs a round.
//
// Before this file the answer lived in four unreconciled sources: the job's
// spec driver (job.json), state.ran_with (what actually ran), $JARVIS_CONF/
// driver (the LAST round's driver, used as a silent fallback) and the model
// registry (config/models.yaml), which nothing in the routing path read. The
// driver vocabulary itself was repeated as a literal in eight places, and a
// store read that failed for any reason downgraded a cloud job to whatever
// ran last with no notification (imp-20261214-adb1d2: 80 of 1382 jobs had a
// spec driver that differed from the driver they ran on).
//
// ResolveDriver is now the only router. Every caller goes through it, records
// the driver and the reason it chose it in the job state, and treats an
// unreadable spec as a hard error rather than a fallback.

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// Driver aliases a round can be dispatched on.
const (
	DriverLocal      = "local"
	DriverIGPU       = "igpu"
	DriverHaiku      = "haiku"
	DriverSonnet     = "sonnet"
	DriverOpus       = "opus"
	DriverFable      = "fable"
	DriverSuperagent = "superagent"
	DriverPhoto      = "photo" // what a photo-tagged job runs as; never a spec driver
)

// DriverLoop is declared in loopclaim.go; repeated here as a value only.
const driverLoop = "loop"

// isCloudDriver reports whether a driver spends money per token. The cloud
// drivers are exactly the registry's location:cloud models (CloudDrivers);
// this list is the fast path used where the registry is not loaded.
func isCloudDriver(driver string) bool {
	switch driver {
	case DriverHaiku, DriverSonnet, DriverOpus, DriverFable:
		return true
	}
	return false
}

// IsCloudDriver reports whether a driver is a paid API driver.
func IsCloudDriver(driver string) bool { return isCloudDriver(driver) }

// KnownDrivers is the full dispatch vocabulary: spec drivers a job may name,
// plus photo, which a job never names but a round does record.
func KnownDrivers() []string {
	return []string{DriverLocal, DriverIGPU, DriverHaiku, DriverSonnet,
		DriverOpus, DriverFable, DriverSuperagent, driverLoop}
}

var driverRe = regexp.MustCompile(`^(local|igpu|haiku|sonnet|opus|fable|superagent|loop)$`)

// ValidDriver reports whether s is a driver a job may be specced with.
func ValidDriver(s string) bool { return driverRe.MatchString(strings.TrimSpace(s)) }

// Why a round ran on the driver it ran on. The set is closed on purpose: a
// divergence between the spec driver and the driver a round ran on must name
// one of these, so the next one is a known kind rather than a new mystery.
const (
	// ReasonSpec: the round ran on the job's own spec driver. The common
	// case, and the only value where driver_ran == driver_spec by choice.
	ReasonSpec = "spec"
	// ReasonNoSpecDriver: the job names no driver, so the loop's default
	// (the local brain) runs it. Legal, and recorded rather than silent.
	ReasonNoSpecDriver = "no-spec-driver"
	// ReasonNoCloudFlag: the job is specced for a cloud driver but
	// $JARVIS_CONF/no-cloud is set, so the local brain runs it instead.
	ReasonNoCloudFlag = "no-cloud-flag"
	// ReasonSupervisedAnswer: the owner typed instructions at the
	// "Who runs it?" prompt; their answer outranks the spec driver.
	ReasonSupervisedAnswer = "supervised-answer"
	// ReasonOwnerOverride: the owner named a driver explicitly
	// (jarvis-jobs add -driver, requeue -driver, a Discord command).
	ReasonOwnerOverride = "owner-override"
	// ReasonPhoto: a photo-tagged job runs as code in the swap window;
	// no model driver is involved.
	ReasonPhoto = "photo"
	// ReasonEngineDown: the spec driver's engine is unreachable and the
	// owner or the loop chose a different one to keep the queue moving.
	ReasonEngineDown = "engine-down"
	// ReasonLastRound: the spec could not be read and the round fell back
	// to the last round's driver. Retained so old state stays decodable;
	// ResolveDriver no longer returns it — a fallback that quiet is what
	// produced the opus-to-local bucket.
	ReasonLastRound = "last-round-driver"
)

// DivergenceReasons is the closed set a driver_ran != driver_spec round must
// carry. ReasonSpec and ReasonNoSpecDriver are not in it: they describe a
// round that agrees with its spec.
var DivergenceReasons = []string{
	ReasonNoCloudFlag, ReasonSupervisedAnswer, ReasonOwnerOverride,
	ReasonPhoto, ReasonEngineDown, ReasonLastRound,
}

// AllReasons is the whole closed set: the two agreement reasons plus the
// divergence reasons.
func AllReasons() []string {
	return append([]string{ReasonSpec, ReasonNoSpecDriver}, DivergenceReasons...)
}

// ValidReason reports whether s is a member of the closed reason set.
func ValidReason(s string) bool {
	for _, r := range AllReasons() {
		if r == s {
			return true
		}
	}
	return false
}

// ResolveDriver decides the driver a round runs on and why.
//
// specDriver is the job's own driver field, trimmed; empty when the job names
// none. cloudOff is the owner's no-cloud flag ($JARVIS_CONF/no-cloud).
// photo is true for a photo-tagged job, which runs as code in the swap
// window with no model driver at all.
//
// The rules, in order:
//
//   - an unrecognised spec driver is an error. It is never normalised to
//     local: a job that names a driver the queue does not know was queued by
//     something that misread the vocabulary, and running it anywhere by
//     accident is the bug this file exists to end. The caller notifies and
//     leaves the job ready.
//   - a photo job runs as code (reason photo), whatever its spec driver.
//   - a cloud driver with the no-cloud flag off runs on the local brain,
//     recorded as no-cloud-flag.
//   - a job with no driver runs on the local brain, recorded as
//     no-spec-driver. $JARVIS_CONF/driver is NOT consulted: that file is the
//     last round's driver, and using it as a router is what silently moved
//     cloud jobs to local.
func ResolveDriver(specDriver string, cloudOff, photo bool) (driver, reason string, err error) {
	specDriver = strings.TrimSpace(specDriver)
	if photo {
		return DriverPhoto, ReasonPhoto, nil
	}
	if specDriver == "" {
		return DriverLocal, ReasonNoSpecDriver, nil
	}
	if !ValidDriver(specDriver) {
		return "", "", fmt.Errorf("agentjob: job names driver %q, which the queue does not dispatch on (known: %s)",
			specDriver, strings.Join(KnownDrivers(), ", "))
	}
	if specDriver == driverLoop {
		// The event-loop runtime claims loop jobs itself (loopclaim.go);
		// agent-run never starts a round for one.
		return "", "", fmt.Errorf("agentjob: job is specced for driver %q; the loop runtime claims it, not agent-run", driverLoop)
	}
	if cloudOff && isCloudDriver(specDriver) {
		return DriverLocal, ReasonNoCloudFlag, nil
	}
	return specDriver, ReasonSpec, nil
}

// cloudIDRe picks the family out of a registry cloud model id:
// claude-sonnet-5-5 -> sonnet, claude-opus-5-5 -> opus.
var cloudIDRe = regexp.MustCompile(`^claude-([a-z]+)-[0-9]`)

// CloudDrivers returns the dispatch aliases of the registry's cloud models:
// every enabled model with location:cloud, in registry order. This is what
// makes claude-fable-5-1 and claude-haiku-5-1 dispatchable as job drivers —
// the registry already called them cloud executors (PR #363) but nothing read
// it, so the aliases did not exist.
//
// reg may be nil, in which case the built-in set is returned: the four
// Anthropic aliases the queue has always known.
func CloudDrivers(reg *registry.File) []string {
	if reg == nil {
		return []string{DriverSonnet, DriverFable, DriverHaiku, DriverOpus}
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range reg.Models {
		if m.Location != "cloud" || !m.Enabled {
			continue
		}
		g := cloudIDRe.FindStringSubmatch(m.ID)
		if g == nil {
			continue
		}
		if !seen[g[1]] {
			seen[g[1]] = true
			out = append(out, g[1])
		}
	}
	if len(out) == 0 {
		return []string{DriverSonnet, DriverFable, DriverHaiku, DriverOpus}
	}
	return out
}
