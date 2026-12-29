"""Local two-replica cluster. Controls only its private child processes."""
import json
import os
import subprocess
import sys

import services

BASE = services.ROOT / ".run" / "b"
STATE = BASE / ".run"
SOCKET = str(STATE / "manager.sock")
URL = "http://127.0.0.1:8910"
PORTS = {"mock": 8911, "balancer": 8915}
for role, port in (("transfer",8913), ("admin",8912), ("api",8910), ("worker",8914)):
    for replica in (1,2):
        PORTS[role+str(replica)] = port + 10*replica


def command(*args):
    return services.command(*args, endpoint=SOCKET)


class Bench(services.Manager):
    def __init__(self):
        super().__init__(BASE, PORTS, URL+"/")

    def role(self, name):
        return name.rstrip("12")

    def environment(self, name):
        env = {k: v for k,v in os.environ.items()
               if not k.startswith(("RELAY_", "SNAP_", "S3_", "PG", "STARCREATE_", "RABBITMQ_"))}
        env.update(RELAY_API_PORT="8910", RELAY_MOCK_PORT="8911", RELAY_ADMIN_PORT="8912",
                   RELAY_TRANSFER_PORT="8913", RELAY_LISTEN_PORT=str(PORTS[name]),
                   RABBITMQ_URL="amqp://relay:relay-local-only@127.0.0.1:56832/",
                   PGAPPNAME="bench-"+name)
        return env

    def handle(self, parts):
        if len(parts)==2 and parts[0]=="crash" and parts[1] in self.ports:
            name = parts[1]
            if self.alive(name):
                self.children[name].kill()
                self.children[name].wait(timeout=5)
            return self.status()
        return super().handle(parts)


if __name__=="__main__":
    if sys.argv[1:] == ["run"]:
        cluster = Bench()
        subprocess.run([str(STATE/"bin/transfer"), "-migrate"], cwd=BASE,
                       env=cluster.environment("transfer1"), check=True)
        cluster.run()
    else:
        print(json.dumps(command(*(sys.argv[1:] or ["status"])),indent=2))
