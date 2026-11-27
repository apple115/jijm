# jijm tsnet bridge — C API contract

The generated header comes from cgo (`jijmts-ios.h` beside the archive). This
file is the behavioral contract.

## Return codes

- `>= 0` — success. `jijm_ts_quic_connect` returns a connection id `> 0`;
  `jijm_ts_read` / `jijm_ts_write` return a byte count.
- `-1` — failure; call `jijm_ts_errmsg` for the message.
- `jijm_ts_start` additionally returns `1` when a start is already in progress
  or a node is already up.

## Strings

Functions with an `out **char` parameter return a newly allocated C string.
The caller owns it and releases it with `jijm_ts_free`. `jijm_ts_errmsg`
allocates on every call, including for the empty string.

## Blocking

- `jijm_ts_start` waits up to ten minutes for the node to come up.
  `jijm_ts_login_url` can return a browser authorization URL during startup.
- `jijm_ts_read` blocks until data arrives, the stream is closed (`0`), or an
  error occurs (`-1`). Closing the connection unblocks the read.
- `jijm_ts_quic_connect(host, port, fingerprint, alpn, timeoutMS)` uses a
  positive timeout in milliseconds across the UDP and QUIC dial.
- `jijm_ts_status_json` performs network I/O.

Call these off the main thread. There are no callbacks into C.

## Lifecycle

- `jijm_ts_start(dir, hostname, authkey, control)` starts the tsnet node.
  Safe to call again after `jijm_ts_stop`.
- `jijm_ts_stop` cancels in-flight startup and dials, closes all open
  connections, and stops the node. A dial that completes after stop began
  closes its stream and returns `-1`.
- `jijm_ts_close_conn(id)` closes one connection. Ids are never reused within
  a process.

## Errors

One process-global last-error string, set by the most recent failing call.
Concurrent callers can overwrite each other's message; per-call errors are
not guaranteed in this spike.
