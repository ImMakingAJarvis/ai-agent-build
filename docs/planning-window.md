# The planning window

Planning jobs run on DeepSeek-V4.1-Flash-1214, which needs the whole 4090 and
most of the RAM, so the brain is off while they run. Specs: `specs/planner.md`,
`specs/engine-tandem-planner.md`.

1. You upload a plan on the dashboard, or assign a Plane epic to the planner
   (`jarvis-big-brain`) and move it to Planning.
2. The job waits. It is listed on `/planning`.
3. Between 01:00 and 06:00, or when you press **Run planning now**, the
   planner waits for the brain to finish its round. resourced then stops the
   brain and starts the planner engine (it loads in about a minute).
4. DeepSeek reads the repository, writes a design, draws any web page, and
   files small task cards. Vague cards are refused.
5. The brain comes back and builds the cards.

A message to Jarvis, a call or a game ends the window at once. The plan it was
on goes on in the next window from what it had saved.

**Turn it off:** untick *Planning on* on `/planning`, or
`touch ~/.local/share/jarvis/planning/disabled`.

**Go back to planning on the brain:** set the default planner on `/settings`
to Mistral 5 Nano. New plans then run on the brain straight away.

**If the brain does not come back:** resourced and the watchdog retry by
themselves. By hand:
`curl -X DELETE http://172.17.0.1:9104/window/planning`, then
`jarvis-swap status`.
