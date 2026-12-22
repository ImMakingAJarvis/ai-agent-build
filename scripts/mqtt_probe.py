#!/usr/bin/env python3
"""MQTT posture probe for the Jarvis broker — specs/rabbitmq.md "Verify live".

Raw MQTT 3.1.1 over a plain socket; no third-party dependencies.

Modes:
  anon  [HOST]              CONNECT with no credentials; expect refusal
  guest [HOST]              CONNECT as guest/guest; expect refusal
  auth  [HOST] [--env F] [--seconds N]
                            CONNECT with broker credentials (HA_MQTT_USER /
                            HA_MQTT_PASS, or RABBITMQ_USER / RABBITMQ_PASS),
                            subscribe to jarvis/sensor/# +
                            jarvis/availability, print the topics seen.

HOST defaults to 111.1.2.27 (the LAN address — the path an off-box client
takes); pass 127.0.0.1 to probe the loopback path. Env file defaults to
/home/agent/.config/jarvis/ha.env, then rabbitmq-pass.env.

Exit 0 when the observation matches the mode's expectation (anon/guest
refused, or auth accepted AND at least one topic seen); 1 otherwise.
Client ids are throwaway (mqtt-probe-<mode>-<pid>); refused connections
never reach a topic, and the auth mode only subscribes.
"""

import os
import socket
import struct
import sys
import time

DEFAULT_HOST = "111.1.2.27"
PORT = 1883
RC_NAMES = {
    0: "accepted",
    1: "unacceptable protocol version",
    2: "identifier rejected",
    3: "server unavailable",
    4: "bad user or password",
    5: "not authorized",
}


def enc_rl(n):
    out = b""
    while True:
        b = n % 128
        n //= 128
        out += bytes([b | (128 if n else 0)])
        if not n:
            return out


def connect(host, port, client_id, user=None, pw=None, timeout=6):
    """Send a CONNECT, return the CONNACK return code."""
    cid = client_id.encode()
    flags = 0x02  # clean session
    payload = b""
    if user is not None:
        flags |= 0x80
        payload += struct.pack("!H", len(user)) + user
        if pw is not None:
            flags |= 0x40
            payload += struct.pack("!H", len(pw)) + pw
    varhdr = b"\x00\x04MQTT\x04" + bytes([flags]) + struct.pack("!H", 60)
    body = varhdr + struct.pack("!H", len(cid)) + cid + payload
    s = socket.create_connection((host, port), timeout=timeout)
    try:
        s.sendall(bytes([0x10]) + enc_rl(len(body)) + body)
        hdr = s.recv(4)
        return (hdr[3] if len(hdr) >= 4 else None), s
    except BaseException:
        s.close()
        raise


def load_env_file(path):
    env = {}
    with open(path) as f:
        for line in f:
            line = line.strip()
            if "=" in line and not line.startswith("#"):
                k, v = line.split("=", 1)
                env[k.strip()] = v.strip().strip('"').strip("'")
    return env


def creds():
    for name in ("ha.env", "rabbitmq-pass.env"):
        path = os.path.expanduser("~/.config/jarvis/" + name)
        if not os.path.exists(path):
            continue
        env = load_env_file(path)
        user = env.get("HA_MQTT_USER") or env.get("RABBITMQ_USER")
        pw = env.get("HA_MQTT_PASS") or env.get("RABBITMQ_PASS")
        if user and pw:
            return user.encode(), pw.encode(), path
    sys.exit("no credentials found in ha.env / rabbitmq-pass.env — run scripts/jarvis-rabbit-env")


def subscribe_and_listen(s, seconds):
    filters = [b"jarvis/sensor/#", b"jarvis/availability"]
    subs = b"".join(struct.pack("!H", len(f)) + f + b"\x00" for f in filters)
    s.sendall(bytes([0x82]) + enc_rl(len(subs) + 2) + struct.pack("!H", 1) + subs)
    s.settimeout(seconds + 2)
    topics, buf, t0 = {}, b"", time.time()
    while time.time() - t0 < seconds:
        try:
            d = s.recv(65536)
        except socket.timeout:
            break
        if not d:
            break
        buf += d
        while len(buf) >= 2:
            t = buf[0] >> 4
            mult, rl, i = 1, 0, 1
            while i < len(buf):
                b = buf[i]
                i += 1
                rl += (b & 127) * mult
                mult *= 128
                if not (b & 128):
                    break
            else:
                break  # incomplete remaining length
            if len(buf) < i + rl:
                break
            pkt, buf = buf[i : i + rl], buf[i + rl :]
            if t == 9:
                print("SUBACK ok")
            elif t == 3:
                tl = struct.unpack("!H", pkt[0:2])[0]
                topic = pkt[2 : 2 + tl].decode(errors="replace")
                topics[topic] = topics.get(topic, 0) + 1
    return topics


def main():
    args = sys.argv[1:]
    if not args or args[0] not in ("anon", "guest", "auth"):
        sys.exit(__doc__)
    mode = args[0]
    host, seconds, envfile = DEFAULT_HOST, 8, None
    rest = args[1:]
    while rest:
        if rest[0] == "--seconds":
            seconds = int(rest[1]); rest = rest[2:]
        elif rest[0] == "--env":
            envfile = rest[1]; rest = rest[2:]
        else:
            host = rest[0]; rest = rest[1:]

    if mode == "auth":
        user, pw, src = creds() if not envfile else (
            lambda e: (e["HA_MQTT_USER"].encode(), e["HA_MQTT_PASS"].encode(), envfile))(
                load_env_file(envfile))
        rc, s = connect(host, PORT, f"mqtt-probe-auth-{os.getpid()}", user, pw)
        print(f"{host}:{PORT} auth ({src}) -> CONNACK rc={rc} ({RC_NAMES.get(rc, '?')})")
        if rc != 0:
            sys.exit(1)
        topics = subscribe_and_listen(s, seconds)
        s.close()
        print(f"topics seen in {seconds}s: {len(topics)}")
        for t in sorted(topics):
            print(f"  {t} x{topics[t]}")
        if not topics:
            print("FAIL: no topics — publisher down or broker MQTT not delivering")
            sys.exit(1)
        sys.exit(0)

    # anon / guest: a refusal is the PASS condition
    user = b"guest" if mode == "guest" else None
    pw = b"guest" if mode == "guest" else None
    rc, s = connect(host, PORT, f"mqtt-probe-{mode}-{os.getpid()}", user, pw)
    s.close()
    verdict = RC_NAMES.get(rc, f"rc={rc}")
    print(f"{host}:{PORT} {mode} -> CONNACK rc={rc} ({verdict})")
    if rc == 0:
        print("FAIL: connection ACCEPTED — anonymous/guest access is possible!")
        sys.exit(1)
    print("PASS: refused as expected")
    sys.exit(0)


if __name__ == "__main__":
    main()