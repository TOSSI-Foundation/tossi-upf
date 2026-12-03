<!--
SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# Upstream sources

| Path | From | Licence | Copyright (kept in each file) |
|---|---|---|---|
| whole repository | https://github.com/omec-project/upf (fork point `cd1fedb`, 2026-09-24) | Apache-2.0 | Open Networking Foundation, Intel Corporation |
| `bess/` | BESS, as carried by omec-project/upf | BSD-3-Clause (some files MIT, Artistic-1.0-Perl) | Regents of the University of California, Nefeli Networks, others |
| `internal/pfcpsim/` | https://github.com/omec-project/pfcpsim (copied 2026-10-22, commit `a5e04b2`; the upstream commit was not recorded) | Apache-2.0 | Open Networking Foundation, Intel Corporation, Ian Chen |
| `bess/core/drivers/cndp.{cc,h}` | Intel CNDP driver for BESS | BSD-3-Clause | Intel Corporation |

`bess/bessctl/conf/port/vhost/qmp.py` (GPL-2.0-only) was removed: the UPF does not use it.
