FROM debian:trixie-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
      xvfb \
      xterm \
      x11-utils \
      xfonts-base \
      python3 \
      ca-certificates \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8 DISPLAY=:99

COPY ptyd.py /opt/ptyd.py
COPY bridge.py /opt/bridge.py
COPY entrypoint.sh /opt/entrypoint.sh
RUN chmod +x /opt/entrypoint.sh

EXPOSE 7777
ENTRYPOINT ["/opt/entrypoint.sh"]
