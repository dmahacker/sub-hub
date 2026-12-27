"""Offline, in-memory minute reader and isolated Mihomo loopback check."""

import argparse
import calendar
import json
import re
import secrets
import socket
import subprocess
import tempfile
import time
from contextlib import closing, contextmanager
from copy import deepcopy
from datetime import datetime
from http.client import HTTPConnection
from pathlib import Path
from urllib.parse import urlencode

MINUTE_NS = 60_000_000_000


def require(condition, message):
    if not condition:
        raise ValueError(message)


def uint(value) -> int:
    if type(value) is not int or not 0 <= value < 2**64:
        raise ValueError("invalid unsigned counter")
    return value


def utc_ns(value):
    require(isinstance(value, str), "missing timestamp")
    stamp = re.fullmatch(r"([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]{1,9}))?Z", value)
    if not stamp:
        raise ValueError("expected UTC RFC3339Nano")
    seconds = calendar.timegm(datetime.fromisoformat(stamp[1]).timetuple())
    return seconds * 10**9 + int((stamp[2] or "").ljust(9, "0"))


def totals(items):
    return (sum(uint(item.get("upload")) for item in items),
            sum(uint(item.get("download")) for item in items))


def validate_minute(bucket, seq, previous):
    require(isinstance(bucket, dict) and uint(bucket.get("seq")) == seq, "noncontiguous sequence")
    start, end = utc_ns(bucket.get("from")), utc_ns(bucket.get("to"))
    covered = uint(bucket.get("coveredMs"))
    require(bucket.get("gap") in ("", "clock"), "invalid minute gap")
    # A jump can seal a zero-duration fragment with bytes already counted.
    boundary = (start // MINUTE_NS + 1) * MINUTE_NS
    require(start <= end <= boundary and covered == (end - start) // 1_000_000,
            "invalid UTC bucket or coverage")
    if not bucket["gap"]:
        require(end == boundary and (seq == 1 or start % MINUTE_NS == 0), "unaligned minute")
        if previous:
            require(start == utc_ns(previous["to"]), "unmarked clock jump")
    validate_rows(bucket)


def validate_labels(labels):
    origin = uint(labels.get("origin"))
    chain = labels.get("chain")
    require(all(isinstance(labels.get(k), str) for k in
                ("marker", "sourceIP", "host", "rule", "rulePayload", "terminalType"))
            and isinstance(chain, list) and all(isinstance(name, str) for name in chain),
            "invalid labels")
    if not origin:
        require(not labels["marker"] and "groupTypes" not in labels, "unverified origin evidence")
        return
    require(chain and labels["terminalType"] and re.fullmatch(r"[0-9a-f]{32}", labels["marker"]),
            "invalid origin evidence")
    types = labels.get("groupTypes", [])
    require(isinstance(types, list) and len(types) == len(chain) - 1
            and all(t in ("Selector", "URLTest", "Fallback", "LoadBalance") for t in types),
            "invalid static group evidence")


def validate_rows(bucket):
    rows = bucket.get("rows")
    if not isinstance(rows, list) or len(rows) > 1026:
        raise ValueError("invalid rows")
    seen = set()
    groups = 0
    for row in rows:
        require(isinstance(row, dict) and isinstance(row.get("labels"), dict), "invalid row")
        labels, observed, reason = row["labels"], uint(row.get("observed")), row.get("reason")
        if reason == "":
            groups += 1
            require(groups <= 1024, "too many ordinary groups")
            validate_labels(labels)
            key = (json.dumps(labels, sort_keys=True), observed)
        else:
            require(reason in ("overflow", "unsafe") and not labels and observed == 0, "invalid fallback")
            key = reason
        require(key not in seen, "duplicate group")
        seen.add(key)
    require(totals(rows) == totals([bucket]), "row totals disagree with minute")


class Reader:
    """Small synthetic run only. Commit a whole validated page or nothing."""

    def __init__(self):
        self.cursor = None
        self.latest_by_process = {}
        self.minutes = {}
        self.gaps = []
        self.requests = 0

    def totals(self):
        return totals(self.minutes.values())

    def poll(self, get):
        while True:
            cursor = self.cursor
            path = "/traffic/minutes"
            if cursor:
                path += "?" + urlencode({"process": cursor[0], "after": cursor[1]})
            self.requests += 1
            page = get(path)
            self.accept(page, cursor)
            if not page["more"]:
                return

    def accept(self, page, requested):
        require(isinstance(page, dict) and uint(page.get("version")) == 1, "invalid page version")
        process, gap = page.get("process"), page.get("gap")
        require(isinstance(process, str) and process, "missing process")
        first, last = uint(page.get("earliest")), uint(page.get("latest"))
        require(first == (max(1, last - 9) if last else 0), "invalid window")
        buckets = page.get("minutes")
        if not isinstance(buckets, list) or len(buckets) > 2:
            raise ValueError("invalid page size")

        expected_gap = ""
        after = max(0, first - 1)
        if requested:
            if process != requested[0]:
                expected_gap = "restart"
            elif requested[1] < after:
                expected_gap = "expired"
            else:
                after = requested[1]
        end = after + len(buckets)
        require(end <= last and (buckets or end == last) and page.get("more") is (end < last),
                "inconsistent pagination")

        previous = self.minutes.get((process, after))
        staged = {}
        for seq, bucket in enumerate(buckets, after + 1):
            validate_minute(bucket, seq, previous)
            if bucket.get("gap") and not expected_gap:
                expected_gap = "clock"
            key = (process, seq)
            require(key not in self.minutes or self.minutes[key] == bucket, "sealed minute changed")
            staged[key] = previous = bucket
        require(gap == expected_gap, "incorrect gap")
        if requested != self.cursor:
            require(staged.keys() <= self.minutes.keys(), "stale response")
            return
        require(last >= self.latest_by_process.get(process, 0), "latest regressed within process")
        self.minutes.update(deepcopy(staged))
        self.latest_by_process[process] = last
        self.cursor = (process, end)
        if gap:
            self.gaps.append(gap)


LOOPBACK = "127.0.0.1"
MAX_BODY = 4 * 1024 * 1024
MARKER_A = "a" * 32
MARKER_B = "b" * 32


class Controller:
    def __init__(self, port, secret):
        self.port = port
        self.headers = {"Authorization": "Bearer " + secret, "Content-Type": "application/json"}

    def __call__(self, path, payload=None):
        # No inherited proxy, redirects, or controller diagnostics in errors.
        with closing(HTTPConnection(LOOPBACK, self.port, timeout=5)) as conn:
            if payload is None:
                conn.request("GET", path, headers=self.headers)
            else:
                conn.request("PUT", path, json.dumps({"payload": payload}), self.headers)
            with conn.getresponse() as response:
                require(response.status == (200 if payload is None else 204),
                        f"controller HTTP {response.status}")
                if payload is None:
                    body = response.read(MAX_BODY + 1)
                    require(len(body) <= MAX_BODY and not response.length, "invalid controller body size")
                    return json.loads(body)


@contextmanager
def listener(kind):
    with socket.socket(socket.AF_INET, kind) as sock:
        sock.settimeout(5)
        sock.bind((LOOPBACK, 0))
        if kind == socket.SOCK_STREAM:
            sock.listen()
        yield sock


def config(controller, secret, tunnels, marker):
    return json.dumps({
        "external-controller": f"{LOOPBACK}:{controller}", "secret": secret,
        "allow-lan": False, "mode": "rule", "find-process-mode": "off",
        "tun": {"enable": False}, "dns": {"enable": False}, "geo-auto-update": False,
        "tunnels": tunnels,
        "proxy-groups": [
            {"name": "subhub-meta-" + marker, "type": "select", "hidden": True, "proxies": ["DIRECT"]},
            {"name": "ProbeTCP", "type": "select", "proxies": ["DIRECT"]},
            {"name": "ProbeUDP", "type": "select", "proxies": ["DIRECT"]},
        ],
        "rules": ["NETWORK,TCP,ProbeTCP", "NETWORK,UDP,ProbeUDP", "MATCH,REJECT"],
    })


def tcp_exchange(client, target, up, down):
    for source, dest, size in ((client, target, up), (target, client, down)):
        source.sendall(b"x" * size)
        remaining = size
        while remaining:
            data = dest.recv(remaining)
            require(data and data == b"x" * len(data), "TCP delivery failed")
            remaining -= len(data)


@contextmanager
def tcp_pair(address, server):
    with socket.create_connection(address, timeout=5) as client, server.accept()[0] as target:
        target.settimeout(5)
        yield client, target


def udp_exchange(address, server):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as client:
        client.settimeout(5)
        client.connect(address)
        client.send(b"u" * 29)
        packet, peer = server.recvfrom(1024)
        require(packet == b"u" * 29 and peer[0] == LOOPBACK, "UDP upload failed")
        server.sendto(b"d" * 31, peer)
        require(client.recv(1024) == b"d" * 31, "UDP download failed")


def check_rows(first, second):
    # Distinct asymmetric byte counts identify each exchange independently of row order.
    def match(bucket, up, down, marker, group="ProbeTCP"):
        matches = [r for r in bucket["rows"] if (r["upload"], r["download"]) == (up, down)]
        require(len(matches) == 1, f"missing {group} row {up}/{down}")
        row = matches[0]
        labels = row["labels"]
        require(not row["reason"] and labels["sourceIP"] == LOOPBACK and labels["marker"] == marker
                and labels["chain"] == ["DIRECT", group] and labels["terminalType"].lower() == "direct"
                and labels.get("groupTypes") == ["Selector"]
                and labels["rule"].lower() == "network", f"incorrect {group} attribution")
        return labels["origin"], row["observed"]

    require(len(first["rows"]) == 5 and len(second["rows"]) == 1, "unexpected group count")
    a1, seen_a1 = match(first, 11, 13, MARKER_A)
    b, seen_b = match(first, 19, 23, MARKER_B)
    a2, seen_a2 = match(first, 37, 41, MARKER_A)
    require(min(a1, b, a2) > 0 and len({a1, b, a2}) == 3, "invalid reload epochs")
    require((a1, b, a2) == (seen_a1, seen_b, seen_a2), "wrong current origin")
    require(match(first, 29, 31, MARKER_B, "ProbeUDP") == (b, b), "wrong UDP origin")
    require(match(first, 7, 17, MARKER_A) == (a1, b), "lost A1 during B")
    require(match(second, 43, 47, MARKER_A) == (a1, a2), "lost A1 across UTC boundary")
    return {"A1": a1, "B": b, "A2": a2}


def exercise(controller, tcp, udp, tcp_addr, udp_addr, config_a, config_b):
    reader = Reader()
    # Leave margin on both sides of the boundary; never send in a minute we won't seal.
    phase = time.time() % 60
    if phase > 30 or phase < 5:
        time.sleep((5 - phase) % 60)
    before = controller("/connections")
    start = time.time()
    reader.poll(controller)
    initial_cursor = reader.cursor
    with tcp_pair(tcp_addr, tcp) as long_pair:
        tcp_exchange(*long_pair, 11, 13)
        controller("/configs", config_b)
        tcp_exchange(*long_pair, 7, 17)
        with tcp_pair(tcp_addr, tcp) as short:
            tcp_exchange(*short, 19, 23)
        udp_exchange(udp_addr, udp)
        controller("/configs", config_a)
        with tcp_pair(tcp_addr, tcp) as short:
            tcp_exchange(*short, 37, 41)
        require(time.time() // 60 == start // 60, "reload crossed UTC boundary")
        time.sleep(max(0, start + 60 - time.time()))
        reader.poll(controller)
        first = reader.minutes.get(reader.cursor)
        require(reader.cursor != initial_cursor and first and not reader.gaps
                and utc_ns(first["to"]) // MINUTE_NS == start // 60 + 1
                and (first["upload"], first["download"]) == (103, 125),
                "first active minute missing or incorrect at second poll")
        tcp_exchange(*long_pair, 43, 47)
    require(time.time() // 60 == start // 60 + 1, "missed second UTC minute")
    time.sleep(max(0, start + 120 - time.time()))
    reader.poll(controller)
    after = controller("/connections")
    delta = tuple(uint(after[k]) - uint(before[k]) for k in ("uploadTotal", "downloadTotal"))
    require(not reader.gaps and reader.requests == 3, "unexpected gaps or minute pagination")
    require(reader.totals() == delta == (146, 172), "sealed, global and synthetic totals disagree")
    active = [m for m in reader.minutes.values() if m["upload"] or m["download"]]
    require(len(active) == 2 and all(utc_ns(m["to"]) // MINUTE_NS == start // 60 + i
                                     for i, m in enumerate(active, 1)), "wrong UTC minute")
    epochs = check_rows(*active)
    return {"minuteRequests": reader.requests, "gaps": reader.gaps, "epochs": epochs,
            "upload": delta[0], "download": delta[1], "groups": [len(m["rows"]) for m in active]}


def wait_for_tunnel(address, server):
    # /version can be live before the tunnel forwards. Do not send any bytes before baseline.
    for _ in range(20):
        try:
            with tcp_pair(address, server):
                return
        except (ConnectionRefusedError, TimeoutError):
            time.sleep(0.05)
    raise ValueError("tunnel startup timeout")


def verify(binary):
    binary = binary.resolve(strict=True)
    with tempfile.TemporaryDirectory(dir=binary.parent) as home, \
            listener(socket.SOCK_STREAM) as tcp, listener(socket.SOCK_DGRAM) as udp:
        secret = secrets.token_hex(32)
        with listener(socket.SOCK_STREAM) as api, listener(socket.SOCK_STREAM) as stream, \
                listener(socket.SOCK_DGRAM) as datagram:
            port = api.getsockname()[1]
            tcp_addr, udp_addr = stream.getsockname(), datagram.getsockname()
            tunnels = [f"tcp,{LOOPBACK}:{tcp_addr[1]},{LOOPBACK}:{tcp.getsockname()[1]}",
                       f"udp,{LOOPBACK}:{udp_addr[1]},{LOOPBACK}:{udp.getsockname()[1]}"]
            a = config(port, secret, tunnels, MARKER_A)
            b = config(port, secret, tunnels, MARKER_B)
            path = Path(home) / "config.yaml"
            path.write_text(a, encoding="utf-8")
        controller = Controller(port, secret)
        with subprocess.Popen([binary, "-d", home, "-f", path], cwd=home,
                              env={"HOME": home, "MIHOMO_MINUTE_STATS": "1"},
                              stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL) as child:
            try:
                for _ in range(100):
                    require(child.poll() is None, "Mihomo exited during startup")
                    try:
                        controller("/version")
                        break
                    except ConnectionRefusedError:
                        time.sleep(0.05)
                else:
                    raise ValueError("controller startup timeout")
                tcp.settimeout(0.2)
                wait_for_tunnel(tcp_addr, tcp)
                tcp.settimeout(5)
                return exercise(controller, tcp, udp, tcp_addr, udp_addr, a, b)
            finally:
                child.terminate()
                try:
                    child.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=["verify"])
    parser.add_argument("--binary", required=True, type=Path)
    args = parser.parse_args()
    print(json.dumps(verify(args.binary)))
