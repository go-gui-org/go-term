FROM debian:trixie-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
      xvfb \
      xterm \
      x11-utils \
      xfonts-base \
      python3 \
      ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    # Unprivileged runtime user: Xvfb and xterm need no root, and a
    # root default is a scanner finding waiting to happen.
    && useradd --create-home --shell /usr/sbin/nologin ptyd

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8 DISPLAY=:99

COPY ptyd.py /opt/ptyd.py
COPY bridge.py /opt/bridge.py
COPY entrypoint.sh /opt/entrypoint.sh

# /var/lib/ptyd holds the per-session stderr logs: a private,
# user-owned directory instead of a shared /tmp path. /tmp/.X11-unix
# is pre-created because Xvfb warns when it must make it as non-root,
# even though it can. It stays owner-writable only: the container has
# exactly one user, so the multi-user 1777 convention is not needed.
RUN chmod +x /opt/entrypoint.sh \
    && mkdir -p /var/lib/ptyd /tmp/.X11-unix \
    && chown ptyd:ptyd /var/lib/ptyd /tmp/.X11-unix

USER ptyd

EXPOSE 7777
ENTRYPOINT ["/opt/entrypoint.sh"]
