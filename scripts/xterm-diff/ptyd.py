#!/usr/bin/env python3
"""Session spawner + relay registry.

One `xterm` per session on Xvfb; each xterm's child (bridge.py) connects back
here on the internal registry port and relays its pty stdio. The driver talks
to ptyd over the single published management port and all session traffic is
multiplexed through it.

Management protocol (JSON lines):
  {"cmd": "ping"}
      -> {"pong": true, "xterm_version": "..."}
  {"cmd": "new", "cols": 80, "rows": 24, "resources": ["XTerm*...: ..."]}
      -> {"sid": 1}
      Spawns xterm+bridge and waits for the bridge to register.
  {"cmd": "send", "sid": 1, "b64": "...", "expect": 7,
   "quiet_ms": 200, "max_ms": 3000}
      -> {"b64": "...", "replies": 7, "elapsed_ms": 12}
      Write raw bytes to the session's pty, then read xterm's replies until
      `expect` complete reply sequences (CSI..final / DCS..ST / OSC..BEL)
      have been counted, or timeouts hit. `expect: 0` = quiet-drain mode.
  {"cmd": "kill", "sid": 1}
  {"cmd": "list"}
"""

import base64
import json
import os
import select
import signal
import socket
import subprocess
import sys
import threading
import time

MGMT_PORT = int(os.environ.get("PTYD_PORT", "7777"))
REGISTRY_PORT = int(os.environ.get("PTYD_REGISTRY_PORT", "7778"))
DISPLAY = os.environ.get("DISPLAY", ":99")

# Per-session xterm stderr logs go here, never the pty (they would
# render on the screen under test). The directory is the container's
# private, user-owned log directory, created by the Dockerfile.
ERR_DIR = "/var/lib/ptyd"

_lock = threading.Lock()
_sessions = {}  # sid(str) -> {"proc":, "sock":, "buf":, "rstate":, "rseen":}
_next_sid = [1]

_XTERM_VERSION = None


def xterm_version():
    global _XTERM_VERSION
    if _XTERM_VERSION is None:
        try:
            out = subprocess.run(["xterm", "-version"], capture_output=True,
                                 text=True, timeout=10)
            _XTERM_VERSION = out.stdout.strip() or out.stderr.strip()
        except Exception as e:  # pragma: no cover - diagnostics only
            _XTERM_VERSION = "unknown: %s" % e
    return _XTERM_VERSION


def _scan(chunk, state, replies):
    """Count complete reply sequences. Everything on a session socket comes
    from xterm itself, so every CSI..final / DCS..ST / OSC..BEL|ST counts.
    Handles 7-bit and 8-bit C1 introducers."""
    for b in chunk:
        if state == "ground":
            if b == 0x1B:
                state = "esc"
            elif b == 0x9B:
                state = "csi"
            elif b == 0x90:
                state = "dcs"
        elif state == "esc":
            if b == 0x5B:
                state = "csi"
            elif b == 0x50:
                state = "dcs"
            elif b == 0x5D:
                state = "osc"
            else:
                state = "ground"
        elif state == "csi":
            if 0x40 <= b <= 0x7E:
                replies += 1
                state = "ground"
            elif b == 0x1B:
                state = "esc"
            elif b == 0x9B:
                state = "csi"
            elif b == 0x90:
                state = "dcs"
        elif state == "dcs":
            if b == 0x1B:
                state = "dcs_esc"
            elif b == 0x9C:
                replies += 1
                state = "ground"
        elif state == "dcs_esc":
            if b == 0x5C:
                replies += 1
                state = "ground"
            elif b == 0x1B:
                state = "dcs_esc"
            else:
                state = "dcs"
        elif state == "osc":
            if b == 0x07:
                replies += 1
                state = "ground"
            elif b == 0x1B:
                state = "osc_esc"
        elif state == "osc_esc":
            if b == 0x5C:
                replies += 1
                state = "ground"
            else:
                state = "osc"
    return replies, state


def registry_server():
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("127.0.0.1", REGISTRY_PORT))
    srv.listen(64)
    while True:
        conn, _ = srv.accept()
        f = conn.makefile("rb")
        try:
            line = f.readline(64)
            if line.startswith(b"REG "):
                sid = line[4:].strip().decode()
                with _lock:
                    s = _sessions.get(sid)
                    if s is not None and s.get("sock") is None:
                        s["sock"] = conn
                        s["buf"] = bytearray()
                        s["rstate"] = "ground"
                        s["rseen"] = 0
                    else:
                        conn.close()
                f.close()
            else:
                conn.close()
                f.close()
        except OSError:
            pass


def spawn(cols, rows, resources):
    env = dict(os.environ)
    env["TERM"] = "xterm-256color"
    env["LANG"] = "C.UTF-8"
    env["LC_ALL"] = "C.UTF-8"
    cmd = [
        "xterm",
        "-display", DISPLAY,
        "-geometry", "%dx%d+0+0" % (cols, rows),
        "+sb",
        "-u8",
        "-xrm", "XTerm*decTerminalID: 520",
    ]
    for r in resources or []:
        cmd += ["-xrm", r]
    cmd += ["-e", "python3", "/opt/bridge.py",
            str(REGISTRY_PORT), "SID_PLACEHOLDER"]
    with _lock:
        sid = _next_sid[0]
        _next_sid[0] += 1
        sid = str(sid)
        _sessions[sid] = {"proc": None, "sock": None,
                          "io": threading.Lock()}
    args = cmd[:]
    args[args.index("SID_PLACEHOLDER")] = sid
    err = open(os.path.join(ERR_DIR, "xterm-%s.err" % sid), "wb")
    try:
        proc = subprocess.Popen(
            args, stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL, stderr=err,
            env=env, close_fds=True, start_new_session=True)
    except Exception:
        # The reserved entry must not outlive a failed spawn.
        err.close()
        with _lock:
            _sessions.pop(sid, None)
        raise
    with _lock:
        _sessions[sid]["proc"] = proc
        _sessions[sid]["err"] = err
    # Wait for the bridge to register (xterm startup + connect-back).
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        with _lock:
            if _sessions[sid].get("sock") is not None:
                return sid
        if proc.poll() is not None:
            break
        time.sleep(0.02)
    # Failed spawn: the caller gets no sid and cannot kill the session,
    # so the process and every resource are cleaned up here.
    with _lock:
        s = _sessions.pop(sid, None)
    if s is not None:
        _terminate_session(s)
    raise RuntimeError("bridge did not register (xterm exited?)")


def _terminate_session(s):
    """Stop the session's xterm and close its resources. The caller has
    already removed the session from _sessions."""
    sock = s.get("sock")
    if sock is not None:
        try:
            sock.close()
        except OSError:
            pass
    proc = s.get("proc")
    if proc is not None and proc.poll() is None:
        try:
            os.killpg(os.getpgid(proc.pid), signal.SIGTERM)
        except OSError:
            pass
        try:
            proc.wait(timeout=1)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
            except OSError:
                pass
    err = s.get("err")
    if err is not None:
        try:
            err.close()
        except OSError:
            pass


def session_send(sid, data, expect, quiet_ms, max_ms):
    with _lock:
        s = _sessions.get(sid)
    if s is None or s.get("sock") is None:
        raise RuntimeError("no such session")
    sock = s["sock"]
    # One send at a time per session. Two management connections could
    # otherwise drain the same reply stream into different callers, and
    # a reply read by one would count toward the other's expect. The
    # deadline starts after the lock is acquired, so a queued send still
    # gets its full time budget.
    with s["io"]:
        sock.setblocking(False)
        try:
            sock.sendall(data)
        except OSError as e:
            raise RuntimeError("send failed: %s" % e)
        # `expect` counts replies NEW to this send: the scanner count is
        # cumulative over the session's life, so compare against the
        # count at send start.
        base = s["rseen"]
        deadline = time.monotonic() + max_ms / 1000.0
        quiet = quiet_ms / 1000.0
        last_data = time.monotonic()
        out = bytearray()

        def pump(timeout):
            r, _, _ = select.select([sock], [], [], timeout)
            if not r:
                return True
            try:
                chunk = sock.recv(65536)
            except (BlockingIOError, InterruptedError):
                return True
            except OSError:
                return False
            if not chunk:
                return False
            out.extend(chunk)
            s["rseen"], s["rstate"] = _scan(chunk, s["rstate"], s["rseen"])
            return True

        while True:
            now = time.monotonic()
            have = s["rseen"] - base
            if expect > 0 and have >= expect:
                # All expected replies are in. Drain until 60ms of silence
                # so nothing is left in the socket to pollute the next
                # send.
                sweep_deadline = time.monotonic() + 0.5
                last = time.monotonic()
                while time.monotonic() < sweep_deadline:
                    before = len(out)
                    if not pump(0.06):
                        break
                    if len(out) > before:
                        last = time.monotonic()
                    elif time.monotonic() - last >= 0.06:
                        break
                break
            if now >= deadline:
                break
            if expect <= 0 and now - last_data >= quiet:
                break
            timeout = 0.05 if expect > 0 else min(quiet, 0.1)
            before = len(out)
            if not pump(timeout):
                break
            if len(out) > before:
                last_data = time.monotonic()
        return bytes(out), s["rseen"] - base


def kill_session(sid):
    with _lock:
        s = _sessions.pop(sid, None)
    if s is None:
        return
    _terminate_session(s)


def reap():
    while True:
        time.sleep(2)
        with _lock:
            dead = [sid for sid, s in _sessions.items()
                    if s.get("proc") is not None and s["proc"].poll() is not None
                    and s.get("sock") is not None]
        # Sessions whose xterm died stay until the client kills them or the
        # socket errors; the client sees the failure on its next send.


def handle_conn(conn):
    f = conn.makefile("rwb", buffering=0)
    try:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                req = json.loads(line.decode("utf-8"))
            except ValueError as e:
                f.write((json.dumps({"error": "bad json: %s" % e}) + "\n")
                        .encode())
                continue
            cmd = req.get("cmd")
            if cmd == "ping":
                f.write((json.dumps({"pong": True,
                                     "xterm_version": xterm_version()}) +
                         "\n").encode())
            elif cmd == "new":
                try:
                    sid = spawn(int(req.get("cols", 80)),
                                int(req.get("rows", 24)),
                                req.get("resources"))
                except Exception as e:
                    f.write((json.dumps({"error": "spawn: %s" % e}) + "\n")
                            .encode())
                    continue
                f.write((json.dumps({"sid": int(sid)}) + "\n").encode())
            elif cmd == "send":
                sid = str(req.get("sid"))
                data = base64.b64decode(req.get("b64", ""))
                expect = int(req.get("expect", 0))
                quiet_ms = int(req.get("quiet_ms", 200))
                max_ms = int(req.get("max_ms", 3000))
                t0 = time.monotonic()
                try:
                    out, replies = session_send(sid, data, expect,
                                                quiet_ms, max_ms)
                except Exception as e:
                    f.write((json.dumps({"error": "send: %s" % e}) + "\n")
                            .encode())
                    continue
                f.write((json.dumps({
                    "b64": base64.b64encode(out).decode(),
                    "replies": replies,
                    "elapsed_ms": int((time.monotonic() - t0) * 1000),
                }) + "\n").encode())
            elif cmd == "list":
                with _lock:
                    out = [{"sid": int(sid),
                            "alive": (s.get("proc") is None or
                                      s["proc"].poll() is None)}
                           for sid, s in _sessions.items()]
                f.write((json.dumps({"sessions": out}) + "\n").encode())
            elif cmd == "kill":
                kill_session(str(req.get("sid")))
                f.write((json.dumps({"ok": True}) + "\n").encode())
            else:
                f.write((json.dumps({"error": "unknown cmd"}) + "\n").encode())
    except (ConnectionResetError, BrokenPipeError):
        pass
    finally:
        try:
            conn.close()
        except OSError:
            pass


def main():
    os.makedirs(ERR_DIR, exist_ok=True)
    print("ptyd: xterm version: %s" % xterm_version(), flush=True)
    threading.Thread(target=registry_server, daemon=True).start()
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("0.0.0.0", MGMT_PORT))
    srv.listen(16)
    print("ptyd: management on %d, registry on %d" %
          (MGMT_PORT, REGISTRY_PORT), flush=True)
    threading.Thread(target=reap, daemon=True).start()
    while True:
        conn, _ = srv.accept()
        threading.Thread(target=handle_conn, args=(conn,), daemon=True).start()


if __name__ == "__main__":
    main()
