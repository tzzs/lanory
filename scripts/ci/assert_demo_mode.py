#!/usr/bin/env python3
"""Exercise the self-contained binary, including cold start and two restarts."""

import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request


def request(url, **kwargs):
    with urllib.request.urlopen(urllib.request.Request(url, **kwargs), timeout=5) as response:
        return response.read()


def snapshot(base, version):
    def get(path):
        return json.loads(request(base + "/api/v1/" + path))

    health = get("health")
    assert health["status"] == "ok" and health["demo_mode"] is True, health
    assert health["version"] == version, health
    overview = get("overview")
    assert overview["demo_mode"] is True and overview["discovery_enabled"] is False
    monitoring = get("monitoring/status")
    assert monitoring["probes"] and monitoring["interfaces"] == overview["interfaces"]
    ports = {row["interface"]["name"]: row["interface"]["speed_mbps"] for row in monitoring["interfaces"]}
    assert len(ports) == 5 and ports["eth1"] == 1000 and ports["eth2"] == 2500, ports
    devices = get("devices")["devices"]
    assert len(devices) == overview["counts"]["total"] > 0
    assert all("demo" in device["discovery_sources"] for device in devices)
    topology = get("topology")
    edges = topology["edges"]
    assert topology["nodes"] and edges
    assert all(edge["discovery_source"] == "demo" for edge in edges)
    export = get("topology/export")
    assert export["demo"] and len(export["edges"]) == len(edges)
    assert len(export["nodes"]) == len(topology["nodes"])
    assert not get("topology/agents")
    preview = request(base + "/api/v1/topology/import", data=json.dumps(export).encode(),
                      headers={"X-Requested-With": "XMLHttpRequest", "Content-Type": "application/json"})
    assert json.loads(preview) == export
    traffic = get("monitoring/traffic?interface=eth1&range=24h")
    assert traffic["demo_mode"] and not traffic["enabled"] and not traffic["points"]
    events = get("events")["events"]
    assert events and all(event["evidence"] == "demo dataset" for event in events)
    return [sorted(row["id"] for row in rows) for rows in (devices, edges, events)]


def verify_frontend(base):
    dist = Path("web/dist")
    index = (dist / "index.html").read_bytes()
    assert b'<script type="module"' in index and b'/assets/' in index
    for route in ("/", "/devices", "/embed/topology"):
        assert request(base + route) == index, route
    for asset in (dist / "assets").iterdir():
        assert request(base + "/assets/" + asset.name) == asset.read_bytes(), asset


def main(binary, version):
    with tempfile.TemporaryDirectory() as tmp:
        db = str(Path(tmp) / "lanory.db")
        env = {k: v for k, v in os.environ.items() if not k.startswith("LANORY_")}
        env.update(LANORY_SERVER_HOST="127.0.0.1", LANORY_AUTH_ENABLED="false")
        for run, flags in enumerate((["--demo"], ["--demo"], [])):
            with socket.socket() as sock:
                sock.bind(("127.0.0.1", 0))
                port = sock.getsockname()[1]
            base = f"http://127.0.0.1:{port}"
            args = [str(Path(binary).resolve()), "--db", db, "--port", str(port), *flags]
            with subprocess.Popen(args, env=env, cwd=tmp) as process:
                try:
                    for _ in range(150):
                        if process.poll() is not None:
                            raise RuntimeError("service exited during startup")
                        try:
                            request(base + "/api/v1/health")
                            break
                        except urllib.error.URLError:
                            time.sleep(0.1)
                    else:
                        raise RuntimeError("timeout waiting for service")
                    rows = snapshot(base, version)
                    if run == 0:
                        verify_frontend(base)
                        initial = rows
                        request(base + "/api/v1/settings", method="PATCH",
                                data=b'{"discovery.interval":"17m"}',
                                headers={"Content-Type": "application/json", "X-Requested-With": "XMLHttpRequest"})
                    else:
                        assert rows == initial, "sample IDs or counts changed after restart"
                        status = json.loads(request(base + "/api/v1/discovery/status"))
                        assert status["interval"] == "17m", status
                    print(f"Start {run + 1}: demo devices, edges, events = {list(map(len, rows))}")
                finally:
                    process.terminate()
                    try:
                        process.wait(timeout=20)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        raise
                assert process.returncode == 0, process.returncode


if __name__ == "__main__":
    if not __debug__:
        sys.exit("run checks without Python optimization")
    main(*sys.argv[1:])
