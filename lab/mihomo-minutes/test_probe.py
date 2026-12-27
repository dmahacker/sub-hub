import copy
import json
import socket
import subprocess
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from unittest.mock import patch

import probe
from probe import Reader


def minute(seq):
    return {"seq": seq, "from": f"2026-12-27T00:{seq - 1:02}:00Z",
            "to": f"2026-12-27T00:{seq:02}:00Z", "coveredMs": 60000, "gap": "",
            "upload": 3, "download": 5,
            "rows": [{"labels": {}, "observed": 0, "reason": "unsafe",
                      "upload": 3, "download": 5}]}


def page(*minutes, process="one", earliest=1, latest=None, gap=""):
    last = minutes[-1]["seq"] if minutes else 0
    if latest is None:
        latest = last
    return {"process": process, "version": 1, "earliest": earliest if latest else 0,
            "latest": latest, "gap": gap, "more": bool(minutes and last < latest),
            "minutes": list(minutes)}


class ReaderTest(unittest.TestCase):
    def test_replay_restart_expiry(self):
        reader = Reader()
        first = page(minute(1))
        reader.accept(first, None)
        # Three sealed minutes accrued offline: resume in two requests.
        replies = iter([page(minute(2), minute(3), latest=4), page(minute(4))])
        paths = []

        def get(path):
            paths.append(path)
            return next(replies)

        reader.poll(get)
        self.assertEqual(paths, ["/traffic/minutes?process=one&after=1",
                                 "/traffic/minutes?process=one&after=3"])
        reader.accept(first, None)
        self.assertEqual(reader.cursor, ("one", 4))
        self.assertEqual(reader.totals(), (12, 20))
        reader.accept(page(minute(6), minute(7), earliest=6, latest=15, gap="expired"),
                      reader.cursor)
        self.assertNotIn(("one", 5), reader.minutes)
        reader.accept(page(process="two", gap="restart"), reader.cursor)
        self.assertEqual(reader.cursor, ("two", 0))
        reader.accept(page(minute(1), process="two"), reader.cursor)
        reader.accept(first, None)
        self.assertEqual(reader.cursor, ("two", 1))
        self.assertEqual(reader.gaps, ["expired", "restart"])
        self.assertEqual(reader.totals(), (21, 35))

    def test_regressing_latest_keeps_cursor(self):
        reader = Reader()
        replies = iter([page(minute(1), minute(2), latest=3), page(latest=2)])
        with self.assertRaisesRegex(ValueError, "latest"):
            reader.poll(lambda path: next(replies))
        self.assertEqual(reader.cursor, ("one", 2))
        self.assertEqual(reader.totals(), (6, 10))
        before = copy.deepcopy(vars(reader))
        with self.assertRaisesRegex(ValueError, "latest"):
            reader.accept(page(latest=2), reader.cursor)
        self.assertEqual(vars(reader), before)
        reader.poll(lambda path: page(minute(3)))
        self.assertEqual(reader.cursor, ("one", 3))
        self.assertEqual(reader.totals(), (9, 15))

    def test_failed_page_keeps_cursor(self):
        reader = Reader()
        reader.accept(page(minute(1)), None)
        before = copy.deepcopy(vars(reader))
        for change in [{"seq": 4}, {"seq": 2}, {"upload": 4}, {"download": False},
                       {"rows": []}, {"rows": [{}]}, {"coveredMs": 60001},
                       {"to": "2026-12-27T00:02:59Z"}, {"gap": "clock"},
                       {"from": "2026-12-27T00:02:00.000000001Z"}]:
            bad = page(minute(2), minute(3))
            bad["minutes"][1].update(change)
            with self.subTest(change=change), self.assertRaises(ValueError):
                reader.accept(bad, reader.cursor)
            self.assertEqual(vars(reader), before)
        for bad in [page(minute(3)), page(minute(2), process="two"),
                    page(minute(2), gap="expired"), page(minute(2), latest=14),
                    page(minute(2), minute(3), minute(4)), page(),
                    dict(page(minute(2)), more=True), dict(page(minute(2)), version=True)]:
            with self.subTest(page=bad), self.assertRaises(ValueError):
                reader.accept(bad, reader.cursor)
            self.assertEqual(vars(reader), before)
        reader.accept(page(minute(2), minute(3)), reader.cursor)
        self.assertEqual(reader.totals(), (9, 15))

    def test_partial_coverage(self):
        reader = Reader()
        partial = minute(1)
        partial.update({"from": "2026-12-27T00:00:43.123456789Z", "coveredMs": 16876})
        with self.assertRaises(ValueError):
            reader.accept(page(dict(partial, coveredMs=60000)), None)
        reader.accept(page(partial), None)
        self.assertEqual(reader.minutes["one", 1]["coveredMs"], 16876)
        jumped = dict(minute(10), seq=2, gap="clock", to="2026-12-27T00:09:10Z", coveredMs=10000)
        with self.assertRaises(ValueError):
            reader.accept(page(dict(jumped, coveredMs=60000), gap="clock"), reader.cursor)
        rolled_back = dict(minute(5), seq=3, gap="clock")
        reader.accept(page(jumped, rolled_back, gap="clock"), reader.cursor)
        self.assertEqual(reader.cursor, ("one", 3))
        self.assertEqual(reader.gaps, ["clock"])
        self.assertEqual(reader.totals(), (9, 15))

    def test_empty_and_coincident_clock_gap(self):
        reader = Reader()
        empty = dict(minute(1), upload=0, download=0, rows=[])
        reader.accept(page(empty), None)
        clock = dict(minute(1), gap="clock", to=empty["from"], coveredMs=0)
        reader.accept(page(clock, process="two", gap="restart"), reader.cursor)
        self.assertEqual(reader.minutes["two", 1]["gap"], "clock")
        self.assertEqual(reader.totals(), (3, 5))

    def test_inconsistent_window_and_replay(self):
        reader = Reader()
        updated = minute(1)
        reader.accept(page(updated), None)
        with self.assertRaises(ValueError):
            reader.accept(page(minute(2), earliest=2), reader.cursor)
        updated["rows"][0]["reason"] = "overflow"
        with self.assertRaises(ValueError):
            reader.accept(page(updated), None)
        self.assertEqual(reader.cursor, ("one", 1))
        self.assertEqual(reader.minutes["one", 1], minute(1))

    def test_static_group_evidence(self):
        row = traffic_row(3, 5, 1, 2, "a")
        reader = Reader()
        for change in [{"groupTypes": []}, {"groupTypes": ["Selector", "Selector"]},
                       {"groupTypes": ["Invalid"]}, {"groupTypes": [None]},
                       {"marker": "A" * 32}, {"marker": "subhub-meta-" + "a" * 32},
                       {"origin": 0}, {"chain": []}]:
            bad = dict(row, labels=dict(row["labels"], **change))
            with self.subTest(change=change), self.assertRaises(ValueError):
                reader.accept(page(dict(minute(1), rows=[bad])), None)
            self.assertIsNone(reader.cursor)
        del row["labels"]["groupTypes"]
        bucket = dict(minute(1), rows=[row])
        with self.assertRaises(ValueError):
            reader.accept(page(bucket), None)
        row["labels"].update(origin=0, marker="")
        reader.accept(page(bucket), None)  # Unproven chain, no groupTypes evidence.
        self.assertEqual(reader.totals(), (3, 5))

    def test_bad_group_rolls_back_whole_page(self):
        reader = Reader()
        row = traffic_row(3, 5, 1, 2, "a")
        for bad in [dict(row, observed=2**64), dict(row, observed=-1),
                    dict(row, labels=dict(row["labels"], origin=False)),
                    dict(row, labels="{}"), dict(row, reason="overflow")]:
            with self.subTest(row=bad), self.assertRaises(ValueError):
                reader.accept(page(minute(1), dict(minute(2), rows=[bad])), None)
            self.assertIsNone(reader.cursor)
            self.assertEqual(reader.minutes, {})
        with self.assertRaises(ValueError):
            reader.accept(page(dict(minute(1), rows=[row, row], upload=6, download=10)), None)
        reader.accept(page(dict(minute(1), rows=[row, dict(row, observed=1)], upload=6, download=10)), None)
        self.assertEqual(reader.totals(), (6, 10))


def traffic_row(up, down, origin, observed, marker, group="ProbeTCP"):
    return {"labels": {"origin": origin, "marker": marker * 32,
                       "sourceIP": "127.0.0.1", "host": "", "rule": "Network",
                       "rulePayload": "", "chain": ["DIRECT", group], "terminalType": "Direct",
                       "groupTypes": ["Selector"]},
            "observed": observed, "reason": "", "upload": up, "download": down}


class ReplayTest(unittest.TestCase):
    def test_missing_final_patch_stops_before_clone(self):
        lab = Path(__file__).resolve().parent
        work = lab.parents[1] / ".superpowers/sdd/2026-12-27-mihomo-minute-stats"
        work.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=work) as tmp:
            fixture = Path(tmp) / "lab/mihomo-minutes"
            (fixture / "patches").mkdir(parents=True)
            (fixture / "replay.sh").write_bytes((lab / "replay.sh").read_bytes())
            for name in ("0001-ledger.patch", "0002-trackers.patch", "0003-epochs.patch"):
                (fixture / "patches" / name).touch()
            result = subprocess.run(["bash", "replay.sh"], cwd=fixture, capture_output=True,
                                    text=True, env={"GIT_ALLOW_PROTOCOL": ""})
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("0004-route.patch", result.stderr)


class BenchmarkTest(unittest.TestCase):
    def test_bench_requires_actual_delivery_and_seal(self):
        bucket = dict(minute(1), rows=[traffic_row(3, 5, 1, 1, "a")])
        reader = Reader()
        reader.accept(page(bucket), None)
        after = {"uploadTotal": 3, "downloadTotal": 5}
        probe.check_delivery(after, (3, 5), reader)
        for actual in [(3, 4), (0, 5), (5, 3)]:
            with self.assertRaises(ValueError):
                probe.check_delivery(after, actual, reader)
        for bad in [minute(1), dict(bucket, coveredMs=59999),
                    dict(bucket, rows=[traffic_row(3, 5, 1, 2, "a")])]:
            reader.minutes[reader.cursor] = bad
            with self.assertRaises(ValueError):
                probe.check_delivery(after, (3, 5), reader)
        with self.assertRaises(ValueError):
            probe.check_delivery(after, (3, 5), Reader())

    def test_bench_requires_stable_epoch_direct_and_network(self):
        after = {"uploadTotal": 6, "downloadTotal": 10}
        first = dict(minute(1), rows=[traffic_row(3, 5, 4, 4, "a")])
        for change in [{}, {"origin": 5}, {"terminalType": "Reject"}, {"rule": "Match"}]:
            with self.subTest(change=change):
                row = traffic_row(3, 5, 4, change.get("origin", 4), "a")
                row["labels"].update(change)
                reader = Reader()
                reader.accept(page(first, dict(minute(2), rows=[row])), None)
                if change:
                    with self.assertRaisesRegex(ValueError, "benchmark attribution"):
                        probe.check_delivery(after, (6, 10), reader)
                else:
                    probe.check_delivery(after, (6, 10), reader)

    def test_rotating_serial_order(self):
        self.assertEqual(list(probe.schedule()), [
            "original", "snapshot", "patched", "snapshot", "patched", "original",
            "patched", "original", "snapshot"])

    def test_thresholds(self):
        def sample(mode, throughput, rss):
            return {"mode": mode, "MiBps": throughput, "peakKiB": rss, "correct": True}

        runs = [sample("original", 100, 1024), sample("snapshot", 80, 2048),
                sample("patched", 95, 1024 + 32 * 1024)] * 3
        self.assertTrue(probe.thresholds(runs)["withinLimits"])
        self.assertFalse(probe.thresholds(runs[:-1])["withinLimits"])
        self.assertFalse(probe.thresholds([])["withinLimits"])
        for key, value in [("MiBps", 94), ("peakKiB", 1024 + 32 * 1024 + 1)]:
            with self.subTest(key=key):
                bad = [dict(r, **{key: value}) if r["mode"] == "patched" else r for r in runs]
                self.assertFalse(probe.thresholds(bad)["withinLimits"])
        for index in range(3):
            bad = copy.deepcopy(runs)
            del bad[index]["correct"]
            self.assertFalse(probe.thresholds(bad)["withinLimits"])
        runs[-1] = sample("patched", 80, 1024)
        self.assertTrue(probe.thresholds(runs)["withinLimits"])  # median, not minimum
        runs[-1]["peakKiB"] += 32 * 1024 + 1
        self.assertFalse(probe.thresholds(runs)["withinLimits"])  # max, not median


class LoopbackTest(unittest.TestCase):
    def test_wait_for_tcp_forwarding_after_controller(self):
        with probe.listener(socket.SOCK_STREAM) as server, patch.object(probe.time, "sleep"), \
                socket.create_connection(server.getsockname()) as client, \
                patch.object(socket, "create_connection") as connect:
            connect.side_effect = [ConnectionRefusedError(), client]
            probe.wait_for_tunnel(server.getsockname(), server)
            self.assertEqual(connect.call_count, 2)
            connect.side_effect = ConnectionRefusedError()
            with self.assertRaisesRegex(ValueError, "tunnel startup timeout"):
                probe.wait_for_tunnel(server.getsockname(), server)

    def test_startup_retries_closed_client_without_target(self):
        with probe.listener(socket.SOCK_STREAM) as tunnel, probe.listener(socket.SOCK_STREAM) as server:
            server.settimeout(0.2)
            dial = socket.create_connection
            calls = []

            def connect(address, timeout):
                calls.append(address)
                if len(calls) == 1:
                    client = dial(address, timeout)
                    tunnel.accept()[0].close()  # Listener is live but not yet forwarding.
                    return client
                return dial(server.getsockname(), timeout)

            with patch.object(socket, "create_connection", connect):
                probe.wait_for_tunnel(tunnel.getsockname(), server)
                self.assertEqual(len(calls), 2)

    def test_startup_aborts_on_closed_client_with_pending_target(self):
        with probe.listener(socket.SOCK_STREAM) as tunnel, probe.listener(socket.SOCK_STREAM) as server, \
                socket.create_connection(tunnel.getsockname()) as client, \
                socket.create_connection(server.getsockname()):
            tunnel.accept()[0].close()
            client.settimeout(1)
            self.assertEqual(client.recv(1, socket.MSG_PEEK), b"")
            with patch.object(socket, "create_connection", return_value=client) as connect:
                with self.assertRaises(ValueError):
                    probe.wait_for_tunnel(tunnel.getsockname(), server)
                connect.assert_called_once()

    def test_target_accept_timeout_does_not_retry_with_another_client(self):
        with probe.listener(socket.SOCK_STREAM) as tunnel, probe.listener(socket.SOCK_STREAM) as server, \
                patch.object(socket, "create_connection", wraps=socket.create_connection) as connect:
            server.settimeout(0.05)
            with self.assertRaises(TimeoutError):
                probe.wait_for_tunnel(tunnel.getsockname(), server)
            connect.assert_called_once()

    def test_failed_startup_reaps_child_and_removes_config(self):
        with patch.object(probe.subprocess, "Popen") as popen:
            child = popen.return_value.__enter__.return_value
            child.poll.return_value = 1
            child.wait.side_effect = [probe.subprocess.TimeoutExpired("stub", 5), 0]
            with self.assertRaisesRegex(ValueError, "startup"):
                probe.verify(Path(__file__))
            child.terminate.assert_called_once()
            child.kill.assert_called_once()
            self.assertEqual(child.wait.call_count, 2)
            self.assertFalse(Path(popen.call_args.kwargs["cwd"]).exists())

    def traffic_minutes(self):
        first: dict = dict(minute(1), upload=103, download=125, rows=[
            traffic_row(11, 13, 4, 4, "a"), traffic_row(7, 17, 4, 8, "a"),
            traffic_row(19, 23, 8, 8, "b"), traffic_row(29, 31, 8, 8, "b", "ProbeUDP"),
            traffic_row(37, 41, 12, 12, "a")])
        second: dict = dict(minute(2), upload=43, download=47, rows=[traffic_row(43, 47, 4, 12, "a")])
        return first, second

    def run_traffic(self, at_60, at_120, calls):
        responses = iter([{"uploadTotal": 10, "downloadTotal": 20}, page(), None, None,
                          at_60, at_120, {"uploadTotal": 156, "downloadTotal": 192}])

        def controller(path, payload=None):
            calls.append((path, payload))
            return next(responses)

        # Stand in for both forwards with direct loopback sockets; no Mihomo here.
        with probe.listener(socket.SOCK_STREAM) as tcp, probe.listener(socket.SOCK_DGRAM) as udp, \
                patch.object(probe.time, "time", side_effect=[1798329610] * 4 + [1798329670] * 2), \
                patch.object(probe.time, "sleep"):
            return probe.exercise(controller, tcp, udp, tcp.getsockname(), udp.getsockname(), "A", "B")

    def test_delayed_first_minute_fails_at_second_poll(self):
        first, second = self.traffic_minutes()
        calls = []
        with self.assertRaisesRegex(ValueError, "first active minute"):
            self.run_traffic(page(), page(first, second), calls)
        self.assertEqual(sum(path.startswith("/traffic") for path, _ in calls), 2)

    def test_wrong_direction_fails_at_second_poll(self):
        first, second = self.traffic_minutes()
        for entry in [first, *first["rows"]]:
            entry["upload"], entry["download"] = entry["download"], entry["upload"]
        calls = []
        with self.assertRaisesRegex(ValueError, "first active minute"):
            self.run_traffic(page(first), page(second), calls)
        self.assertEqual(sum(path.startswith("/traffic") for path, _ in calls), 2)

    def test_unexpected_group_type_fails_attribution(self):
        first, second = self.traffic_minutes()
        first["rows"][3]["labels"]["groupTypes"] = ["Fallback"]
        with self.assertRaisesRegex(ValueError, "ProbeUDP attribution"):
            probe.check_rows(first, second)

    def test_traffic_and_attribution(self):
        first, second = self.traffic_minutes()
        calls = []
        result = self.run_traffic(page(first), page(second), calls)
        self.assertEqual(result["minuteRequests"], 3)
        self.assertEqual(result["gaps"], [])
        self.assertEqual(result["upload"], 146)
        self.assertEqual(result["download"], 172)
        self.assertEqual([p for path, p in calls if path == "/configs"], ["B", "A"])
        self.assertEqual([path for path, _ in calls if path.startswith("/traffic")],
                         ["/traffic/minutes", "/traffic/minutes?process=one&after=0",
                          "/traffic/minutes?process=one&after=1"])
        second["rows"][0]["labels"]["origin"] = 12
        with self.assertRaises(ValueError):
            probe.check_rows(first, second)

    def test_controller_rejects_bad_responses(self):
        seen = []

        class Stub(BaseHTTPRequestHandler):
            def log_message(self, format, *args):
                pass

            def do_GET(self):
                seen.append(self.headers.get("Authorization") == "Bearer stub")
                self.send_response(503 if self.path == "/busy" else 200)
                if self.path == "/short":
                    self.send_header("Content-Length", "10")
                self.end_headers()
                if self.path == "/short":
                    self.wfile.write(b"{}")
                elif self.path == "/data":
                    self.wfile.write(json.dumps(page()).encode())
                elif self.path == "/truncated":
                    self.wfile.write(b'{"process":')

        with HTTPServer(("127.0.0.1", 0), Stub) as server:
            thread = threading.Thread(target=server.serve_forever, args=(0.01,))
            thread.start()
            try:
                controller = probe.Controller(server.server_port, "stub")
                self.assertEqual(controller("/data"), page())
                self.assertEqual(controller.body_bytes, len(json.dumps(page()).encode()))
                with patch.object(probe, "MAX_BODY", 10), self.assertRaises(ValueError):
                    controller("/data")
                for path in ("/truncated", "/busy", "/short"):
                    with self.assertRaises(ValueError):
                        controller(path)
            finally:
                server.shutdown()
                thread.join()
        self.assertEqual(seen, [True] * 5)
