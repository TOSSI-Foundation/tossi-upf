<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

<p align="center">
  <img src="docs/images/tossi_logo.webp" width="96" alt="TOSSI logo">
</p>

<h1 align="center">TOSSI Core UPF</h1>

<p align="center">
  The BESS-based User Plane Function of TOSSI Core: it forwards the user traffic of the PDU sessions set up by the SMF.
</p>

<p align="center">
  <a href="https://github.com/TOSSI-Foundation/TOSSI-CORE"><b>TOSSI Core</b></a>
  &nbsp;·&nbsp;
  <a href="https://tossi.org/docs/">Documentation</a>
  &nbsp;·&nbsp;
  <a href="#build-from-source">Build from source</a>
</p>

## Overview

The UPF has two parts:

- **PFCP agent** (`pfcpiface`, image `pfcp`): a Go program that terminates N4 (PFCP) towards the SMF and translates
  the session rules (PDR, FAR, QER) into the configuration of the data path.
- **Data path** (image `bess`): packet processing built on BESS (Berkeley Extensible Software Switch). It handles
  N3, N6 and N9 traffic, and runs with DPDK, AF_PACKET or AF_XDP ports.

TOSSI Core can run this UPF or TOSSI Core eUPF. TOSSI Core UPF is based on the SD-Core UPF (Open Networking
Foundation and Intel), which includes BESS.

| Item | Value |
|---|---|
| Version | 2.6.3 (file `VERSION`) |
| Go module | `github.com/TOSSI-Foundation/tossi-upf` |
| Images | `tossi/upf-bess`, `tossi/upf-pfcp` |
| Licence | Apache-2.0; `bess/` is BSD-3-Clause (some files MIT or Artistic-1.0-Perl) |

Upstream features kept in this fork include PFCP association and heart-beats, session establishment and
modification with PDRs, FARs and QERs, UE address allocation by the UPF, SDF filters, end marker packets,
downlink data notification, per-slice and per-session rate limiting, ULCL and branching, and Prometheus metrics.

## What TOSSI adds

These changes are TOSSI work on top of the upstream UPF. The full record is in the git history.

| Change | Description |
|---|---|
| NRF registration | With the `nrf` section of `upf.jsonc`, the UPF registers with the NRF (TS 29.510), sends heart-beats and registers again when the NRF has expired its profile. It deregisters on stop. |
| NF load | The heart-beat carries the load: the bit rate of the N3 and N6 ports as a percentage of `nf_load_bps` (or of the N3 slice rate limit). |
| Nupf_EventExposure | With the `nupf_ee` section, the UPF serves `/nupf-ee/v1/ee-subscriptions` (TS 29.564) for the event USER_DATA_USAGE_MEASURES: volume and throughput per PDU session, sent periodically or once. Reports carry the S-NSSAI and DNN of the slices in `nrf.slices`. With `throughput_statistics` (off by default), throughput reports also carry the average and peak rates (`throughputStatisticsMeasurement`). |
| Per-slice metrics | With `measure_flow`, the PFCP agent exports `upf_slice_bytes_total` and `upf_slice_packets_total` per direction, labelled with the S-NSSAI when `nrf.slices` lists exactly one. |
| Flow totals | One collector reads the BESS flow-measure modules on a timer and keeps cumulative counts per rule, so usage reports and metrics do not take counts from each other. |
| CNDP driver | A BESS port driver for AF_XDP through CNDP (`bess/core/drivers/cndp.{cc,h}`); the image builds CNDP from a pinned commit. |
| TOSSI Core logging | `bessd` and the PFCP agent write log lines in the TOSSI Core format (`bess/core/tossi_log.{cc,h}`, tossi-libs logger). |
| pfcpsim helpers | PFCP test helpers copied into `internal/pfcpsim/`. |
| Licence clean-up | The GPL-2.0-only `qmp.py` vhost sample was removed from `bess/`; it is not used by the UPF. |
| Rebranding | Module path, image names and comments changed to TOSSI names. |

## Interfaces

| Interface | Peer | Protocol and specification |
|---|---|---|
| N4 | SMF | PFCP (TS 29.244), UDP port 8805 |
| N3 | gNB | GTP-U |
| N9 | Other UPF | GTP-U |
| N6 | Data network | IP |
| SBI | NRF | Nnrf_NFManagement (TS 29.510), optional |
| SBI | NWDAF and other consumers | Nupf_EventExposure (TS 29.564), optional |

## Configuration

The PFCP agent reads `upf.jsonc` (`pfcpiface -config upf.jsonc`). The sample is [`conf/upf.jsonc`](conf/upf.jsonc),
and the keys are described in [`docs/configuration-guide.md`](docs/configuration-guide.md). Sections added by TOSSI:

| Section | Keys |
|---|---|
| `nrf` | `enable`, `uri`, `ca_cert`, `nf_instance_id`, `fqdn`, `plmns`, `slices`, `nf_load_bps`, `register_retry` |
| `nupf_ee` | `enable`, `api_root`, `collect_interval`, `throughput_statistics`, `ca_cert` |

Set-up of the data path modes (simulation, AF_PACKET, AF_XDP, DPDK) is described in [`docs/INSTALL.md`](docs/INSTALL.md)
and [`docs/dpdk-configuration.md`](docs/dpdk-configuration.md). A Kubernetes example is in
[`deployments/upf-k8s.yaml`](deployments/upf-k8s.yaml). In TOSSI Core, the UPF is configured and started by the
deployment.

## Build from source

The PFCP agent uses tossi-libs from a sibling folder (`replace ... => ../tossi-libs` in `go.mod`), so check out both
repositories side by side:

```sh
git clone https://github.com/TOSSI-Foundation/tossi-libs
git clone https://github.com/TOSSI-Foundation/tossi-upf
cd tossi-upf

# both images: tossi/upf-bess:<version> and tossi/upf-pfcp:<version>
DOCKER_EXTRA_BUILD_ARGS="--build-context tossilibs=../tossi-libs" make docker-build

# one image only
DOCKER_TARGETS=pfcp DOCKER_EXTRA_BUILD_ARGS="--build-context tossilibs=../tossi-libs" make docker-build
```

Tests:

```sh
make test               # unit tests of the PFCP agent
make test-integration   # PFCP agent with the BESS data path
```

The PTF tests of the BESS data path are described in [`ptf/README.md`](ptf/README.md). `make help` lists the other
targets.

## Project layout

```text
bess/          BESS data path (BSD-3-Clause), with the TOSSI log format and the CNDP driver
cmd/           pfcpiface main program
conf/          sample upf.jsonc, BESS pipeline scripts, Prometheus and Grafana files
deployments/   Kubernetes example
docs/          installation, configuration and developer guides
internal/      pfcpsim test helpers
pfcpiface/     PFCP agent: sessions, rules, BESS plug-in, metrics, NRF and Nupf glue
pkg/nrf/       NRF registration, heart-beat and load meter
pkg/nupf/      Nupf_EventExposure service
ptf/           PTF tests of the BESS data path
test/          integration tests
```

## License

Licensed under the Apache License, Version 2.0 (see [LICENSE](LICENSE)). BESS in `bess/` is under the BSD-3-Clause
licence (see `bess/COPYING` and `bess/LICENSES/`), and some of its files are under MIT or Artistic-1.0-Perl. The
licence texts are in [`LICENSES/`](LICENSES). This repository contains code from the projects listed in References;
their copyright notices are kept in the source files and in [NOTICE.txt](NOTICE.txt). Details are in
[UPSTREAM.md](UPSTREAM.md).

## References

| Project | Use in this repository | Licence |
|---|---|---|
| [SD-Core UPF](https://github.com/omec-project/upf) (Open Networking Foundation, Intel) | Upstream project this UPF is forked from | Apache-2.0 |
| [BESS](https://github.com/NetSys/bess) (University of California, Nefeli Networks) | Data path in `bess/` | BSD-3-Clause |
| [pfcpsim](https://github.com/omec-project/pfcpsim) | Test helpers in `internal/pfcpsim/` | Apache-2.0 |
| CNDP driver for BESS (Intel) | `bess/core/drivers/cndp.{cc,h}` | BSD-3-Clause |
| [tossi-libs](https://github.com/TOSSI-Foundation/tossi-libs) | Logger and shared helpers | Apache-2.0 |
| [go-pfcp](https://github.com/wmnsk/go-pfcp) | PFCP messages and IEs | MIT |
| [gRPC-Go](https://github.com/grpc/grpc-go) | Control of the BESS data path | Apache-2.0 |
| [Protocol Buffers for Go](https://github.com/protocolbuffers/protobuf-go) | BESS messages | BSD-3-Clause |
| [Prometheus Go client](https://github.com/prometheus/client_golang) | Metrics | Apache-2.0 |
| [go-reuseport](https://github.com/libp2p/go-reuseport) | PFCP sockets | ISC |
| [zap](https://go.uber.org/zap) | Logging | MIT |
| 3GPP TS 23.501 | System architecture for the 5G System | Specification |
| 3GPP TS 29.244 | Interface between the Control Plane and the User Plane nodes (PFCP) | Specification |
| 3GPP TS 29.281 | GTP-U | Specification |
| 3GPP TS 29.510 | Network Function Repository Services | Specification |
| 3GPP TS 29.564 | User Plane Function Services | Specification |
| 3GPP TS 29.571 | Common Data Types for Service Based Interfaces | Specification |
