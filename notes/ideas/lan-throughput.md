# lan-throughput — the LAN is 1 GbE at 1.4 ms RTT; the 4090, not the network, is the real limit

Think job `think-lan-throughput`, 2026-12-05. All numbers measured from this
box (111.1.2.27) today unless noted. Complements `lan-security-audit.md`
(who can reach what) and `lan-peers-readout.md` (what the peers hold).

## Measured

| Path / quantity | Value | How |
|---|---|---|
| Box uplink | **wired 1 GbE** (`enxf44dad08206f`, `ethtool` Speed 1000 Mb/s, autoneg off, MTU 1500) | host |
| Box Wi-Fi | `wlp7s0` **DOWN** — the box is effectively wired-only right now (it also holds a .57 Wi-Fi address when the radio is up) | `ip -br link` |
| RTT → Plane (111.1.2.222) | 1.36–1.42 ms avg 1.39, jitter (mdev) **0.017 ms**, 0% loss | `ping -c 6` |
| RTT → HA (111.1.2.200) | 1.46–1.54 ms avg 1.50, jitter **0.024 ms**, 0% loss | `ping -c 6` |
| HTTP via HA reverse proxy (:80) | page in 8.7 ms vs Plane :8088 in 4.5 ms → **proxy adds ~4 ms** — negligible | `curl -w time_total` |
| Throughput box ← NAS | **~103–138 Mbps** sustained on 9–280 KB files (12.8–17.2 MB/s); TCP ramp-limited (BDP ≈ 175 KB at 1 GbE/1.4 ms), so a real ceiling test needs a large transfer | `curl -w speed_download` on Plane static assets |
| Observed stream demand | **~1 KB/s peak over 24 h** on the uplink (Prometheus `node_network_transmit_bytes_total{device="eth0"}`, `max_over_time rate[10m]` over 24 h) — no active video streaming has been observed at all | Prometheus :9090 |
| Media volume | NVMe (`nvme1n1p2`, 915 GB, 91 % full) — sequential reads ≫ 1 GbE | `df` |

The NAS (Plane's box) is the other measured endpoint: its Caddy/uvicorn and
CPU could cap single-connection throughput below 1 GbE, but the floor I
measured (~100 Mbps) is already 5–20× everything below.

## What each workload needs

**4K direct play (Reel/Jellyfin).** 4K HEVC content is ~20–60 Mbps
(high-bitrate up to ~80). The server side of a 1 GbE link is 125 MB/s →
**2–6 concurrent 4K direct streams fit on the wire**, and direct play needs
zero GPU — it is a byte pipe from NVMe to NIC. Server side is not the limit;
the only unmeasured link is the *client's* (Wi-Fi laptop/phone/TV).

**4K transcode.** Reel/Jellyfin transcodes with `h264_nvenc -preset p1`
(`docs/reel/jellyfin-baseline.md:47-60`); a 720p NVENC session was measured
to add negligible VRAM. A 4K session needs roughly 2–4 GB free VRAM:
borderline at brain-idle (~4.4 GB free per the 12-05 snapshot), impossible
mid-conversation (1.5–2.7 GB free). **The 4090, not the LAN, is the limit on
Reel transcoding.** Wire cost of a 1080p/720p HLS transcode is 8–20 Mbps —
trivial on 1 GbE.

**Moshi voice call.** Opus 24 kHz mono, ~32–64 kbps each direction →
**< 0.2 Mbps total**, and it needs single-digit-ms jitter; measured jitter is
0.02 ms. The network is invisible to the voice path. The real voice limits
are (1) VRAM: Moshi bf16 is 16–18 GB vs the brain's 18.5 GB — they never
coexist, so voice runs only in the voice swap window (and `jarvis-moshi` is
exited *right now*, per the 12-05 snapshot), and (2) model latency: ~160 ms
for Moshi vs seconds for the current STT→brain→TTS path.

## Verdict

Network is not the bottleneck for either path, on the server side. For Reel,
the 4090 (VRAM co-residency with the brain) gates transcoding and 4K-direct
needs nothing from the GPU. For voice, the LAN cost is < 0.2 % of a link.
The one link nobody has measured is the client's Wi-Fi — the only place a 4K
stream could actually struggle (2.4 GHz congestion, weak signal).

## Options / next steps

1. **Measure the client link (10 min, closes the gap):** `sudo apt install
   iperf3` here, run `iperf3 -s` on the box, and have Nathan run
   `iperf3 -c 111.1.2.27` from his Wi-Fi client / TV. This is the only
   unmeasured segment in both paths.
2. **If 4K-over-Wi-Fi is a goal:** put the TV/client on 5 GHz/6 GHz or wire
   the TV; cap the transcode output at 25–40 Mbps when the client is Wi-Fi.
   Direct play of an existing 4K file is unaffected by any of this.
3. **Make stream demand visible:** add a Grafana panel for the eth0 NIC
   rate (a 24 h peak of 1 KB/s means nobody would notice a stream starting
   or stalling); optionally log Reel/Jellyfin playback bitrates to the
   metrics the dashboard already scrapes.
4. **2.5/10 GbE upgrade: not justified.** Measured demand is single-digit
   Mbps; revisit only if multi-4K or a NAS↔box bulk-copy workload appears.
5. **Voice: no network work exists.** Priorities stay ELR-139 (voice swap
   window on the resourced tick) and the latency map
   (`think-voice-latency-map`); the LAN will never be on that critical path.

## Recommendation

Do #1 once (it is cheap and retires the only unknown), then treat the 4090
as the binding constraint for both Reel transcoding and voice, and the
client Wi-Fi as the binding constraint for 4K direct play. No network
infrastructure change is warranted on the measured numbers.
