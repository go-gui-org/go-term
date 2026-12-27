#!/bin/sh
# Container entrypoint: Xvfb in the background, ptyd in the foreground.
# Stale lock/socket files from a previous (killed) Xvfb must go first or
# the new server refuses to start.
set -e
rm -f /tmp/.X99-lock /tmp/.X11-unix/X99 2>/dev/null || true
Xvfb :99 -screen 0 1200x900x24 -ac -nolisten tcp &
XVFB_PID=$!
# Wait for the X server socket.
i=0
while [ ! -S /tmp/.X11-unix/X99 ] && [ $i -lt 100 ]; do
  sleep 0.1
  i=$((i + 1))
done
if [ ! -S /tmp/.X11-unix/X99 ]; then
  echo "FATAL: Xvfb did not start" >&2
  kill $XVFB_PID 2>/dev/null || true
  exit 1
fi
exec python3 /opt/ptyd.py
