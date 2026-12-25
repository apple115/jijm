// SyncDivergence.qnt -- two peers exchanging one document by version
// vectors; the exchange must always have a progress step available.
//
// Captures the 2026-12-25 remote-workspace stall: side A (the worker side,
// Mac host) compacted its op log so its ops since B's version vector live
// only in its snapshot, while B (the server side, remote Linux host) had
// newer ops still in its log. Every sync round then failed to settle:
//   - B's snapshot pull was rejected by A (snapshot VV regresses on A's
//     device), and B's handlePull only sent ops when B's VV covered A's
//     pull VV, which divergence made false forever;
//   - A's snapshot push hit B's divergent branch, where the merge import
//     is skipped when B's log is complete since A's snapshot VV, so B
//     acked its own VV and imported nothing.
// New chats bound to B therefore never arrived at B and their queued exec
// items never ran. The stall cleared only when A's missing B ops arrived
// through an unrelated ingress and a snapshot import finally covered B.
//
// The protocol rules modelled here are the post-fix ones:
//   - handlePull sends ops whenever the sender's log is complete since the
//     pull VV (no Covers gate);
//   - handleSnapshot merges on divergence only when the receiver's log is
//     incomplete since the snapshot VV (unchanged), otherwise a covering
//     snapshot imports and a covered snapshot is a no-op ack.
//
// VV-level model only: content merge, chunking, paging, framing and the
// 1 MiB frame limit are out of scope (chunked snapshot push of a 1.08 MB
// workspace snapshot was verified working against the live remote; the
// frame limit only made each deadlocked round more expensive). One
// worker-initiated session direction is modelled (A pulls/pushes, B
// serves); B-initiated sessions and phone relay ingress are out of scope
// and are not needed for progress under the post-fix rules.

module SyncDivergence {
  val MAX_SEQ = 3

  type Sys = {
    va1: int, // A's version vector: devA seq seen by A
    va2: int, // A's version vector: devB seq seen by A
    vb1: int, // B's version vector: devA seq seen by B
    vb2: int, // B's version vector: devB seq seen by B
    fa1: int, // A's compaction floor for devA (log holds only seq > floor)
    fa2: int, // A's compaction floor for devB
    fb1: int, // B's compaction floor for devA
    fb2: int, // B's compaction floor for devB
  }

  var sys: Sys

  def coversA: bool = sys.va1 >= sys.vb1 and sys.va2 >= sys.vb2
  def coversB: bool = sys.vb1 >= sys.va1 and sys.vb2 >= sys.va2
  def converged: bool = sys.va1 == sys.vb1 and sys.va2 == sys.vb2
  def divergent: bool = not(coversA) and not(coversB)

  // B's log holds every op since (p1, p2) (selectSyncOps completeness).
  def completeAtB(p1: int, p2: int): bool = p1 >= sys.fb1 and p2 >= sys.fb2
  // A's log holds every op since (p1, p2).
  def completeAtA(p1: int, p2: int): bool = p1 >= sys.fa1 and p2 >= sys.fa2

  // ---------------------------------------------------------- enabledness
  // One predicate per sync action guard, shared by the invariant.

  def pullOpsToAEnabled: bool =
    completeAtB(sys.va1, sys.va2) and sys.vb2 > sys.va2

  def pullSnapToAEnabled: bool =
    not(completeAtB(sys.va1, sys.va2)) and coversB and not(converged)

  def pushOpsToBEnabled: bool =
    completeAtA(sys.vb1, sys.vb2) and sys.va1 > sys.vb1

  def pushSnapToBEnabled: bool = coversA and not(converged)

  def mergeToBEnabled: bool =
    divergent and not(completeAtB(sys.va1, sys.va2))

  def progressEnabled: bool =
    pullOpsToAEnabled or pullSnapToAEnabled or pushOpsToBEnabled
      or pushSnapToBEnabled or mergeToBEnabled

  // ---------------------------------------------------------------- actions

  action init: bool = all {
    sys' = {
      va1: 0, va2: 0, vb1: 0, vb2: 0,
      fa1: 0, fa2: 0, fb1: 0, fb2: 0,
    },
  }

  action authorA: bool = all {
    sys.va1 < MAX_SEQ,
    sys' = sys.with("va1", sys.va1 + 1),
  }

  action authorB: bool = all {
    sys.vb2 < MAX_SEQ,
    sys' = sys.with("vb2", sys.vb2 + 1),
  }

  action compactA: bool = all {
    sys.fa1 < sys.va1 or sys.fa2 < sys.va2,
    sys' = sys.with("fa1", sys.va1).with("fa2", sys.va2),
  }

  action compactB: bool = all {
    sys.fb1 < sys.vb1 or sys.fb2 < sys.vb2,
    sys' = sys.with("fb1", sys.vb1).with("fb2", sys.vb2),
  }

  // Post-fix handlePull: complete log => ops, regardless of Covers.
  action pullOpsToA: bool = all {
    completeAtB(sys.va1, sys.va2) and sys.vb2 > sys.va2,
    sys' = sys.with("va2", sys.vb2),
  }

  // Incomplete log => snapshot; applied only when it covers local VV
  // (applyPullReplies rejects a regressing snapshot).
  action pullSnapToA: bool = all {
    not(completeAtB(sys.va1, sys.va2)) and coversB and not(converged),
    sys' = sys.with("va1", sys.vb1).with("va2", sys.vb2),
  }

  // Client ops push when the sender log is complete since the peer VV.
  action pushOpsToB: bool = all {
    completeAtA(sys.vb1, sys.vb2) and sys.va1 > sys.vb1,
    sys' = sys.with("vb1", sys.va1),
  }

  // Covering snapshot import.
  action pushSnapToB: bool = all {
    coversA and not(converged),
    sys' = sys.with("vb1", sys.va1).with("vb2", sys.va2),
  }

  // Divergent snapshot + incomplete receiver log => merge (union VV;
  // content overlay is out of scope, VV union is the progress step).
  action mergeToB: bool = all {
    divergent and not(completeAtB(sys.va1, sys.va2)),
    sys' = sys
      .with("vb1", if (sys.va1 > sys.vb1) sys.va1 else sys.vb1)
      .with("vb2", if (sys.va2 > sys.vb2) sys.va2 else sys.vb2),
  }

  action step = any {
    authorA, authorB, compactA, compactB,
    pullOpsToA, pullSnapToA, pushOpsToB, pushSnapToB, mergeToB,
  }

  // -------------------------------------------------------------- invariants

  val OwnershipBounds =
    sys.vb1 <= sys.va1 and sys.va2 <= sys.vb2
      and sys.fa1 <= sys.va1 and sys.fa2 <= sys.va2
      and sys.fb1 <= sys.vb1 and sys.fb2 <= sys.vb2
      and sys.va1 >= 0 and sys.va1 <= MAX_SEQ
      and sys.va2 >= 0 and sys.va2 <= MAX_SEQ
      and sys.vb1 >= 0 and sys.vb1 <= MAX_SEQ
      and sys.vb2 >= 0 and sys.vb2 <= MAX_SEQ

  // The incident: divergent peers with no enabled sync progress step.
  // Authoring/compaction are not progress (they never converge the pair).
  val NoSyncDeadlock = converged or progressEnabled

  // --------------------------------------------------------------- witnesses

  pure def w_Divergent: bool = not(converged)
  pure def w_IncidentShape: bool =
    sys.va1 > sys.vb1 and sys.vb2 > sys.va2
      and sys.fa1 == sys.va1 and sys.fb2 < sys.vb2
  pure def w_ConvergedNonempty: bool =
    converged and sys.va1 > 0 and sys.va2 > 0

  // ------------------------------------------------------------------- tests

  // Incident shape: A compacted, B ahead with log intact. Post-fix the
  // ops pull converges A, then the covering snapshot import converges B.
  run t1_incidentShapeConverges = init
    .then(authorA).then(authorA).then(authorA).then(compactA)
    .then(authorB).then(authorB)
    .then(pullOpsToA)
    .then(pushSnapToB)
    .then(all {
      assert(sys.va1 == 3 and sys.va2 == 2),
      assert(sys.vb1 == 3 and sys.vb2 == 2),
      sys' = sys,
    })

  // Both compacted: divergent snapshot merge carries the union VV to B,
  // then B's snapshot covers A and applies.
  run t2_bothCompactedConverges = init
    .then(authorA).then(authorA).then(authorA).then(compactA)
    .then(authorB).then(authorB).then(compactB)
    .then(mergeToB)
    .then(pullSnapToA)
    .then(all {
      assert(sys.va1 == 3 and sys.va2 == 2),
      assert(sys.vb1 == 3 and sys.vb2 == 2),
      sys' = sys,
    })

  // No compaction: plain ops exchange both ways.
  run t3_uncompactedConverges = init
    .then(authorA).then(authorA).then(authorA)
    .then(authorB).then(authorB)
    .then(pushOpsToB)
    .then(pullOpsToA)
    .then(all {
      assert(sys.va1 == 3 and sys.va2 == 2),
      assert(sys.vb1 == 3 and sys.vb2 == 2),
      sys' = sys,
    })

  // Mirror incident: B compacted, A log intact. A's ops push converges B,
  // then B's covering snapshot applies at A.
  run t4_remoteCompactedConverges = init
    .then(authorA).then(authorA).then(authorA)
    .then(authorB).then(authorB).then(compactB)
    .then(pushOpsToB)
    .then(pullSnapToA)
    .then(all {
      assert(sys.va1 == 3 and sys.va2 == 2),
      assert(sys.vb1 == 3 and sys.vb2 == 2),
      sys' = sys,
    })
}
