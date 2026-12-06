#!/usr/bin/env python3
import http.client
import http.server
import json
import re
import socket
import subprocess
import sys
import threading
import time

DECO_HOST = "192.168.68.1"
DECO_UPNP_PORT = 1900
LISTEN_HOST = "0.0.0.0"
UPNP_PROXY_PORT = 19001
SPEEDTEST_PORT = 19003
SPEEDTEST_BIN = "/usr/local/bin/speedtest"

# Raw TCP forwards: (local_listen_port, deco_target_port, label)
FORWARDS = [
    (19002, 80, "WebAPI"),
]

_speedtest_lock = threading.Lock()
_upnp_lock = threading.Lock()
_upnp_prefix = ""


def log(msg):
    print(f"[{time.strftime('%Y-%m-%d %H:%M:%S')}] {msg}", flush=True)


def discover_upnp_prefix(force=False):
    """Discover Deco MiniUPnPd's current random URL prefix (e.g. '/ywish') via SSDP."""
    global _upnp_prefix
    with _upnp_lock:
        if _upnp_prefix and not force:
            return _upnp_prefix
        msg = (
            "M-SEARCH * HTTP/1.1\r\n"
            "HOST: 239.255.255.250:1900\r\n"
            'MAN: "ssdp:discover"\r\n'
            "MX: 2\r\n"
            "ST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n"
            "\r\n"
        )
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.settimeout(2.0)
        try:
            s.sendto(msg.encode(), (DECO_HOST, DECO_UPNP_PORT))
            data, _ = s.recvfrom(4096)
            m = re.search(r"LOCATION:\s*http://[^/]+(/[^\r\n]+)", data.decode(errors="ignore"), re.I)
            if m:
                loc_path = m.group(1).strip()
                # e.g. /ywish/rootDesc.xml -> /ywish
                prefix = loc_path.rsplit("/", 1)[0]
                if prefix != _upnp_prefix:
                    log(f"[UPnP] Auto-discovered Deco UPnP prefix: {prefix} (from {loc_path})")
                _upnp_prefix = prefix
        except Exception as e:
            log(f"[UPnP] SSDP discovery error: {e}")
        finally:
            s.close()
        return _upnp_prefix


def rewrite_upnp_path(req_path, prefix):
    """Map any stale '/<old>/...' path onto Deco's live UPnP prefix."""
    if not prefix:
        return req_path
    if req_path.startswith(prefix + "/"):
        return req_path
    # Replace first path segment (e.g. /nkizz/rootDesc.xml -> /ywish/rootDesc.xml)
    parts = req_path.lstrip("/").split("/", 1)
    if len(parts) == 2:
        return f"{prefix}/{parts[1]}"
    return f"{prefix}/{parts[0]}"


class UPnPProxyHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, format, *args):
        pass

    def _proxy(self):
        length = int(self.headers.get("Content-Length", "0") or "0")
        body = self.rfile.read(length) if length > 0 else b""

        prefix = discover_upnp_prefix(force=False)
        target_path = rewrite_upnp_path(self.path, prefix)

        status, resp_headers, resp_body = self._forward_once(target_path, body)
        if status == 404:
            # Deco may have rotated its MiniUPnPd random prefix; re-discover and retry once.
            new_prefix = discover_upnp_prefix(force=True)
            retry_path = rewrite_upnp_path(self.path, new_prefix)
            if retry_path != target_path:
                status, resp_headers, resp_body = self._forward_once(retry_path, body)

        self.send_response(status)
        for k, v in resp_headers:
            kl = k.lower()
            if kl in ("transfer-encoding", "connection", "content-length"):
                continue
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(resp_body)))
        self.send_header("Connection", "close")
        self.end_headers()
        if resp_body:
            self.wfile.write(resp_body)

    def _forward_once(self, target_path, body):
        conn = http.client.HTTPConnection(DECO_HOST, DECO_UPNP_PORT, timeout=5.0)
        try:
            fwd_headers = {"Host": f"{DECO_HOST}:{DECO_UPNP_PORT}", "Connection": "close"}
            for k, v in self.headers.items():
                kl = k.lower()
                if kl in ("host", "connection", "content-length", "transfer-encoding"):
                    continue
                fwd_headers[k] = v
            if body:
                fwd_headers["Content-Length"] = str(len(body))
            conn.request(self.command, target_path, body=body if body else None, headers=fwd_headers)
            resp = conn.getresponse()
            data = resp.read()
            return resp.status, resp.getheaders(), data
        except Exception as e:
            log(f"[UPnP] Forward {self.command} {target_path} failed: {e}")
            return 502, [("Content-Type", "text/plain")], f"UPnP forward error: {e}\n".encode()
        finally:
            conn.close()

    def do_GET(self):
        self._proxy()

    def do_POST(self):
        self._proxy()


def run_upnp_proxy():
    class ReusableTCPServer(http.server.ThreadingHTTPServer):
        allow_reuse_address = True

    discover_upnp_prefix(force=True)
    srv = ReusableTCPServer((LISTEN_HOST, UPNP_PROXY_PORT), UPnPProxyHandler)
    log(f"[UPnP] Auto-discovering UPnP proxy listening on {LISTEN_HOST}:{UPNP_PROXY_PORT} -> {DECO_HOST}:{DECO_UPNP_PORT}")
    srv.serve_forever()


def pipe(src, dst):
    try:
        while True:
            buf = src.recv(8192)
            if not buf:
                break
            dst.sendall(buf)
    except Exception:
        pass
    finally:
        for fn in (lambda: dst.shutdown(socket.SHUT_WR), src.close, dst.close):
            try:
                fn()
            except Exception:
                pass


def handle_client(client_sock, client_addr, target_port, label):
    try:
        remote_sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        remote_sock.settimeout(5.0)
        remote_sock.connect((DECO_HOST, target_port))
        remote_sock.settimeout(None)
    except Exception as e:
        log(f"[{label}] Connect to Deco {DECO_HOST}:{target_port} failed for {client_addr}: {e}")
        try:
            client_sock.close()
        except Exception:
            pass
        return

    threading.Thread(target=pipe, args=(client_sock, remote_sock), daemon=True).start()
    threading.Thread(target=pipe, args=(remote_sock, client_sock), daemon=True).start()


def run_listener(listen_port, target_port, label):
    server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    try:
        server.bind((LISTEN_HOST, listen_port))
    except Exception as e:
        log(f"[{label}] Error binding to {LISTEN_HOST}:{listen_port}: {e}")
        sys.exit(1)

    server.listen(100)
    log(f"[{label}] Deco Forwarder listening on {LISTEN_HOST}:{listen_port} -> {DECO_HOST}:{target_port}")

    while True:
        try:
            client_sock, client_addr = server.accept()
            client_sock.settimeout(None)
            threading.Thread(
                target=handle_client,
                args=(client_sock, client_addr, target_port, label),
                daemon=True,
            ).start()
        except KeyboardInterrupt:
            break
        except Exception as e:
            log(f"[{label}] Accept error: {e}")
            time.sleep(0.1)

    server.close()


def run_host_speedtest():
    with _speedtest_lock:
        proc = subprocess.run(
            [SPEEDTEST_BIN, "--format=json", "--accept-license", "--accept-gdpr"],
            capture_output=True,
            text=True,
            timeout=90,
        )
        result_obj = None
        for line in proc.stdout.splitlines():
            line = line.strip()
            if not line:
                continue
            try:
                obj = json.loads(line)
                if obj.get("type") == "result":
                    result_obj = obj
            except Exception:
                continue

        if not result_obj:
            raise RuntimeError(
                f"speedtest CLI returned no result (rc={proc.returncode}): {proc.stdout[-300:]} {proc.stderr[-300:]}"
            )

        dl_bps = result_obj.get("download", {}).get("bandwidth", 0)
        ul_bps = result_obj.get("upload", {}).get("bandwidth", 0)
        ping = result_obj.get("ping", {})
        dl_lat = result_obj.get("download", {}).get("latency", {})
        ul_lat = result_obj.get("upload", {}).get("latency", {})
        srv = result_obj.get("server", {})

        return {
            "download_mbps": round((dl_bps * 8.0) / 1_000_000.0, 3),
            "upload_mbps": round((ul_bps * 8.0) / 1_000_000.0, 3),
            "latency_seconds": round(float(ping.get("latency", 0.0)) / 1000.0, 6),
            "ping_jitter_ms": float(ping.get("jitter", 0.0)),
            "dl_latency_ms": float(dl_lat.get("iqm", 0.0)),
            "ul_latency_ms": float(ul_lat.get("iqm", 0.0)),
            "packet_loss_percent": float(result_obj.get("packetLoss", 0.0) or 0.0),
            "isp": result_obj.get("isp", ""),
            "server_name": srv.get("name", ""),
            "server_location": srv.get("location", ""),
        }


class SpeedtestHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        log(f"[SpeedtestHTTP] {self.address_string()} - {format % args}")

    def do_GET(self):
        if self.path == "/healthz":
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"OK")
            return
        if self.path != "/speedtest":
            self.send_response(404)
            self.end_headers()
            return
        try:
            res = run_host_speedtest()
            payload = json.dumps(res).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
        except Exception as e:
            log(f"[SpeedtestHTTP] error: {e}")
            err_payload = json.dumps({"error": str(e)}).encode()
            self.send_response(500)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(err_payload)))
            self.end_headers()
            self.wfile.write(err_payload)


def run_speedtest_server():
    class ReusableTCPServer(http.server.ThreadingHTTPServer):
        allow_reuse_address = True

    srv = ReusableTCPServer((LISTEN_HOST, SPEEDTEST_PORT), SpeedtestHandler)
    log(f"[SpeedtestHTTP] Listening on {LISTEN_HOST}:{SPEEDTEST_PORT} (using {SPEEDTEST_BIN})")
    srv.serve_forever()


def main():
    threads = []

    upnp = threading.Thread(target=run_upnp_proxy, daemon=True)
    upnp.start()
    threads.append(upnp)

    for listen_port, target_port, label in FORWARDS:
        t = threading.Thread(target=run_listener, args=(listen_port, target_port, label), daemon=True)
        t.start()
        threads.append(t)

    st = threading.Thread(target=run_speedtest_server, daemon=True)
    st.start()
    threads.append(st)

    try:
        for t in threads:
            t.join()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
