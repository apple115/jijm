#pragma once

#include "build/jijmts-ios.h"

// The exported Go functions copy these inputs without mutating them.
static inline int jijm_ts_swift_start(const char *dir, const char *hostname) {
    return jijm_ts_start((char *)dir, (char *)hostname, NULL, NULL);
}

static inline int jijm_ts_swift_connect(const char *host, int port,
                                       const char *fingerprint, const char *alpn,
                                       int timeout_ms) {
    return jijm_ts_quic_connect((char *)host, port, (char *)fingerprint,
                                (char *)alpn, timeout_ms);
}

static inline int jijm_ts_swift_write(int id, const void *buffer, int count) {
    return jijm_ts_write(id, (void *)buffer, count);
}

static inline int jijm_ts_swift_preview_start(const char *host, int port, int *out_port) {
    return jijm_ts_preview_start((char *)host, port, out_port);
}
