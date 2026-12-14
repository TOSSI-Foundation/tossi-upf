// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0
//
// The SSE intrinsics BESS uses: the compiler's own on x86, sse2neon (the same SSE functions written with NEON) on arm64.
#ifndef BESS_UTILS_X86COMPAT_H_
#define BESS_UTILS_X86COMPAT_H_

#if defined(__x86_64__) || defined(__i386__)
#include <x86intrin.h>
#else
#define SSE2NEON_SUPPRESS_WARNINGS  // its reminder about float rounding under -O; BESS uses integer SIMD
#include "utils/sse2neon.h"
#endif

#endif  // BESS_UTILS_X86COMPAT_H_
