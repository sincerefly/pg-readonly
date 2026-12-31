"""Measure CLI latency and TCP connection count through a delayed TLS pass-through proxy.

Usage: PG_READONLY_TEST_DSN=<temporary database> python3 tests/latency.py OLD NEW
Each direction adds 50 ms per forwarded chunk. This is a reproducible local
approximation of 100 ms RTT, not a packet-level network emulator.
"""
import os
import socket
import socketserver
import statistics
import subprocess
import sys
import threading
import time
from urllib.parse import urlsplit, urlunsplit

dsn = urlsplit(os.environ["PG_READONLY_TEST_DSN"])


class Proxy(socketserver.ThreadingTCPServer):
    daemon_threads = True
    count = 0
    lock = threading.Lock()

    def process_request(self, request, address):
        with self.lock:
            self.count += 1
        super().process_request(request, address)


def forward(source, target):
    try:
        while data := source.recv(65536):
            time.sleep(0.05)
            target.sendall(data)
    except OSError:
        pass
    finally:
        try:
            target.shutdown(socket.SHUT_WR)
        except OSError:
            pass


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        with socket.create_connection((dsn.hostname, dsn.port or 5432)) as upstream:
            worker = threading.Thread(target=forward, args=(self.request, upstream), daemon=True)
            worker.start()
            forward(upstream, self.request)
            worker.join(timeout=2)


with Proxy(("127.0.0.1", 0), Handler) as proxy:
    worker = threading.Thread(target=proxy.serve_forever, daemon=True)
    worker.start()
    authority = dsn.netloc.rsplit("@", 1)[0] + "@" + dsn.hostname + ":" + str(proxy.server_address[1])
    env = dict(os.environ, PG_READONLY_DSN=urlunsplit(dsn._replace(netloc=authority)))
    for binary in sys.argv[1:]:
        for sql, status in [("SELECT 1", 0), ("SELECT 1/0", 1)]:
            timings, connections = [], []
            for _ in range(3):
                with proxy.lock:
                    start_count = proxy.count
                start = time.monotonic()
                result = subprocess.run([binary, "query"], input=sql.encode(), env=env, capture_output=True, timeout=35)
                assert result.returncode == status, (binary, sql, result.returncode)
                timings.append(round((time.monotonic() - start) * 1000))
                with proxy.lock:
                    connections.append(proxy.count - start_count)
            print(f"{binary} {sql}: median={statistics.median(timings):.0f}ms samples={timings} tcp={connections}", flush=True)
    proxy.shutdown()
