FROM debian:trixie-slim@sha256:353279db7fe205451ab3aaf24621c31ce51c344b72fc8a1e9e8003dc03833747
ARG TARGETPLATFORM
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git \
    && rm -rf /var/lib/apt/lists/* \
    && git config --system --add safe.directory /src \
    && git config --system --add safe.directory '/src/*'
COPY LICENSE THIRD_PARTY_NOTICES /usr/share/doc/azplint/
COPY $TARGETPLATFORM/azplint /usr/local/bin/azplint
