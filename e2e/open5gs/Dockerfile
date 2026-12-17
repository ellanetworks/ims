FROM ubuntu:26.04

LABEL org.opencontainers.image.source="https://github.com/ellanetworks/ims"

# Unreleased upstream main: v2.8.0's HSS rejects IMPIs with digits in the
# realm (open5gs 100ee681e, "hss/cx: Stop IMSI extraction at IMPI realm separator").
ARG OPEN5GS_REF=100b80f52f4f3ad87db3581638af05a4337a1e7c

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      build-essential ninja-build meson cmake flex bison git pkg-config ca-certificates \
      libsctp-dev libgnutls28-dev libgcrypt-dev libssl-dev libmongoc-dev libbson-dev \
      libyaml-dev libmicrohttpd-dev libcurl4-gnutls-dev libnghttp2-dev libtins-dev \
      libtalloc-dev libc-ares-dev libidn-dev \
      iproute2 iputils-ping tcpdump procps \
 && rm -rf /var/lib/apt/lists/*

# qos.patch makes the PCRF and the PCF authorise the media of an MCPTT call on the QCI/5QI of TS 23.379 §5.7.3: the
# voice on 65, the application media component of the floor control channel on 69 (TS 29.213 Table 6.3.1, TS 29.513
# Table 7.3.3-1), when the AF-Application-Identifier or afAppId is the MCPTT ICSI (TS 29.214 Annex A.13.1 NOTE 3,
# TS 29.514 Annex B.10.1 NOTE 3); an application media component without a PCC rule of its QCI/5QI stays on the
# default bearer or QoS flow. Upstream takes Media-Type APPLICATION on 2 or 1 only (open5gs c6f3f7d42, Part 1 of
# open5gs/open5gs#4967).
COPY qos.patch /qos.patch

RUN git clone https://github.com/open5gs/open5gs /src \
 && git -C /src checkout "$OPEN5GS_REF" \
 && git -C /src apply /qos.patch \
 && cd /src \
 && meson setup build --prefix=/usr --sysconfdir=/etc --localstatedir=/var \
 && ninja -C build install \
 && rm -rf /src /qos.patch
