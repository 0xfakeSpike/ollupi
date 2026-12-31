"""Forward exactly one fixed local endpoint. No address is selected by the client."""

import select
import socket
import socketserver
import sys
import threading


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        dst = self.server.destination
        with socket.socket(socket.AF_UNIX if isinstance(dst, str) else socket.AF_INET) as peer:
            peer.connect(dst)
            peers = {peer: self.request, self.request: peer}
            while peers:
                ready, _, _ = select.select(list(peers), [], [], 1900)
                if not ready:
                    return
                for src in ready:
                    data = src.recv(65536)
                    if data:
                        peers[src].sendall(data)
                    else:
                        peers.pop(src).shutdown(socket.SHUT_WR)


def serve(source, dest):
    cls = (
        socketserver.ThreadingUnixStreamServer if isinstance(source, str) else socketserver.ThreadingTCPServer
    )
    server = cls(source, Handler)
    server.daemon_threads = True
    server.destination = dest
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


if __name__ == "__main__":
    import signal

    server = serve(("127.0.0.1", 8787), sys.argv[1])
    signal.pause()
