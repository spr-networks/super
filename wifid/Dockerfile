# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# check=skip=InvalidDefaultArgInFrom
ARG ALPINE_REF=alpine@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG UBUNTU_REF=ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391
ARG CONTAINER_TEMPLATE_REF=ghcr.io/spr-networks/container_template@sha256:00a75dcf511f7b75a5615d8d16e3a5614b93c5f0ed726735f2b7369d8c67b74f
ARG SOURCE_DATE_EPOCH

FROM ${ALPINE_REF} AS cacerts

# Install the pinned oxwifid Rust AP release. oxwifid currently publishes an
# ARM64 archive; AMD64 retains the hostapd path and gets an explicit error if
# its Rust feature marker is enabled.
FROM ${ALPINE_REF} AS rust-ap
ARG TARGETARCH
ARG OXWIFID_VERSION=0.1.9
ARG OXWIFID_ARM64_URL=https://github.com/spr-networks/oxwifid/releases/download/v0.1.9/barely-ap-v0.1.9-aarch64-unknown-linux-musl.tar.gz
ARG OXWIFID_ARM64_ARCHIVE_SHA256=2003c200ca53fcbd4806dc3d99394f42df4b22a5750c34e6f2e74fadba79b52d
ARG OXWIFID_BARELY_AP_ARM64_SHA256=8ddee66dd1cb6aa03d49c2eb22b128e2a15183387e802181d4b53a90aa6a58ea
RUN set -eux; \
    case "${TARGETARCH}" in \
      arm64) \
        archive=/tmp/oxwifid.tar.gz; \
        member="barely-ap-v${OXWIFID_VERSION}-aarch64-unknown-linux-musl/barely-ap"; \
        wget -q -O "${archive}" "${OXWIFID_ARM64_URL}"; \
        printf '%s  %s\n' "${OXWIFID_ARM64_ARCHIVE_SHA256}" "${archive}" | sha256sum -c -; \
        tar -xOzf "${archive}" "${member}" > /barely-ap; \
        printf '%s  %s\n' "${OXWIFID_BARELY_AP_ARM64_SHA256}" /barely-ap | sha256sum -c -; \
        rm "${archive}";; \
      amd64) \
        printf '#!/bin/sh\necho "Rust AP is unavailable on linux/amd64" >&2\nexit 1\n' > /barely-ap;; \
      *) echo "unsupported TARGETARCH=${TARGETARCH}" >&2; exit 1;; \
    esac; \
    chmod 0755 /barely-ap

FROM ${UBUNTU_REF} AS builder
ENV DEBIAN_FRONTEND=noninteractive
ARG UBUNTU_SNAPSHOT=20261210T120000Z
ARG GO_VERSION=1.26.12
ARG GO_SHA256_AMD64=625e6b3f7170876645a980a9c5813c1bba8b3182ba2d06f002b8dcbb599b9f1f
ARG GO_SHA256_ARM64=f9d17b1a3568a74cf5ff519f43de64dd6b90460fb0fc875324b3df8aba991428
ARG TARGETARCH
COPY --from=cacerts /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN set -eux; \
    printf 'Types: deb\nURIs: https://snapshot.ubuntu.com/ubuntu/%s\nSuites: noble noble-updates noble-security\nComponents: main restricted universe multiverse\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n' "${UBUNTU_SNAPSHOT}" > /etc/apt/sources.list.d/ubuntu.sources; \
    printf 'APT::Install-Recommends "false";\nAcquire::Check-Valid-Until "false";\n' > /etc/apt/apt.conf.d/99reproducible
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git wget && rm -rf /var/lib/apt/lists/* /var/log/* /var/cache/ldconfig/aux-cache
RUN set -eux; \
    case "${TARGETARCH}" in \
      amd64) GO_SHA256="${GO_SHA256_AMD64}";; \
      arm64) GO_SHA256="${GO_SHA256_ARM64}";; \
      *) echo "unsupported TARGETARCH=${TARGETARCH}" >&2; exit 1;; \
    esac; \
    wget -q "https://dl.google.com/go/go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"; \
    echo "${GO_SHA256}  go${GO_VERSION}.linux-${TARGETARCH}.tar.gz" | sha256sum -c -; \
    tar -C /usr/local -xzf "go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"; \
    rm "go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"
ENV PATH="/usr/local/go/bin:${PATH}" GOTOOLCHAIN=local
WORKDIR /code
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      clang lld pkg-config gcc llvm m4 libpcap-dev libelf-dev make \
      libnl-route-3-dev libnl-genl-3-dev libssl-dev \
    && rm -rf /var/lib/apt/lists/* /var/log/* /var/cache/ldconfig/aux-cache

ARG XDP_TOOLS_COMMIT=d0be4a03840d13954ea75b0b9901f90510b790d2
RUN git init xdp-tools \
 && git -C xdp-tools remote add origin https://github.com/xdp-project/xdp-tools.git \
 && git -C xdp-tools fetch --depth 1 origin "${XDP_TOOLS_COMMIT}" \
 && git -C xdp-tools checkout --detach FETCH_HEAD
WORKDIR /code/xdp-tools
RUN ./configure
RUN ln -s /usr/include/`uname -m`-linux-gnu/asm /usr/include/asm
RUN make -j $(( $(nproc) / 4 ))
COPY code/filter_dhcp_mismatch.c /code/
WORKDIR /code
RUN clang -O3 -target bpf -D __BPF_TRACING__ -I xdp-tools/headers/ -I xdp-tools/lib/libbpf/src/root/usr/include/ -c filter_dhcp_mismatch.c

COPY code/go.mod code/main.go code/control.go code/roaming.go /code/
ARG USE_TMPFS=true
RUN --mount=type=tmpfs,target=/tmpfs \
    [ "$USE_TMPFS" = "true" ] && ln -s /tmpfs /root/go; \
    go build -trimpath -ldflags="-s -w" -o /hostap_dhcp_helper main.go control.go roaming.go

# Build hostapd
ARG HOSTAP_COMMIT=f654b335ad65f1c800025ff08606aa57f0a421c9
RUN git init hostap \
 && git -C hostap remote add origin https://github.com/spr-networks/hostap \
 && git -C hostap fetch --depth 1 origin "${HOSTAP_COMMIT}" \
 && git -C hostap checkout --detach FETCH_HEAD
COPY code/hostapd_config /code/hostap/hostapd/.config

WORKDIR /code/hostap/hostapd
RUN mkdir /usr/lib/llvm-18/lib/clang/18/share/
RUN touch /usr/lib/llvm-18/lib/clang/18/share/cfi_ignorelist.txt
RUN touch ignorelist.txt
RUN LDFLAGS="-flto" CC=clang LD=lld EXTRA_CFLAGS="-fsanitize=cfi -fsanitize-ignorelist=ignorelist.txt  -flto -fstack-clash-protection -fstack-protector-strong -Werror=format-security -D_GLIBCXX_ASSERTIONS -U_FORTIFY_SOURCE -D_FORTIFY_SOURCE=3 -fvisibility=default" make -j $(( $(nproc) / 4 ))
RUN make install

FROM ${CONTAINER_TEMPLATE_REF}
ENV DEBIAN_FRONTEND=noninteractive
ARG UBUNTU_SNAPSHOT=20261210T120000Z
RUN set -eux; \
    printf 'Types: deb\nURIs: https://snapshot.ubuntu.com/ubuntu/%s\nSuites: noble noble-updates noble-security\nComponents: main restricted universe multiverse\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n' "${UBUNTU_SNAPSHOT}" > /etc/apt/sources.list.d/ubuntu.sources; \
    printf 'APT::Install-Recommends "false";\nAcquire::Check-Valid-Until "false";\n' > /etc/apt/apt.conf.d/99reproducible
RUN apt-get update && apt-get install -y --no-install-recommends \
      iw libnl-genl-3-dev libnl-route-3-dev lshw nftables rfkill xdp-tools \
    && rm -rf /var/lib/apt/lists/* /var/log/* /var/cache/ldconfig/aux-cache \
    && mkdir -p /code/xdp-tools/xdp-loader \
    && ln -s "$(command -v xdp-loader)" /code/xdp-tools/xdp-loader/xdp-loader
COPY --from=builder /code/hostap/hostapd/hostapd /usr/local/bin/
COPY --from=builder /code/hostap/hostapd/hostapd_cli /usr/local/bin/
COPY --from=rust-ap /barely-ap /usr/local/bin/barely-ap
COPY --from=builder /hostap_dhcp_helper /
COPY --from=builder /code/filter_dhcp_mismatch.o /code/
COPY scripts /scripts
ENTRYPOINT ["/scripts/startup.sh"]
