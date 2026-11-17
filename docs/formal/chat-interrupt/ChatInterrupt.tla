------------------------------ MODULE ChatInterrupt ------------------------------
(*
 * Protocol model of `chat.interrupt`: one chat's current turn, one host that
 * owns it, and the three client surfaces that can ask the host to stop it.
 *
 *   mac    internal/app/app.go        composerStopReady / stopOrchestrator
 *          internal/app/remotechat.go interruptRemoteChatTurn ("chat.interrupt")
 *   phone  ios/JijmMobile/Model/AppModel.swift  interruptChat / chatTurnRunning
 *          ios/JijmMobile/Net/JijmClient.swift   interruptChat
 *   pad    the same Swift target and the same ChatView as the phone: PadRootView
 *          only chooses the layout, so the iPad surface is *not* a second
 *          implementation. It is a separate client instance in this model only
 *          because two independent clients can race on one host.
 *   host   internal/app/mobile.go     InterruptChat   (ErrUnsupported / ErrNotReady)
 *          internal/remote/server.go  "chat.interrupt" (desktop busy -> not_ready)
 *
 * The model is deliberately about the protocol, not about Go/Swift syntax:
 * state that the clients *project* (their copy of the chat document) is
 * separate from the state the host *owns* (the turn and its document row),
 * and a client's projection may lag the host arbitrarily far behind.
 *
 * See README.md in this directory for the code mapping, the invariants and
 * the known boundaries.
 *)

Clients == {"mac", "phone", "pad"}

\* Churn decides whether the link is allowed to drop: ChatInterrupt.cfg sets
\* it FALSE (stable links), ChatInterruptChurn.cfg sets it TRUE.
CONSTANT Churn
ASSUME Churn \in BOOLEAN

Turns   == {"idle", "running"}                    \* host session / sidecar busy
Rows    == {"running", "done", "interrupted"}     \* exec state of the assistant row
Views   == {"none", "running", "done", "interrupted"}
Replies == {"none", "ok", "not_ready"}
Phases  == {"work", "quiet"}

VARIABLES
    hostTurn,   \* host's own turn state: sending / orchWorking / orch != nil
    hostRow,    \* exec state of the chat document's assistant row (host-owned)
    view,       \* view[c]: the row the client projects; may lag hostRow
    online,     \* online[c]: mac link online + projected; ios isChatHostReady
    pending,    \* pending[c]: a chat.interrupt RPC from c is in flight
    lastReply,  \* lastReply[c]: outcome of c's most recent RPC
    phase       \* "work" -> "quiet": the host and the network stop changing

vars == <<hostTurn, hostRow, view, online, pending, lastReply, phase>>

(***************************************************************************)
(* Initial state. No turn is running, but every client may already project *)
(* *any* row -- that is the "stale projection" the clients must survive.   *)
(***************************************************************************)
Init ==
    /\ hostTurn = "idle"
    /\ hostRow \in {"done", "interrupted"}                  \* idle host: no running row
    /\ view \in [Clients -> Views]                         \* arbitrary projection lag
    /\ online = [c \in Clients |-> TRUE]
    /\ pending = [c \in Clients |-> FALSE]
    /\ lastReply = [c \in Clients |-> "none"]
    /\ phase = "work"

(***************************************************************************)
(* Host: a person sends a message, so the host starts a turn. Starting a   *)
(* turn also clears every client's last RPC outcome, which is what makes   *)
(* RejectedStaysIdle and AcceptedSettles checkable after the fact.         *)
(***************************************************************************)
StartTurn ==
    /\ phase = "work"
    /\ hostTurn = "idle"
    /\ hostTurn' = "running"
    /\ hostRow' = "running"
    /\ lastReply' = [c \in Clients |-> "none"]
    /\ UNCHANGED <<view, online, pending, phase>>

(***************************************************************************)
(* Host: the turn ends on its own. The row settles as "done"; no client had *)
(* to do anything.                                                        *)
(***************************************************************************)
FinishTurn ==
    /\ phase = "work"
    /\ hostTurn = "running"
    /\ hostTurn' = "idle"
    /\ hostRow' = "done"
    /\ UNCHANGED <<view, online, pending, lastReply, phase>>

(***************************************************************************)
(* Client: the stop control is visible (view[c] = "running") and usable    *)
(* (online[c], nothing in flight), so the client sends chat.interrupt.     *)
(* The client cannot know whether the host is still busy: its projection   *)
(* may be stale, which is exactly what RespondNotReady is for.             *)
(***************************************************************************)
Tap(c) ==
    /\ phase = "work"
    /\ online[c]                        \* mac: link online && projected; ios: isChatHostReady
    /\ view[c] = "running"              \* the button's own predicate
    /\ ~pending[c]                      \* no second RPC while one is in flight
    /\ pending' = [pending EXCEPT ![c] = TRUE]
    /\ UNCHANGED <<hostTurn, hostRow, view, online, lastReply, phase>>

(***************************************************************************)
(* Host: the interrupt lands on a running turn. This is InterruptChat      *)
(* returning nil: the sidecar is interrupted, every worker it started      *)
(* keeps running, and the row settles as "interrupted".                   *)
(***************************************************************************)
RespondOk(c) ==
    /\ phase = "work"
    /\ pending[c]
    /\ hostTurn = "running"             \* !c.orchWorking && !c.sending && c.orch == nil -> ErrNotReady
    /\ pending' = [pending EXCEPT ![c] = FALSE]
    /\ lastReply' = [lastReply EXCEPT ![c] = "ok"]
    /\ hostTurn' = "idle"
    /\ hostRow' = "interrupted"
    /\ UNCHANGED <<view, online, phase>>

(***************************************************************************)
(* Host: the interrupt arrives when no turn is running (the client's       *)
(* projection was stale). InterruptChat returns ErrNotReady, the server    *)
(* answers "not_ready", and the host state is not touched at all.         *)
(***************************************************************************)
RespondNotReady(c) ==
    /\ phase = "work"
    /\ pending[c]
    /\ hostTurn = "idle"
    /\ pending' = [pending EXCEPT ![c] = FALSE]
    /\ lastReply' = [lastReply EXCEPT ![c] = "not_ready"]
    /\ UNCHANGED <<hostTurn, hostRow, view, online, phase>>

Reply(c) == RespondOk(c) \/ RespondNotReady(c)

(***************************************************************************)
(* Projection: the client finally sees the host's document. Sync may run   *)
(* at any time and may be deferred for arbitrarily long, so projection     *)
(* staleness is unconstrained. It is the only action left once quiet.      *)
(***************************************************************************)
Sync(c) ==
    /\ online[c]
    /\ view' = [view EXCEPT ![c] = hostRow]
    /\ UNCHANGED <<hostTurn, hostRow, online, pending, lastReply, phase>>

(***************************************************************************)
(* The link drops and comes back. A disconnect is only allowed when no RPC *)
(* is in flight, so an in-flight request is never silently lost. Dropping  *)
(* the link also drops the client's projection (mac's projected(); ios's   *)
(* host-loss handling): view[c] goes back to "none".                      *)
(***************************************************************************)
Disconnect(c) ==
    /\ Churn
    /\ phase = "work"
    /\ online[c]
    /\ ~pending[c]
    /\ online' = [online EXCEPT ![c] = FALSE]
    /\ view' = [view EXCEPT ![c] = "none"]
    /\ UNCHANGED <<hostTurn, hostRow, pending, lastReply, phase>>

Reconnect(c) ==
    /\ Churn
    /\ phase = "work"
    /\ ~online[c]
    /\ online' = [online EXCEPT ![c] = TRUE]
    /\ UNCHANGED <<hostTurn, hostRow, view, pending, lastReply, phase>>

(***************************************************************************)
(* The host is done working and the network is quiet. From here on only the *)
(* clients may still catch up (Sync); no turn, reply or link change can    *)
(* happen. Quiescing needs an empty network: otherwise a reply could be    *)
(* owed to a client that can never receive it.                            *)
(***************************************************************************)
Quiesce ==
    /\ phase = "work"
    /\ \A c \in Clients : ~pending[c]
    /\ phase' = "quiet"
    /\ UNCHANGED <<hostTurn, hostRow, view, online, pending, lastReply>>

Next ==
    \/ StartTurn
    \/ FinishTurn
    \/ Quiesce
    \/ \E c \in Clients :
         \/ Tap(c)
         \/ RespondOk(c)
         \/ RespondNotReady(c)
         \/ Sync(c)
         \/ Disconnect(c)
         \/ Reconnect(c)

(***************************************************************************)
(* Fairness: every in-flight RPC is eventually answered (PendingGetsReply) *)
(* and every client that stays online eventually receives the projection   *)
(* (Convergence). Quiesce is fair so that the liveness properties are      *)
(* checked on behaviours that actually reach the quiet phase.             *)
(***************************************************************************)
Spec ==
    /\ Init
    /\ [][Next]_vars
    /\ WF_vars(Quiesce)
    /\ \A c \in Clients : WF_vars(Reply(c))
    /\ \A c \in Clients : WF_vars(Sync(c))

(***************************************************************************)
(* Invariants                                                              *)
(***************************************************************************)
TypeOK ==
    /\ hostTurn \in Turns
    /\ hostRow \in Rows
    /\ view \in [Clients -> Views]
    /\ online \in [Clients -> BOOLEAN]
    /\ pending \in [Clients -> BOOLEAN]
    /\ lastReply \in [Clients -> Replies]
    /\ phase \in Phases

\* The host's own turn and the row it publishes never disagree.
HostRowMatchesTurn ==
    (hostRow = "running") <=> (hostTurn = "running")

\* Once a client is told "ok", the host stays non-running until the next
\* StartTurn (which clears lastReply in the same step).
AcceptedSettles ==
    (\E c \in Clients : lastReply[c] = "ok") => hostRow # "running"

\* "not_ready" always means the host was idle when the request was refused;
\* a stale projection can never make a busy host answer "not_ready".
RejectedStaysIdle ==
    \A c \in Clients : lastReply[c] = "not_ready" => hostTurn = "idle"

\* One turn can be interrupted once: two clients that both see a running row
\* and both send chat.interrupt cannot both get "ok"; the loser gets
\* "not_ready" because the winner already settled the turn.
AtMostOneAcceptedPerTurn ==
    \A c1, c2 \in Clients : lastReply[c1] = "ok" /\ lastReply[c2] = "ok" => c1 = c2

(***************************************************************************)
(* Liveness                                                                *)
(***************************************************************************)

\* After the quiet phase every online client converges on the host's row.
Convergence ==
    (phase = "quiet") ~> (\A c \in Clients : online[c] => view[c] = hostRow)

\* Every request in flight is eventually answered, one way or the other.
PendingGetsReply ==
    \A c \in Clients : (pending[c] ~> lastReply[c] # "none")

================================================================================
