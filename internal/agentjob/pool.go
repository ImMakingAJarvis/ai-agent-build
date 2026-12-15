package agentjob

import "strings"

// Pools and affinity (plan-jobs-db, pgq-9, Design §3). A pool is what a
// job needs; a slot is a worker that provides it. The pool travels in the
// jobs row and in the outbox routing key "<pool>.<affinity>", so a new
// kind of slot needs no queue code: whoever serves pool X claims jobs
// whose routing key says X.
const (
	PoolBrain = "brain" // driver local/empty and superagent — the agent-run local lane
	PoolIGPU  = "igpu"  // driver igpu — the helper lane
	PoolCloud = "cloud" // driver sonnet/opus/fable — the agent-cloud workers
	PoolLoop  = "loop"  // driver loop — loopd, box-only by design
	PoolPhoto = "photo" // tag photo, any driver — the photo window
)

// Affinity values: a node's name, or "any" for a job a worker on any node
// may take.
const (
	AffinityAny     = "any"
	DefaultAffinity = "box" // until the M1 plan proves a remote runner
)

// NodeTagPrefix pins a job to one node: tag "node:m1" -> affinity "m1".
const NodeTagPrefix = "node:"

// TagAnywhere frees a job from the default affinity: a worker on any node
// may take it.
const TagAnywhere = "anywhere"

// PoolFor maps a job's driver and tags onto the pool that serves it
// (Design §3's table, in order):
//
//	tag photo (any driver) -> photo   the photo window
//	driver local/empty, superagent -> brain   agent-run local lane
//	driver igpu -> igpu               agent-run local lane (helper)
//	driver sonnet/opus/fable -> cloud agent-cloud workers
//	driver loop -> loop               loopd
//	any other driver X -> X           whoever serves pool X
func PoolFor(sp Spec) string {
	if sp.HasTag(TagPhoto) {
		return PoolPhoto
	}
	switch sp.Driver {
	case "", "local", "superagent":
		return PoolBrain
	case "igpu":
		return PoolIGPU
	case "sonnet", "opus", "fable":
		return PoolCloud
	case "loop":
		return PoolLoop
	default:
		return sp.Driver
	}
}

// AffinityFor says which node may run a job: tag "node:<n>" pins it to n,
// tag "anywhere" frees it, otherwise def — the store setting
// default_affinity (Store.DefaultAffinity), "box" until a remote runner is
// proven. A worker on node N claims jobs whose affinity is "any" or "N".
func AffinityFor(sp Spec, def string) string {
	for _, tag := range sp.Tags {
		if tag == TagAnywhere {
			return AffinityAny
		}
		if n, ok := strings.CutPrefix(tag, NodeTagPrefix); ok && n != "" {
			return n
		}
	}
	if def == "" {
		return DefaultAffinity
	}
	return def
}

// settingDefaultAffinity is the store setting naming the affinity a job
// gets when no node: tag pins it (Design §3: "box until the M1 plan proves
// a remote runner").
const settingDefaultAffinity = "default_affinity"

// DefaultAffinity returns the configured default affinity: the
// default_affinity setting, or "box" when it is unset, empty or unreadable
// — a bad preference must never wedge the queue.
func (s *Store) DefaultAffinity() string {
	v, err := s.GetSetting(settingDefaultAffinity)
	if err != nil || v == "" {
		return DefaultAffinity
	}
	return v
}
