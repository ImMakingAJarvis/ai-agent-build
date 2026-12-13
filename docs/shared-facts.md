# Shared facts — where to change a value several services use

`config/facts.yaml` is the one place for values that more than one service
repeats: the brain model, slot counts, the planner/executor models and their
Plane emails, the user list. Spec: `specs/facts.md`.

To change a fact:

1. Edit its `value` in `config/facts.yaml`.
2. Move the old value to `retired:` (`value`, `was`, `since`) so it cannot
   creep back into active files.
3. Run `go test ./internal/facts/ ./specs/`.

Code reads facts through `internal/facts` (`facts.Default().Get("brain.model")`)
instead of hard-coding them. Files that may spell a value literally are listed
under `allow:`. No secrets in facts — names and settings only.

Coming in later cards: specs declare `assumes:` facts, a drift test in
`go test ./specs/`, and `jarvis-impact`.
