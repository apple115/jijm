// LocalFirst.qnt -- two sync nodes, one document library per machine,
// client view reads only the local copy, execution stays on the bound host.
//
// Modelled from the confirmed design in
// docs/ryugi/specs/2026-12-24-local-first-offline-behavior-design.md (§5, §7):
//   - Every machine is a sync node with exactly one document library:
//     Linux held by the jijm-host process, Mac held by the local host
//     process (GUI reads/writes the same library over the local channel,
//     no second projection-cache copy as a data source), phone held by the
//     app process itself and syncing directly with each host.
//   - The view reads only the local document library. Writes land in the
//     local library first; the sync engine pushes them to the other nodes.
//     Execution still belongs to the chat's bound host.
//   - Delete = workspace-document tombstone (absorbing). An offline delete
//     lands locally, sync propagates it, and queued unexecuted messages are
//     voided by the tombstone. Archive = archived_at LWW; a new message
//     never auto-unarchives.
//   - Realtime operations (approval answers, interrupt, model switch,
//     Git/Files/Terminal) never enter the document and are not modelled:
//     they cannot resurrect, queue or execute anything here (see README).
//
// Two nodes: "A" (Mac) and "B" (Linux). The single modelled chat is bound
// to B, so only B may execute queued messages. One chat and two message
// slots are enough for every invariant below (README §5); slot 1 starts
// executed (pre-existing history), slot 2 is the one queues can use.

module LocalFirst {
  // One node's document library, for the modelled chat.
  type Doc = {
    deleted: bool,     // tombstone present in THIS node's library
    everDeleted: bool, // sticky observation: a tombstone was seen here
                       // (instrumentation so a merge that drops the
                       // tombstone is detectable as resurrection)
    archived: bool,    // archived_at != 0
    archStamp: int,    // stamp of the last archive/unarchive write (HLC)
    clock: int,        // local op counter (monotonic per node)
    m1: str,           // slot 1 exec state: none|queued|executed|void
    m2: str,           // slot 2 exec state
    off1: bool,        // slot 1 was queued while the sync link was down
    off2: bool,        // slot 2 was queued while the sync link was down
    nextSlot: int,     // next free message slot, 1..3 (3 = full)
  }

  // What the client view shows on a node. It may only ever be filled from
  // that node's own Doc (refresh), never from the peer's Doc directly.
  type View = {
    visible: bool,   // a non-deleted chat row exists in the view
    archived: bool,
    m1: str,
    m2: str,
  }

  type Sys = {
    a: Doc,           // Mac node's library
    b: Doc,           // Linux node's library (bound host for the chat)
    va: View,         // Mac client view (reads a only)
    vb: View,         // Linux client view (reads b only)
    linkUp: bool,     // sync link between A and B is up
    needsSync: bool,  // some local doc write has not been synced yet
    hlc: int,         // global stamp allocator (abstracts HLC timestamps
                      // being comparable across nodes; README §5)
    latestArchStamp: int, // stamp of the newest archive/unarchive write ever
    latestArchVal: bool,  // its value (instrumentation for the LWW oracle)
    exec1: int,       // executions of slot 1 across the whole system
    exec2: int,       // executions of slot 2 across the whole system
    sOfflineDelete: bool,    // a delete happened while the link was down
    sOfflineQueueExec: bool, // an offline-queued message got executed
    sOfflineRead: bool,      // a view read the local copy while link down
  }

  var sys: Sys

  // ---------------------------------------------------------------- helpers

  pure def refresh(d: Doc): View = {
    visible: not(d.deleted),
    archived: d.archived,
    m1: d.m1,
    m2: d.m2,
  }

  pure def emptyDoc: Doc = {
    deleted: false, everDeleted: false,
    archived: false, archStamp: 0, clock: 0,
    m1: "executed", m2: "none", off1: false, off2: false, nextSlot: 2,
  }

  def docOf(n: str): Doc = if (n == "A") sys.a else sys.b

  // Install a new local Doc on node n and re-read its view from that same
  // local Doc. This is the ONLY way a view is ever written.
  def sysWithDoc(n: str, d: Doc): Sys =
    if (n == "A") sys.with("a", d).with("va", refresh(d))
    else sys.with("b", d).with("vb", refresh(d))

  // Tombstone landing voids queued (not yet executed) messages.
  pure def voidQueued(d: Doc): Doc = d
    .with("m1", if (d.m1 == "queued") "void" else d.m1)
    .with("m2", if (d.m2 == "queued") "void" else d.m2)

  // Merge two doc copies. Executed is historical fact and wins over void;
  // void wins over queued; tombstone is absorbing; archive is LWW by stamp.
  pure def mergeExec(x: str, y: str): str =
    if (x == "executed" or y == "executed") "executed"
    else if (x == "void" or y == "void") "void"
    else if (x == "queued" or y == "queued") "queued"
    else "none"

  pure def mergeDocs(x: Doc, y: Doc): Doc = {
    deleted: x.deleted or y.deleted,
    everDeleted: x.everDeleted or y.everDeleted,
    archived: if (x.archStamp >= y.archStamp) x.archived else y.archived,
    archStamp: if (x.archStamp >= y.archStamp) x.archStamp else y.archStamp,
    clock: if (x.clock >= y.clock) x.clock else y.clock,
    m1: mergeExec(x.m1, y.m1),
    m2: mergeExec(x.m2, y.m2),
    off1: x.off1 or y.off1,
    off2: x.off2 or y.off2,
    nextSlot: if (x.nextSlot >= y.nextSlot) x.nextSlot else y.nextSlot,
  }

  // Bidirectional sync merge; a merged tombstone voids queued slots.
  def mergedDoc: Doc = {
    val m = mergeDocs(sys.a, sys.b)
    if (m.deleted) voidQueued(m) else m
  }

  pure def queuedDoc(d: Doc, offline: bool): Doc =
    if (d.nextSlot == 1)
      d.with("m1", "queued").with("off1", d.off1 or offline)
       .with("nextSlot", 2).with("clock", d.clock + 1)
    else if (d.nextSlot == 2)
      d.with("m2", "queued").with("off2", d.off2 or offline)
       .with("nextSlot", 3).with("clock", d.clock + 1)
    else d

  pure def tombstoneDoc(d: Doc): Doc = voidQueued(d
    .with("deleted", true).with("everDeleted", true)
    .with("clock", d.clock + 1))

  pure def archiveDoc(d: Doc, v: bool, stamp: int): Doc = d
    .with("archived", v).with("archStamp", stamp).with("clock", d.clock + 1)

  pure def markExecuted1(d: Doc): Doc = d.with("m1", "executed")
  pure def markExecuted2(d: Doc): Doc = d.with("m2", "executed")

  // ------------------------------------------------------------------- init

  action init = sys' = {
    a: emptyDoc, b: emptyDoc,
    va: refresh(emptyDoc), vb: refresh(emptyDoc),
    linkUp: true, needsSync: false,
    hlc: 0, latestArchStamp: 0, latestArchVal: false,
    exec1: 1, exec2: 0,
    sOfflineDelete: false, sOfflineQueueExec: false, sOfflineRead: false,
  }

  // ---------------------------------------------------------------- actions

  action disconnectLink = all {
    sys.linkUp,
    sys' = sys.with("linkUp", false),
  }

  action reconnectLink = all {
    not(sys.linkUp),
    sys' = sys.with("linkUp", true),
  }

  // Sync both libraries through the merge and re-read both views from the
  // merged LOCAL copy on each node. Requires the link; offline writes are
  // carried only when this fires after a reconnect.
  action syncDocs = all {
    sys.linkUp,
    sys' = sys
      .with("a", mergedDoc)
      .with("b", mergedDoc)
      .with("va", refresh(mergedDoc))
      .with("vb", refresh(mergedDoc))
      .with("needsSync", false),
  }

  // Write a message: lands in the author's LOCAL library as queued.
  // A deleted chat accepts no new messages (its view is gone).
  action queueMessage(n: str): bool = all {
    not(docOf(n).deleted),
    docOf(n).nextSlot >= 1 and docOf(n).nextSlot <= 2,
    sys' = sysWithDoc(n, queuedDoc(docOf(n), not(sys.linkUp)))
      .with("needsSync", true),
  }

  // Delete: local tombstone (absorbing) + void queued slots, all inside
  // the local library first. Sync propagation happens only via syncDocs.
  action deleteChat(n: str): bool = all {
    not(docOf(n).deleted),
    sys' = sysWithDoc(n, tombstoneDoc(docOf(n)))
      .with("needsSync", true)
      .with("sOfflineDelete", sys.sOfflineDelete or not(sys.linkUp)),
  }

  // Archive / unarchive: archived_at LWW write with a fresh stamp.
  // Nothing here reacts to a new message: queueMessage never touches
  // archived/stamp, which is the model's statement of spec §5.1.
  action setArchive(n: str, v: bool): bool = all {
    not(docOf(n).deleted),
    docOf(n).archived != v,
    sys' = sysWithDoc(n, archiveDoc(docOf(n), v, sys.hlc + 1))
      .with("hlc", sys.hlc + 1)
      .with("latestArchStamp", sys.hlc + 1)
      .with("latestArchVal", v)
      .with("needsSync", true),
  }

  // Read the view from the local copy (idempotent refresh). While the
  // link is down this still works: it reads the local library only.
  action readView(n: str): bool = all {
    sys' = sysWithDoc(n, docOf(n))
      .with("sOfflineRead", sys.sOfflineRead
        or (not(sys.linkUp) and not(docOf(n).deleted) and docOf(n).m1 == "executed")),
  }

  // Execution belongs to the bound host B only, and only for a message
  // queued in B's local library on a chat B does not know is deleted.
  action execute1 = all {
    sys.b.m1 == "queued",
    not(sys.b.deleted),
    sys' = sys
      .with("b", markExecuted1(sys.b))
      .with("vb", refresh(markExecuted1(sys.b)))
      .with("exec1", sys.exec1 + 1)
      .with("needsSync", true)
      .with("sOfflineQueueExec", sys.sOfflineQueueExec or sys.b.off1),
  }

  action execute2 = all {
    sys.b.m2 == "queued",
    not(sys.b.deleted),
    sys' = sys
      .with("b", markExecuted2(sys.b))
      .with("vb", refresh(markExecuted2(sys.b)))
      .with("exec2", sys.exec2 + 1)
      .with("needsSync", true)
      .with("sOfflineQueueExec", sys.sOfflineQueueExec or sys.b.off2),
  }

  action step = any {
    disconnectLink, reconnectLink, syncDocs,
    queueMessage("A"), queueMessage("B"),
    deleteChat("A"), deleteChat("B"),
    setArchive("A", true), setArchive("A", false),
    setArchive("B", true), setArchive("B", false),
    execute1, execute2,
    readView("A"), readView("B"),
  }

  // ============================================================ invariants

  pure def slotOk(s: str): bool =
    s == "none" or s == "queued" or s == "executed" or s == "void"

  val WellFormed =
    slotOk(sys.a.m1) and slotOk(sys.a.m2) and slotOk(sys.b.m1) and slotOk(sys.b.m2)
    and sys.a.nextSlot >= 1 and sys.a.nextSlot <= 3
    and sys.b.nextSlot >= 1 and sys.b.nextSlot <= 3
    and sys.exec1 >= 0 and sys.exec2 >= 0

  // Once a node has seen the tombstone, no sync may make the chat visible
  // there again: the tombstone is absorbing in every local copy.
  val NoResurrectAfterDelete =
    (not(sys.a.everDeleted) or (sys.a.deleted and not(sys.va.visible)))
    and (not(sys.b.everDeleted) or (sys.b.deleted and not(sys.vb.visible)))

  // A chat deleted in a node's local library has no queued-but-unexecuted
  // message left in that library: the tombstone voids the queue.
  val QueuedVoidOnDelete =
    (not(sys.a.deleted) or (sys.a.m1 != "queued" and sys.a.m2 != "queued"))
    and (not(sys.b.deleted) or (sys.b.m1 != "queued" and sys.b.m2 != "queued"))

  // The view contains exactly the local library's state, nothing more:
  // no peer document, cache or link state ever leaks into a view.
  val ViewReadsLocalCopy =
    sys.va.visible == not(sys.a.deleted) and sys.va.archived == sys.a.archived
    and sys.va.m1 == sys.a.m1 and sys.va.m2 == sys.a.m2
    and sys.vb.visible == not(sys.b.deleted) and sys.vb.archived == sys.b.archived
    and sys.vb.m1 == sys.b.m1 and sys.vb.m2 == sys.b.m2

  // Once everything local is synced, both libraries agree on the archive
  // field, and the agreed value is the newest archive write's value (LWW).
  // While needsSync holds the libraries may legitimately diverge offline.
  val ArchiveConverges =
    sys.needsSync or (
      sys.a.archived == sys.b.archived
      and sys.a.archStamp == sys.b.archStamp
      and sys.a.archStamp == sys.latestArchStamp
      and sys.a.archived == sys.latestArchVal)

  // A queued message executes at most once in the whole system, however
  // often it is synced between the two libraries.
  val QueuedExecutesAtMostOnce = sys.exec1 <= 1 and sys.exec2 <= 1

  // =============================================================== witnesses
  // Reachability witnesses: the three spec scenarios, made explicit.
  val w_OfflineDeletePropagated =
    sys.sOfflineDelete and sys.a.deleted and sys.b.deleted
  val w_OfflineQueuedExecutedOnce =
    sys.sOfflineQueueExec and sys.exec2 == 1 and sys.b.m2 == "executed"
  val w_RemoteOfflineReadLocal =
    sys.sOfflineRead and not(sys.linkUp) and sys.va.visible and sys.va.m1 == "executed"
  val w_BothDeletedInvisible =
    sys.a.deleted and sys.b.deleted and not(sys.va.visible) and not(sys.vb.visible)
  val w_ArchiveConverged =
    not(sys.needsSync) and sys.a.archived and sys.b.archived

  // ================================================== deterministic scenarios
  // quint test runs these; each is a scripted trace through the same
  // actions step uses, so it cannot pass by accident.

  // §8-5: A deletes offline, B writes offline, reconnect+sync: both
  // deleted, B's queued message void, never executed.
  run t1_offlineDeletePropagates = init
    .then(disconnectLink)
    .then(deleteChat("A"))
    .then(queueMessage("B"))
    .then(reconnectLink)
    .then(syncDocs)
    .then(all {
      assert(sys.a.deleted),
      assert(sys.b.deleted),
      assert(not(sys.va.visible)),
      assert(not(sys.vb.visible)),
      assert(sys.a.m2 == "void"),
      assert(sys.b.m2 == "void"),
      assert(sys.exec2 == 0),
      assert(sys.sOfflineDelete),
      sys' = sys,
    })

  // §8-2: A queues offline, reconnect+sync delivers to bound host B,
  // B executes exactly once. A's view stays at its local queued copy
  // until the next sync (stale-but-local, never the peer's state).
  run t2_offlineQueuedExecutesOnce = init
    .then(disconnectLink)
    .then(queueMessage("A"))
    .then(reconnectLink)
    .then(syncDocs)
    .then(execute2)
    .then(all {
      assert(sys.b.m2 == "executed"),
      assert(sys.exec2 == 1),
      assert(sys.sOfflineQueueExec),
      assert(sys.a.m2 == "queued"),
      assert(sys.va.m2 == "queued"),
      sys' = sys,
    })

  // §8-1: remote link down, Mac view still reads its local copy's
  // history (slot 1 executed before the outage).
  run t3_remoteOfflineReadsLocalCopy = init
    .then(disconnectLink)
    .then(readView("A"))
    .then(all {
      assert(not(sys.linkUp)),
      assert(sys.va.visible),
      assert(sys.va.m1 == "executed"),
      assert(sys.va.m1 == sys.a.m1),
      assert(sys.sOfflineRead),
      sys' = sys,
    })

  // §8-6: archive LWW converges in both directions, and a new message
  // to an archived chat keeps it archived (no auto-unarchive).
  run t4_archiveLwwAndMessageKeepsArchive = init
    .then(setArchive("A", true))
    .then(syncDocs)
    .then(setArchive("B", false))
    .then(syncDocs)
    .then(all {
      assert(not(sys.a.archived)),
      assert(not(sys.b.archived)),
      sys' = sys,
    })
    .then(setArchive("B", true))
    .then(syncDocs)
    .then(queueMessage("B"))
    .then(syncDocs)
    .then(all {
      assert(sys.a.archived),
      assert(sys.b.archived),
      assert(sys.a.m2 == "queued"),
      assert(sys.b.m2 == "queued"),
      assert(sys.latestArchVal),
      sys' = sys,
    })

  // §8-5/§8-7: offline-queued message on A, B deletes offline;
  // reconnect+sync voids the queue on both sides and repeated sync
  // never resurrects the chat.
  run t5_deleteVoidsQueuedAndStaysDeleted = init
    .then(disconnectLink)
    .then(queueMessage("A"))
    .then(deleteChat("B"))
    .then(reconnectLink)
    .then(syncDocs)
    .then(syncDocs)
    .then(all {
      assert(sys.a.deleted),
      assert(sys.b.deleted),
      assert(not(sys.va.visible)),
      assert(not(sys.vb.visible)),
      assert(sys.a.m2 == "void"),
      assert(sys.b.m2 == "void"),
      assert(sys.exec2 == 0),
      assert(sys.sOfflineDelete),
      sys' = sys,
    })
}
