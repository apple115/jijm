// Package bot implements the runtime primitives of a project bot: a durable
// event inbox, follow-up timers, a serial run scheduler and a quiet outbox.
//
// The package deliberately owns no process lifetime. It starts no goroutines
// and has no polling loop; the application drives it by calling Enqueue,
// ScheduleFollowUp, Tick and DispatchOutbox. That keeps a run short-lived and
// makes the v1 runtime boundary explicit: events survive a restart, but the
// bot only does work while the application is running.
//
// Engine.Open keeps the historical JSON/JSONL layout under a caller-supplied
// root directory; the host uses Engine.OpenSQLite, which persists the same
// state in one SQLite database (WAL, transactions) and imports an older root's
// files when the database is still empty. Files are 0600 and directories 0700.
// JSONL readers ignore a truncated final line, so a crash in the middle of an
// append cannot make a file-backed inbox unreadable.
//
// # Inbox semantics
//
// An event is appended before it is consumed. The inbox keeps a durable cursor
// (the offset of the next unconsumed record); a run claims a batch starting at
// that cursor and the cursor advances only after the run reports success. If
// the process dies in the middle of a run, the cursor is still behind the
// events, so the next startup retries them. Retries are bounded per event;
// when the bound is reached the inbox appends an anomaly event and stops
// retrying the original. Events with an identical dedupe key collapse into the
// first event carrying that key.
//
// A batch is one run's worth of pending events. Consecutive events for the
// same chat are grouped, so a chat that changed state three times wakes the
// bot once. A per-run event budget caps how much one wakeup may consume.
package bot
