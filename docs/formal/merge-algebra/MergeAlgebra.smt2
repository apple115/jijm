; MergeAlgebra.smt2
;
; SMT-LIB2 model of jijm's workspace row merge algebra, kept aligned to:
;   internal/doc/workspace.go: localFieldWins, copyStamp, overlayProject,
;     overlayChat, mergeTombstone, NormalizeWorkspace
;   internal/doc/doc.go: HLC.Compare, Stamp.After
;
; Stamps:
;   Go Stamp = HLC{MS int64, Counter uint32} + Device string.
;   HLC.Compare orders lexicographically by (MS, Counter); Stamp.After breaks
;   HLC ties by Device (Go string >, a total order). Device is modeled as an
;   unconstrained Int: only the total-order shape of string comparison is used
;   by the merge law, and the proofs hold for every strict total order.
;   MS and Counter are unconstrained Ints (not restricted to Go's int64/uint32
;   or non-negative ranges): every law is proved for all integers, which is a
;   strictly larger domain than the implementation can produce.
;
; MaybeStamp models map[string]Stamp presence:
;   absent  = field name not present in Fields
;   present = map entry exists with the wrapped Stamp

(set-logic ALL)

(declare-datatypes ((Stamp 0) (MaybeStamp 0))
  (((stamp (stamp-ms Int) (stamp-counter Int) (stamp-device Int)))
   ((absent) (present (value Stamp)))))

; Go Stamp.After(a, b):
;   if cmp := a.HLC.Compare(b.HLC); cmp != 0 { return cmp > 0 }
;   return a.Device > b.Device
; with HLC.Compare comparing MS then Counter.
(define-fun stamp-after ((a Stamp) (b Stamp)) Bool
  (or (> (stamp-ms a) (stamp-ms b))
      (and (= (stamp-ms a) (stamp-ms b))
           (or (> (stamp-counter a) (stamp-counter b))
               (and (= (stamp-counter a) (stamp-counter b))
                    (> (stamp-device a) (stamp-device b)))))))

; Map lookup presence: stamp, ok := fields[name]; ok is maybe-has.
(define-fun maybe-has ((m MaybeStamp)) Bool
  (not (= m absent)))

; Selector value is only meaningful when maybe-has m is true. The absent
; branch is a dummy that every comparison guards out with maybe-has / peerHas
; / localHas, so its value never affects a result.
(define-fun maybe-stamp ((m MaybeStamp)) Stamp
  (ite (= m absent) (stamp 0 0 0) (value m)))

; Go copyStamp(dst, src, name):
;   if stamp, ok := src[name]; ok { dst[name] = stamp }
(define-fun copy-stamp ((dst MaybeStamp) (src MaybeStamp)) MaybeStamp
  (ite (maybe-has src) src dst))

; Go localFieldWins(peer, local map[string]Stamp, name string, peerEmpty, localEmpty bool) bool
;
; In every overlay* call site the arguments are
;   localFieldWins(dst.Fields, src.Fields, name, dstIsEmpty, srcIsEmpty)
; so Go's parameter named "peer" is the destination map and Go's parameter
; named "local" is the incoming source map. Returning true means the incoming
; (second / local) side wins: the caller assigns *dstValue = srcValue and then
; calls copyStamp(dst, src, name).
(define-fun local-field-wins
    ((peerHas Bool) (localHas Bool) (peerStamp Stamp) (localStamp Stamp)
     (peerEmpty Bool) (localEmpty Bool)) Bool
  (ite (and peerHas (or (not localHas) (stamp-after peerStamp localStamp)))
       false
       (ite (and localHas (or (not peerHas) (stamp-after localStamp peerStamp)))
            true
            (and peerEmpty (not localEmpty)))))

; Field values are abstracted as Int with 0 standing for the caller's empty
; value: Go callers pass *dst == "" (strings), == 0 (int64), !bool (bools),
; len(...) == 0 / == nil (slices, maps, pointers). Non-zero integers stand for
; distinct non-empty values; the merge only tests emptiness and copies or
; compares values for equality, so an injective encoding of non-empty values
; into non-zero Int suffices (archived_at values are literal int64 values).
(define-fun field-wins ((dstStamp MaybeStamp) (srcStamp MaybeStamp)
                        (dstVal Int) (srcVal Int)) Bool
  (local-field-wins (maybe-has dstStamp) (maybe-has srcStamp)
                    (maybe-stamp dstStamp) (maybe-stamp srcStamp)
                    (= dstVal 0) (= srcVal 0)))

; Mirrors:
;   if localFieldWins(dst.Fields, src.Fields, name, dstEmpty, srcEmpty) {
;       *dstValue = srcValue
;       copyStamp(dst.Fields, src.Fields, name)
;   }
(define-fun field-merge-val ((dstStamp MaybeStamp) (srcStamp MaybeStamp)
                             (dstVal Int) (srcVal Int)) Int
  (ite (field-wins dstStamp srcStamp dstVal srcVal) srcVal dstVal))

(define-fun field-merge-stamp ((dstStamp MaybeStamp) (srcStamp MaybeStamp)
                               (dstVal Int) (srcVal Int)) MaybeStamp
  (ite (field-wins dstStamp srcStamp dstVal srcVal)
       (copy-stamp dstStamp srcStamp)
       dstStamp))

; overlayChat archived_at: int64, empty iff ArchivedAt == 0, merged through
; the same localFieldWins + copyStamp with the "archived_at" stamp entry.
(define-fun archive-merge-val ((dstStamp MaybeStamp) (srcStamp MaybeStamp)
                               (dstVal Int) (srcVal Int)) Int
  (field-merge-val dstStamp srcStamp dstVal srcVal))

(define-fun archive-merge-stamp ((dstStamp MaybeStamp) (srcStamp MaybeStamp)
                                 (dstVal Int) (srcVal Int)) MaybeStamp
  (field-merge-stamp dstStamp srcStamp dstVal srcVal))

; overlayProject and overlayChat created_at:
;   if dst.CreatedAt == 0 && src.CreatedAt != 0 {
;       dst.CreatedAt = src.CreatedAt
;       copyStamp(dst.Fields, src.Fields, "created_at")
;   }
(define-fun created-merge-val ((dstVal Int) (srcVal Int)) Int
  (ite (and (= dstVal 0) (not (= srcVal 0))) srcVal dstVal))

(define-fun created-merge-stamp ((dstVal Int) (dstStamp MaybeStamp)
                                 (srcVal Int) (srcStamp MaybeStamp)) MaybeStamp
  (ite (and (= dstVal 0) (not (= srcVal 0)))
       (copy-stamp dstStamp srcStamp)
       dstStamp))

; Go mergeTombstone(dstFields, srcFields, &dst.Deleted, src.Deleted):
;   if !srcDeleted || *dstDeleted { return }
;   *dstDeleted = true
;   copyStamp(dstFields, srcFields, "deleted")
(define-fun tombstone-merge-deleted ((dstDeleted Bool) (srcDeleted Bool)) Bool
  (or dstDeleted srcDeleted))

(define-fun tombstone-merge-stamp ((dstDeleted Bool) (dstStamp MaybeStamp)
                                   (srcDeleted Bool) (srcStamp MaybeStamp)) MaybeStamp
  (ite (and (not dstDeleted) srcDeleted)
       (copy-stamp dstStamp srcStamp)
       dstStamp))

; Structural tie shape: both stamps present and equal, or both absent.
(define-fun tie-shape ((a MaybeStamp) (b MaybeStamp)) Bool
  (or (and (maybe-has a) (maybe-has b) (= (maybe-stamp a) (maybe-stamp b)))
      (and (not (maybe-has a)) (not (maybe-has b)))))

; Both present with the same stamp.
(define-fun same-stamp ((a MaybeStamp) (b MaybeStamp)) Bool
  (and (maybe-has a) (maybe-has b) (= (maybe-stamp a) (maybe-stamp b))))

; Both present and a is strictly after b.
(define-fun stamp-later ((a MaybeStamp) (b MaybeStamp)) Bool
  (and (maybe-has a) (maybe-has b) (stamp-after (maybe-stamp a) (maybe-stamp b))))

; Validity precondition documented by internal/doc/workspace_merge_property_test.go
; (tieShape in the generator): on a structural tie, the values may not be two
; distinct non-empty values. With 0 as the empty marker this is the condition
; (localEmpty || peerEmpty || localVal == peerVal).
(define-fun valid-values ((a MaybeStamp) (b MaybeStamp) (aVal Int) (bVal Int)) Bool
  (=> (tie-shape a b)
      (or (= aVal 0) (= bVal 0) (= aVal bVal))))

; Symbolic inputs shared by all laws. They are free unconstrained constants:
; asserting (not law) and getting unsat means there is no assignment to any
; constant that violates the law, i.e. the law holds for all values of these
; sorts (unbounded, not sampled).
(declare-const dstStamp MaybeStamp)
(declare-const srcStamp MaybeStamp)
(declare-const dstVal Int)
(declare-const srcVal Int)
(declare-const dstDeleted Bool)
(declare-const srcDeleted Bool)

; ---------------------------------------------------------------------------
; L01_tombstone_absorbing
; If either side is deleted the merged row is deleted; once deleted, merging
; any peer in either direction never un-deletes.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (and
    (= (tombstone-merge-deleted dstDeleted srcDeleted) (or dstDeleted srcDeleted))
    (= (tombstone-merge-deleted srcDeleted dstDeleted) (or dstDeleted srcDeleted))
    (=> dstDeleted
        (and (tombstone-merge-deleted dstDeleted srcDeleted)
             (tombstone-merge-deleted srcDeleted dstDeleted)))
    (=> srcDeleted
        (and (tombstone-merge-deleted dstDeleted srcDeleted)
             (tombstone-merge-deleted srcDeleted dstDeleted))))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L02_tombstone_stamp_rule
; The "deleted" stamp map entry is copied only when !dstDeleted && srcDeleted
; (copyStamp semantics); otherwise the destination stamp entry is untouched.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (and
    (=> (and (not dstDeleted) srcDeleted)
        (= (tombstone-merge-stamp dstDeleted dstStamp srcDeleted srcStamp)
           (copy-stamp dstStamp srcStamp)))
    (=> (or dstDeleted (not srcDeleted))
        (= (tombstone-merge-stamp dstDeleted dstStamp srcDeleted srcStamp)
           dstStamp)))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L03_tombstone_deleted_stamp_keeps_destination
; Documented asymmetry: when both sides are deleted, mergeTombstone returns
; early and keeps the destination's "deleted" stamp even if the source stamp
; is later. The deleted flag itself still absorbs (L01).
; ---------------------------------------------------------------------------
(push)
(assert (not
  (=> (and dstDeleted srcDeleted)
      (= (tombstone-merge-stamp dstDeleted dstStamp srcDeleted srcStamp)
         dstStamp))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L04_archive_newer_stamp_wins
; Both sides carry an archived_at stamp: the later stamp wins value and stamp.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (and
    (=> (stamp-later srcStamp dstStamp)
        (and (= (archive-merge-val dstStamp srcStamp dstVal srcVal) srcVal)
             (= (archive-merge-stamp dstStamp srcStamp dstVal srcVal) srcStamp)))
    (=> (stamp-later dstStamp srcStamp)
        (and (= (archive-merge-val dstStamp srcStamp dstVal srcVal) dstVal)
             (= (archive-merge-stamp dstStamp srcStamp dstVal srcVal) dstStamp))))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L05_archive_equal_stamp_both_nonempty_keeps_destination
; Equal stamps with two non-empty values: the destination keeps its value and
; stamp (unconditional; under valid-values both values are equal). This is the
; second documented asymmetry from TestWorkspaceMergeCharacterizationAsymmetries.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (=> (and (same-stamp dstStamp srcStamp)
           (not (= dstVal 0)) (not (= srcVal 0)))
      (and (= (archive-merge-val dstStamp srcStamp dstVal srcVal) dstVal)
           (= (archive-merge-stamp dstStamp srcStamp dstVal srcVal) dstStamp)))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L06_archive_equal_stamp_one_zero_nonempty_wins
; Equal stamps, one side empty (0) and the other non-empty: the non-empty side
; wins value and stamp (lossy replica shape). Equal stamps with both 0 keeps 0.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (and
    (=> (and (same-stamp dstStamp srcStamp) (= dstVal 0) (not (= srcVal 0)))
        (and (= (archive-merge-val dstStamp srcStamp dstVal srcVal) srcVal)
             (= (archive-merge-stamp dstStamp srcStamp dstVal srcVal) srcStamp)))
    (=> (and (same-stamp dstStamp srcStamp) (not (= dstVal 0)) (= srcVal 0))
        (and (= (archive-merge-val dstStamp srcStamp dstVal srcVal) dstVal)
             (= (archive-merge-stamp dstStamp srcStamp dstVal srcVal) dstStamp)))
    (=> (and (same-stamp dstStamp srcStamp) (= dstVal 0) (= srcVal 0))
        (and (= (archive-merge-val dstStamp srcStamp dstVal srcVal) 0)
             (= (archive-merge-stamp dstStamp srcStamp dstVal srcVal) dstStamp))))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L07_missing_vs_present
; A present stamp on one side beats an absent stamp on the other, regardless of
; values (or emptiness). Applies to every localFieldWins field, including
; archived_at via archive-merge-*.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (and
    (=> (and (maybe-has dstStamp) (not (maybe-has srcStamp)))
        (and (= (field-merge-val dstStamp srcStamp dstVal srcVal) dstVal)
             (= (field-merge-stamp dstStamp srcStamp dstVal srcVal) dstStamp)))
    (=> (and (not (maybe-has dstStamp)) (maybe-has srcStamp))
        (and (= (field-merge-val dstStamp srcStamp dstVal srcVal) srcVal)
             (= (field-merge-stamp dstStamp srcStamp dstVal srcVal) srcStamp))))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L08_both_absent_fallback
; Neither side carries an archived_at stamp: stamped presence stays absent and
; the value follows the tie fallback: source wins iff destination is empty (0)
; and source is non-empty; otherwise destination keeps its value (including
; both-absent distinct non-empty values, which keep destination).
; ---------------------------------------------------------------------------
(push)
(assert (not
  (=> (and (not (maybe-has dstStamp)) (not (maybe-has srcStamp)))
      (and (not (maybe-has (archive-merge-stamp dstStamp srcStamp dstVal srcVal)))
           (= (archive-merge-val dstStamp srcStamp dstVal srcVal)
              (ite (and (= dstVal 0) (not (= srcVal 0))) srcVal dstVal))))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L09_commutativity_value_valid
; Under valid-values, merging a field (and archived_at) in either direction
; yields the same value. Without the precondition, equal stamps or both-absent
; with two distinct non-empty values keep the destination (L05/L08).
; ---------------------------------------------------------------------------
(push)
(assert (not
  (=> (valid-values dstStamp srcStamp dstVal srcVal)
      (and
        (= (field-merge-val dstStamp srcStamp dstVal srcVal)
           (field-merge-val srcStamp dstStamp srcVal dstVal))
        (= (archive-merge-val dstStamp srcStamp dstVal srcVal)
           (archive-merge-val srcStamp dstStamp srcVal dstVal))))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L10_commutativity_stamp_unconditional
; The committed stamp entry of a field merge commutes unconditionally: later
; stamp wins both directions, equal stamps are the same stamp, the present
; side wins either direction, and both absent stays absent.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (= (field-merge-stamp dstStamp srcStamp dstVal srcVal)
     (field-merge-stamp srcStamp dstStamp srcVal dstVal))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L11_idempotence
; Merging a side with itself yields the same value, deleted flag, and stamp
; presence for all inputs (unconditional), for fields, archived_at, tombstones
; and created_at.
; ---------------------------------------------------------------------------
(push)
(assert (not
  (and
    (= (field-merge-val dstStamp dstStamp dstVal dstVal) dstVal)
    (= (field-merge-stamp dstStamp dstStamp dstVal dstVal) dstStamp)
    (= (archive-merge-val dstStamp dstStamp dstVal dstVal) dstVal)
    (= (archive-merge-stamp dstStamp dstStamp dstVal dstVal) dstStamp)
    (= (tombstone-merge-deleted dstDeleted dstDeleted) dstDeleted)
    (= (tombstone-merge-stamp dstDeleted dstStamp dstDeleted dstStamp) dstStamp)
    (= (created-merge-val dstVal dstVal) dstVal)
    (= (created-merge-stamp dstVal dstStamp dstVal dstStamp) dstStamp))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L12_created_first_writer_wins
; created_at branch law: dst == 0 && src != 0 copies value and stamp (through
; copyStamp); a non-zero destination keeps its value and stamp; both zero
; keeps 0 and the destination stamp. Non-zero destinations are not compared by
; stamp, so two distinct non-zero values keep the destination (non-commutative
; in general, see L13).
; ---------------------------------------------------------------------------
(push)
(assert (not
  (and
    (=> (and (= dstVal 0) (not (= srcVal 0)))
        (and (= (created-merge-val dstVal srcVal) srcVal)
             (= (created-merge-stamp dstVal dstStamp srcVal srcStamp)
                (copy-stamp dstStamp srcStamp))))
    (=> (not (= dstVal 0))
        (and (= (created-merge-val dstVal srcVal) dstVal)
             (= (created-merge-stamp dstVal dstStamp srcVal srcStamp) dstStamp)))
    (=> (and (= dstVal 0) (= srcVal 0))
        (and (= (created-merge-val dstVal srcVal) 0)
             (= (created-merge-stamp dstVal dstStamp srcVal srcStamp) dstStamp))))))
(check-sat)
(pop)

; ---------------------------------------------------------------------------
; L13_created_commutes_single_write
; created_at commutes when at most one side carries a creation write (the
; other is 0) and stamps are well-formed (present only on a non-zero value).
; ---------------------------------------------------------------------------
(push)
(assert (not
  (=> (and (or (= dstVal 0) (= srcVal 0))
           (=> (maybe-has dstStamp) (not (= dstVal 0)))
           (=> (maybe-has srcStamp) (not (= srcVal 0))))
      (and
        (= (created-merge-val dstVal srcVal)
           (created-merge-val srcVal dstVal))
        (= (created-merge-stamp dstVal dstStamp srcVal srcStamp)
           (created-merge-stamp srcVal srcStamp dstVal dstStamp))))))
(check-sat)
(pop)
