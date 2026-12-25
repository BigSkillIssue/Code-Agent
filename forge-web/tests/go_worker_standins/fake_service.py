"""What a stand-in service container runs: a small HTTP server that says who it is."""

from http.server import BaseHTTPRequestHandler
from socketserver import ThreadingTCPServer


class Listener(ThreadingTCPServer):
    """A service's port (http.server's own class would ask DNS for the address's name)."""

    allow_reuse_address = True
    daemon_threads = True


def listen(address: tuple[str, int], about: bytes) -> Listener:
    """A server that answers every GET with `about`; it already listens."""

    class Service(BaseHTTPRequestHandler):
        def do_GET(self) -> None:
            self.send_response(200)
            self.send_header("Content-Length", str(len(about)))
            self.end_headers()
            self.wfile.write(about)

        def log_message(self, *_args: object) -> None:
            pass

    return Listener(address, Service)
