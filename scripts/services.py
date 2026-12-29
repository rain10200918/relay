"""Local process manager. Only controls children it started, over a private Unix socket."""
from pathlib import Path
from http.client import HTTPConnection
import fcntl
import json
import os
import signal
import socket
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parent.parent
RUN = ROOT / ".run"
SOCKET = str(RUN / "manager.sock")
PORTS = {"mock": 8811, "transfer": 8813, "admin": 8812, "api": 8810, "worker": 8814}


def healthy(role, port=None):
    c = HTTPConnection("127.0.0.1", port or PORTS[role], timeout=1)
    try:
        c.request("GET", "/healthz")
        r = c.getresponse()
        body = json.loads(r.read(2048))
        return (r.status == 200 and body.get("status") == "ok" and
                body.get("service") == role and body.get("mode") == "mock")
    except (OSError, ValueError, EOFError):
        return False
    finally:
        c.close()


class Manager:
    def __init__(self, root=ROOT, ports=PORTS, origin="http://127.0.0.1:8810/"):
        self.root = root
        self.run_dir = root / ".run"
        self.socket = str(self.run_dir / "manager.sock")
        self.ports = ports
        self.origin = origin
        self.children = {}
        self.stopping = False

    def role(self, name):
        return name

    def environment(self, name):
        return None

    def alive(self, name):
        return name in self.children and self.children[name].poll() is None

    def status(self):
        return {name: {"pid": self.children[name].pid if self.alive(name) else None,
                       "ready": self.alive(name) and healthy(self.role(name), port), "port": port}
                for name, port in self.ports.items()}

    def process_log(self, name):
        return (self.run_dir / (name + ".log")).open("ab")

    def start(self, name):
        if self.alive(name):
            return
        executable = "starcreate" if self.role(name) == "mock" else self.role(name)
        with self.process_log(name) as log:
            proc = subprocess.Popen([str(self.run_dir / "bin" / executable)], cwd=self.root, env=self.environment(name),
                                    stdin=subprocess.DEVNULL, stdout=log, stderr=log,
                                    start_new_session=True)
        self.children[name] = proc
        limit = time.monotonic() + 26
        while self.alive(name) and time.monotonic() < limit:
            if healthy(self.role(name), self.ports[name]) and self.alive(name):
                print(f"{name} ready on 127.0.0.1:{self.ports[name]} pid={proc.pid}", flush=True)
                return
            time.sleep(.10)
        self.stop(name)
        raise RuntimeError(f"{name} startup failed, see .run/{name}.log")

    def stop(self, name):
        if self.alive(name):
            proc = self.children[name]
            proc.terminate()
            proc.wait(timeout=25)

    def shutdown(self):
        self.stopping = True
        for name in reversed(self.ports):
            self.stop(name)

    def handle(self, parts):
        if parts == ["shutdown"]:
            self.shutdown()
        elif parts != ["status"]:
            if len(parts) != 2 or parts[0] not in ("start", "stop", "restart") or parts[1] not in self.ports:
                raise ValueError("use status, shutdown, or start|stop|restart api|admin|worker|transfer|mock")
            action, name = parts
            if action in ("stop", "restart"):
                self.stop(name)
            if action in ("start", "restart"):
                self.start(name)
        return self.status()

    def run(self):
        def quit_handler(*_):
            self.stopping = True
        signal.signal(signal.SIGTERM, quit_handler)
        signal.signal(signal.SIGINT, quit_handler)
        with (self.run_dir / "manager.lock").open("a") as lock, socket.socket(socket.AF_UNIX) as server:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            if Path(self.socket).is_socket():
                Path(self.socket).unlink()
            server.bind(self.socket)
            os.chmod(self.socket, 0o600)
            server.listen(5)
            server.settimeout(.5)
            try:
                for name in self.ports:
                    if self.stopping:
                        return
                    self.start(name)
                print(f"Relay ready {self.origin}", flush=True)
                while not self.stopping:
                    try:
                        conn, _ = server.accept()
                    except TimeoutError:
                        continue
                    with conn:
                        conn.settimeout(3)
                        try:
                            command = conn.recv(128).decode().split()
                            message = self.handle(command)
                        except Exception as e:
                            message = {"error": str(e)}
                        try:
                            conn.sendall(json.dumps(message).encode())
                        except OSError:
                            pass
            finally:
                self.shutdown()
                Path(self.socket).unlink(missing_ok=True)


def command(*args, endpoint=SOCKET):
    with socket.socket(socket.AF_UNIX) as conn:
        conn.settimeout(135)
        conn.connect(endpoint)
        conn.sendall(" ".join(args).encode())
        result = json.load(conn.makefile("rb"))
    if "error" in result:
        raise RuntimeError(result["error"])
    return result


if __name__ == "__main__":
    if sys.argv[1:] == ["run"]:
        Manager().run()
    else:
        print(json.dumps(command(*(sys.argv[1:] or ["status"])), indent=2))
