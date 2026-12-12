# The agent loop (ELR-1, M6.5)

How the loop runtime (`loopd`, driver `loop`, spec `specs/loopd.md`)
runs its tasks. Each milestone writes its rules down here as they land;
`docs/agent-loop.md` is the task-facing instructions (M4.10), a
different document.

## Devices (M6.5)

A registered device is one engine endpoint with its own slot set (card
m6-5a, `registry.Device`): the `devices` section of `config/models.yaml`
names `id`, `engine`, `endpoint` and `slots` per device, and each local
model names the device it runs on (`device` field). With the section
present, loopd builds one engine and one slot manager per device
(card m6-5d), and a task's model selects the engine: the tick runs on
the device the model's registry entry names — the job's model is
`Spec.WantModel` when set, else the loop's own model (card m6-5b,
`backendFor`) — and it acquires and releases its slot on that device's
slot manager. Two devices tick at the same time: each device has its
own engine and its own slots, so a slot in use on one device holds back
no tick on the other. The box registers its two devices — `gpu` at
11434 (the 4090's llama.cpp engine) and `igpu` at 11435 (the iGPU
helper, Vulkan) — so a task on the brain and a task on the helper run
alongside. A model that does not resolve to a registered device (an
unknown model, or a registry/config mismatch) runs on the loop's own
engine; with no `devices` section the legacy single-engine wiring holds
— one engine, one slot set, every tick on it — and nothing changes.
