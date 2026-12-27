#!/usr/bin/env python3
"""Bridge child: runs as xterm's `-e` command.

Its stdio IS xterm's internal pty slave. Bytes written to stdout are read by
xterm as terminal-bound output (the sequences under test); bytes xterm writes
(the replies) arrive on stdin.

Instead of listening for the driver itself (published ports proved unreliable
through the container forwarding chain), the bridge connects back to the
registry inside the container and relays stdin/stdout over that connection.
The registry (ptyd) then multiplexes all sessions over its single published
management port.

The pty line discipline must be raw: OPOST/ONLCR would rewrite output bytes
and ECHO would reflect xterm's own replies back at it. xterm initializes the
pty modes during startup, possibly after this process starts, so raw mode is
re-asserted periodically during the first seconds — last writer wins.

stderr is diverted to a file: xterm gives this child the pty as stderr too,
and anything written there would be shown on the screen under test.
"""

import os
import select
import signal
import socket
import sys
import termios
import threading
import time

REASSERT_SECONDS = 3.0
REASSERT_INTERVAL = 0.05
REGISTRY_HOST = "127.0.0.1"


def make_raw(fd):
    attrs = termios.tcgetattr(fd)
    iflag = attrs[0]
    oflag = attrs[1]
    lflag = attrs[3]
    iflag &= ~(termios.IGNBRK | termios.BRKINT | termios.PARMRK |
               termios.ISTRIP | termios.INLCR | termios.IGNCR |
               termios.ICRNL | termios.IXON)
    oflag &= ~termios.OPOST
    lflag &= ~(termios.ECHO | termios.ECHONL | termios.ICANON |
               termios.ISIG | termios.IEXTEN)
    attrs[0] = iflag
    attrs[1] = oflag
    attrs[3] = lflag
    attrs[6][termios.VMIN] = 1
    attrs[6][termios.VTIME] = 0
    termios.tcsetattr(fd, termios.TCSANOW, attrs)


def reassert_raw(stop_at, fd=0):
    while time.monotonic() < stop_at:
        time.sleep(REASSERT_INTERVAL)
        try:
            make_raw(fd)
        except termios.error:
            return


def main():
    # Both arguments come from ptyd, the only caller, but they are
    # command-line input all the same. int() both validates and
    # sanitizes: a non-numeric argument raises, and the value that
    # reaches the log-file path is a number, never raw argv text.
    if len(sys.argv) != 3:
        sys.exit(2)
    try:
        registry_port = int(sys.argv[1])
        sid = int(sys.argv[2])
    except ValueError:
        sys.exit(2)
    if registry_port <= 0 or sid <= 0:
        sys.exit(2)

    # Divert stderr off the pty (it would render on the screen under
    # test) into the container's private, user-owned log directory.
    try:
        err_dir = "/var/lib/ptyd"
        os.makedirs(err_dir, exist_ok=True)
        err_fd = os.open(os.path.join(err_dir, "bridge-%d.err" % sid),
                         os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        os.dup2(err_fd, 2)
        os.close(err_fd)
    except OSError:
        pass

    def on_signal(signum, frame):
        sys.exit(0)

    signal.signal(signal.SIGHUP, on_signal)
    signal.signal(signal.SIGTERM, on_signal)

    make_raw(0)
    # xterm may still be setting up its pty modes; keep re-asserting raw in
    # the background so the discipline is raw no matter who wrote it last.
    t = threading.Thread(target=reassert_raw,
                         args=(time.monotonic() + REASSERT_SECONDS,),
                         daemon=True)
    t.start()

    last = None
    sock = None
    for _ in range(100):
        try:
            sock = socket.create_connection((REGISTRY_HOST, registry_port),
                                            timeout=2)
            break
        except OSError as e:
            last = e
            time.sleep(0.05)
    if sock is None:
        sys.stderr.write("bridge: cannot reach registry: %s\n" % last)
        sys.exit(1)
    sock.sendall(("REG %s\n" % sid).encode())
    sys.stderr.write("bridge %s registered\n" % sid)
    sys.stderr.flush()

    sock_fd = sock.fileno()
    stdin_fd = 0
    stdout_fd = 1
    while True:
        r, _, _ = select.select([sock_fd, stdin_fd], [], [], None)
        if sock_fd in r:
            try:
                data = sock.recv(65536)
            except OSError:
                break
            if not data:
                break  # driver went away
            os.write(stdout_fd, data)
        if stdin_fd in r:
            try:
                data = os.read(stdin_fd, 65536)
            except OSError:
                break
            if not data:
                break  # xterm closed the pty
            try:
                sock.sendall(data)
            except OSError:
                break
    try:
        sock.close()
    except OSError:
        pass
    sys.exit(0)


if __name__ == "__main__":
    main()
