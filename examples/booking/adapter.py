"""Lets AckFork drive the booking service. Python standard library only.

The service in v1/ or v2/ is imported as it is. The one thing this file adds to
it is a meeting point: its database connection can hold every request just
before the UPDATE until all of them have arrived there.
"""

import importlib
import json
import os
import socketserver
import sqlite3
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

version = sys.argv[1]
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), version))
booking = importlib.import_module("booking")

DATABASE = os.path.join(os.environ["ACKFORK_DATA"], "booking.db")
TOKEN = os.environ["ACKFORK_TOKEN"]
BEFORE_WRITE = "before-write"


class Barrier:
    """Holds callers until enough of them have arrived. Unarmed, it holds nobody."""

    def __init__(self):
        self.changed = threading.Condition()
        self.parties = self.arrived = 0

    def arm(self, parties):
        with self.changed:
            self.parties, self.arrived = parties, 0

    def meet(self):
        with self.changed:
            if self.arrived >= self.parties:
                return
            self.arrived += 1
            self.changed.notify_all()
            # The limit only ends a run in which somebody never came. AckFork then
            # reads the count and does not use that run.
            self.changed.wait_for(lambda: self.arrived >= self.parties, timeout=5)


barrier = Barrier()


class Connection(sqlite3.Connection):
    def execute(self, sql, *args):
        if sql.startswith("UPDATE"):
            barrier.meet()
        return super().execute(sql, *args)


def connect():
    # Every statement is its own transaction, as the service expects.
    return sqlite3.connect(DATABASE, factory=Connection, isolation_level=None, timeout=10)


def describe(_):
    return {
        "protocol": "ackfork.service/v1",
        "name": "booking",
        "version": version,
        "operations": ["reserve", "read"],
        "barriers": [BEFORE_WRITE],
        "restart": True,  # the data outlives the process
    }


def reset(ask):
    db = connect()
    try:
        db.execute("DROP TABLE IF EXISTS seat")
        booking.create(db, ask["resource"])
    finally:
        db.close()
    barrier.arm(0)
    return {}


def arm(ask):
    if ask["name"] != BEFORE_WRITE:
        raise LookupError("no barrier " + ask["name"])
    barrier.arm(ask["parties"])
    return {}


def arrived(_):
    return {"arrived": barrier.arrived}


def invoke(ask):
    db = connect()
    try:
        if ask["operation"] == "reserve":
            result, owner, receipt = booking.reserve(db, ask["resource"], ask["buyer"])
            return {"result": result, "owner": owner, "receipt": receipt}
        if ask["operation"] == "read":
            result, owner = booking.read(db, ask["resource"])
            return {"result": result, "owner": owner}
        raise LookupError("no operation " + ask["operation"])
    finally:
        db.close()


ROUTES = {"/describe": describe, "/reset": reset, "/barrier": arm, "/arrived": arrived, "/invoke": invoke}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.headers.get("X-AckFork-Token") != TOKEN:
            return self.answer(403, {"error": {"code": "forbidden", "message": "wrong token"}})
        if self.path == "/shutdown":
            self.answer(200, {})
            threading.Thread(target=server.shutdown).start()
            return
        try:
            if self.path not in ROUTES:
                raise LookupError("no command " + self.path)
            self.answer(200, ROUTES[self.path](json.loads(body)))
        except LookupError as e:
            self.answer(404, {"error": {"code": "unsupported", "message": str(e)}})
        except Exception as e:
            self.answer(500, {"error": {"code": "failed", "message": type(e).__name__}})

    def answer(self, status, value):
        data = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *_):
        pass


class Server(ThreadingHTTPServer):
    daemon_threads = True

    def server_bind(self):
        socketserver.TCPServer.server_bind(self)  # skips a slow name lookup
        self.server_name, self.server_port = self.server_address


def leave_with_parent():
    os.read(0, 1)  # returns when AckFork closes the pipe, or dies
    os._exit(1)


server = Server(("127.0.0.1", 0), Handler)
threading.Thread(target=leave_with_parent, daemon=True).start()
print(json.dumps({"protocol": "ackfork.service/v1", "url": "http://127.0.0.1:%d" % server.server_port}), flush=True)
server.serve_forever(poll_interval=0.02)
os._exit(0)  # after /shutdown; the thread above is still waiting for input
