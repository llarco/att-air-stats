#!/usr/bin/env python3
import http.server
import json
import socket
import subprocess
import sys
import threading
import time

DECO_HOST = "192.168.68.1"
LISTEN_HOST = "0.0.0.0"
SPEEDTEST_PORT = 19003
SPEEDTEST_BIN = "/usr/local/bin/speedtest"

# (local_listen_port, deco_target_port, label)
FORWARDS = [
    (19001, 1900, "UPnP"),
    (19002, 80, "WebAPI"),
]

_speedtest_lock = threading.Lock()


def log(msg):
    print(f"[{time.strftime('%Y-%m-%d %H:%M:%S')}] {msg}", flush=True)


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
