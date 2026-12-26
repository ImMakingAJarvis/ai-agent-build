# Plan page round notes

- Stacked this branch on PR #925 (`plan-page-data`) so `loadPlanPage` and `splitPlanDoc` are reused, not copied.
- Added `planningplan.html`, the owner-only plan page route, and the backing mock-up route with the same CSP as comparison mock-ups.
- Reused `renderNotesMarkdown`; card/design text remains escaped and mock-up HTML stays sandboxed.
- Updated `specs/dashboard.md` for the new page, data path, routes, guards, and CSP.
- Tests: `TestPlanningPlanPage`, `TestTopNavOnEveryPage`, `go test ./specs/`, and the full Go build/vet/test gate passed.
- Live check: isolated branch binary on `111.1.2.27:28081` and a temporary in-container HTTP check both returned 200 for a real plan and mock-up; the running dashboard was not rebuilt or restarted.
- Gotcha: the iframe needs `/planning/plans/{id}/mockups/{page}`; registering only the page route leaves a 404 frame.
- Left: owner review/merge and deployment from main. Retarget this stacked PR to main before merging PR #925, per the stacked-PR rule.
