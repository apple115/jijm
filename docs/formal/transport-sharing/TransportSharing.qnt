// TransportSharing.qnt -- one paired host, one shared transport, two logical
// clients (sync + chat) in jijm's desktop client.
//
// Modelled from:
//   internal/remote/transport.go            (Transport, relayTransport: closed flag)
//   internal/remote/quic_transport.go       (one QUIC conn, retire, publish after open)
//   internal/remote/client.go               (quicClientStream.Close/Cancel, per-client
//                                            frame codec, request budget, events, gen)
//   internal/remote/server.go               (accept loop, MaxIncomingStreams, Connected,
//                                            QUICConnections)
//   relay/src/index.js                      (link grouping, MAX_DEVICES, deviceSlots)
//   internal/app/remotehosts.go             (worker, backoff, transportFor, dropTransport)
//   internal/app/remotechat.go              (link gen, event dispatch, 120s budget,
//                                            transportOrWait + own-dial fallback)
//
// Two main modules instantiate it: DirectShare (one QUIC connection) and
// RelayShare (one link group of relay sockets). Run with e.g.
//   quint run TransportSharing.qnt --main=DirectShare --invariants I1 ... 
module TransportSharing {
  // MODE is the transport the pairing uses: "direct" = one QUIC connection
  // carrying one stream per logical client; "relay" = one device socket per
  // logical client, all under one link id (one relay device slot).
  const MODE: str
  // relay MAX_DEVICES. The real relay uses 8; the slot arithmetic does not
  // depend on the value, so the model runs a small room.
  const MAX_SLOTS: int
  // server.go MaxIncomingStreams: streams one QUIC connection may carry.
  const MAX_STREAMS: int
  // ClientConfig.RequestTimeout, in abstract ticks: sync keeps the 10s
  // default, the live chat link sets 120s (remotechat.go).
  const BUDGET_SYNC: int
  const BUDGET_CHAT: int
  // nextRemoteHostBackoff caps at 30s; abstract ticks again.
  const MAX_BACKOFF: int

  pure val CLIENTS = Set("sync", "chat")
  pure val CHAT_IDS = Set("chatA", "chatB")

  // One logical Client: remote.Client plus the parts of remoteChatLink that
  // decide what may be delivered and reported.
  type Cl = {
    online: bool,     // the link/worker reports a usable connection
    carrier: int,     // byte carrier (QUIC conn / relay socket); 0 = none
    onT: int,         // transport id it was opened through; 0 = own dial
    gen: int,         // connection generation (remotechat.go: gen)
    closes: int,      // Client.Close calls on this instance (I6: at most 1)
    sd: bool,         // this Client's own sendMu is held by a Call
    req: str,         // "idle" | "inflight" | "done" | "expired"
    elapsed: int,     // ticks the in-flight Call has been waiting
  }

  // The sync worker (remotehosts.go) and the transport object it owns.
  type W = {
    phase: str,       // "idle" | "dialing" | "online" | "backoff"
    dials: int,       // dials in flight (never > 1)
    backoff: int,     // ticks of the reconnect ladder still to wait
    curT: int,        // transport created by the last dial attempt
    pub: int,         // transport published by transportFor(); 0 = none
    accept: bool,     // published transport still accepts OpenClient
    live: Set[int],   // live Transport objects
    retired: Set[int],// retired transport ids (never live again)
    nextT: int,
    connCarrier: int, // carrier a direct transport owns; 0 for relay
    connected: bool,  // RemoteHostState.Connected
    // Observation flags for the two expectation probes (not product state).
    retireKilledChat: bool,   // sync retire tore down a live chat sibling
    chatSurvivedRetire: bool, // relay retire left the chat socket online
  }

  // remoteChatLink's connection loop and its event pipeline.
  type L = {
    closed: bool,     // close() ran; nothing may be delivered or reported again
    phase: str,       // "connecting" | "dialing" | "opening" | "online" | "offline" | "backoff"
    dials: int,
    backoff: int,
    watch: str,       // chat id the link should watch ("" = none)
    projChat: str,    // chat id the installed projection belongs to
    projGen: int,     // generation that projection came from
    pendingGen: int,  // generation of the connection waiting for postOpen
    queued: bool,     // one event is queued for the UI loop
    evGen: int,       // generation captured by the reader goroutine
    evChat: str,      // chat id the event names
    staleDrops: int,  // events dropped by the gen/chat guards
    delivered: int,       // events merged into the projection
    deliveredAtClose: int,// snapshot of delivered when close() ran (I6)
    staleOpens: int,  // postOpen calls dropped by the gen guard
  }

  // The relay room (relay/src/index.js): our link group plus other devices.
  type Room = {
    sockets: Set[str], // our device sockets; every one carries the same link id
    other: int,        // ungrouped sockets of other devices in the room
    refused: int,      // joins refused because the room was full
  }

  type Net = {
    carriers: Set[int], // live byte carriers to this host
    next: int,
  }

  type Sys = { cls: str -> Cl, w: W, l: L, room: Room, net: Net }

  var sys: Sys

  pure def emptyCl: Cl = {
    online: false, carrier: 0, onT: 0, gen: 0, closes: 0,
    sd: false, req: "idle", elapsed: 0,
  }

  // ---------------------------------------------------------------- helpers

  def isOnline(c: str): bool = sys.cls.get(c).online
  def carOf(c: str): int = sys.cls.get(c).carrier
  def budget(c: str): int = if (c == "sync") BUDGET_SYNC else BUDGET_CHAT
  // relay deviceSlots(): one slot per ungrouped socket, one per link group.
  def slotCount: int = sys.room.other + (if (sys.room.sockets.size() == 0) 0 else 1)
  // A socket joins a slot its own group already holds; every other socket
  // needs a free one.
  def canJoinGroup: bool = not(sys.room.sockets.size() == 0) or slotCount < MAX_SLOTS

  // Streams currently open on the published QUIC connection.
  def streamsOnPub: int =
    CLIENTS.filter(c => carOf(c) != 0 and sys.w.pub != 0 and sys.cls.get(c).onT == sys.w.pub).size()

  def nextBackoff(b: int): int =
    if (b >= MAX_BACKOFF) MAX_BACKOFF else (if (b <= 0) 1 else b * 2)

  def syncDown: Cl = sys.cls.get("sync")
    .with("online", false).with("carrier", 0).with("onT", 0)
    .with("closes", 1).with("sd", false).with("req", "idle").with("elapsed", 0)

  def chatDown: Cl = sys.cls.get("chat")
    .with("online", false).with("carrier", 0).with("onT", 0)
    .with("closes", 1).with("sd", false).with("req", "idle").with("elapsed", 0)

  def linkBackoff: L = sys.l
    .with("phase", "backoff").with("dials", 0)
    .with("backoff", nextBackoff(sys.l.backoff))

  def linkRetry: L = sys.l
    .with("phase", "offline").with("dials", 0)
    .with("backoff", nextBackoff(sys.l.backoff))

  // Does another logical client ride the same carrier?
  def siblingShares(c: str): bool =
    carOf(c) != 0 and CLIENTS.exists(o => o != c and carOf(o) == carOf(c))

  def roomDrop(c: str): Room = sys.room.with("sockets", sys.room.sockets.filter(s => s != c))
  def dropCarriers(cs: Set[int]): Net =
    sys.net.with("carriers", sys.net.carriers.filter(x => not(cs.contains(x))))

  // The direct transport owns one QUIC connection: a session failure retires
  // the transport, and every client riding that connection dies with it. A
  // relay transport only refuses new sockets; its sockets keep running.
  def directKillsChat: bool =
    MODE == "direct" and carOf("chat") != 0 and sys.cls.get("chat").closes == 0
    and carOf("chat") == sys.w.connCarrier

  def retiredCarriers: Set[int] =
    if (MODE == "direct") Set(sys.w.connCarrier) else Set(carOf("sync"))

  // Everything a transport retire does (dropTransport() in remotehosts.go,
  // plus transport.Close()).
  def retireSys: Sys = sys
    .with("w", sys.w
      .with("phase", "backoff").with("dials", 0)
      .with("pub", 0).with("accept", false).with("curT", 0).with("connCarrier", 0)
      .with("backoff", nextBackoff(sys.w.backoff))
      .with("live", sys.w.live.filter(t => t != sys.w.pub))
      .with("retired", sys.w.retired.union(Set(sys.w.pub)))
      .with("connected", false)
      .with("retireKilledChat", sys.w.retireKilledChat or directKillsChat)
      .with("chatSurvivedRetire", sys.w.chatSurvivedRetire or (MODE == "relay" and isOnline("chat"))))
    .with("cls", sys.cls
      .set("sync", syncDown)
      .set("chat", if (directKillsChat) chatDown else sys.cls.get("chat")))
    .with("net", dropCarriers(retiredCarriers))
    .with("room", if (MODE == "relay") roomDrop("sync") else sys.room)
    .with("l", if (directKillsChat) linkBackoff else sys.l)

  // ------------------------------------------------------------------ init

  action init = sys' = {
    cls: CLIENTS.mapBy(c => emptyCl),
    w: {
      phase: "idle", dials: 0, backoff: 0, curT: 0, pub: 0, accept: false,
      live: Set(), retired: Set(), nextT: 1, connCarrier: 0, connected: false,
      retireKilledChat: false, chatSurvivedRetire: false,
    },
    l: {
      closed: false, phase: "connecting", dials: 0, backoff: 0,
      pendingGen: 0,
      watch: "", projChat: "", projGen: 0, queued: false, evGen: 0, evChat: "",
      staleDrops: 0, delivered: 0, deliveredAtClose: 0, staleOpens: 0,
    },
    room: { sockets: Set(), other: 0, refused: 0 },
    net: { carriers: Set(), next: 1 },
  }

  // -------------------------------------------------- sync worker / transport

  // One dial attempt; the ladder has to be quiet and no dial may be in flight.
  action workerDialStart = all {
    sys.w.phase == "idle" or sys.w.phase == "backoff",
    sys.w.backoff == 0,
    sys.w.dials == 0,
    sys' = sys.with("w", sys.w.with("phase", "dialing").with("dials", 1)),
  }

  // The dial lands: a Transport object exists (live, not yet published) and
  // the sync Client is open on the carrier it created. For a relay record the
  // carrier is this host's first device socket of the link group.
  action workerDialOk = all {
    sys.w.phase == "dialing",
    canJoinGroup,
    sys' = sys
      .with("net", sys.net
        .with("carriers", sys.net.carriers.union(Set(sys.net.next)))
        .with("next", sys.net.next + 1))
      .with("w", sys.w
        .with("phase", "online").with("dials", 0).with("backoff", 0)
        .with("nextT", sys.w.nextT + 1).with("curT", sys.w.nextT)
        .with("live", sys.w.live.union(Set(sys.w.nextT)))
        .with("connCarrier", if (MODE == "direct") sys.net.next else 0)
        .with("connected", true))
      .with("cls", sys.cls.set("sync", emptyCl
        .with("online", true)
        .with("carrier", sys.net.next)
        .with("onT", sys.w.nextT)
        .with("gen", sys.cls.get("sync").gen + 1)))
      .with("room", if (MODE == "relay")
        sys.room.with("sockets", sys.room.sockets.union(Set("sync")))
        else sys.room),
  }

  // The reconnect ladder ticks down; no dial happens while it waits.
  action workerBackoffTick = all {
    sys.w.backoff > 0,
    sys' = sys.with("w", sys.w.with("backoff", sys.w.backoff - 1)),
  }

  action workerDialFail = all {
    sys.w.phase == "dialing",
    sys' = sys.with("w", sys.w
      .with("phase", "backoff").with("dials", 0)
      .with("backoff", nextBackoff(sys.w.backoff))),
  }

  // The worker publishes its transport once the sync Client is open
  // (setTransport happens after OpenClient returns), so the chat link can find
  // it through transportFor()/transportOrWait().
  action workerPublish = all {
    sys.w.phase == "online",
    sys.w.pub == 0,
    sys.w.curT != 0,
    sys' = sys.with("w", sys.w.with("pub", sys.w.curT).with("accept", true)),
  }

  // A session error: the worker closes its Client and retires the transport
  // (dropTransport in remotehosts.go). In direct mode that closes the shared
  // QUIC connection, so a chat stream on it dies too.
  action syncSessionFails = all {
    sys.w.phase == "online",
    sys.w.pub != 0,
    sys' = retireSys,
  }

  // The shared QUIC connection drops underneath both clients.
  action transportBreaks = all {
    MODE == "direct",
    sys.w.pub != 0,
    sys' = retireSys,
  }

  // A relay socket of the sync worker dies; the transport object is retired
  // but the chat socket in the same link group keeps running.
  action syncSocketBreaks = all {
    MODE == "relay",
    sys.w.pub != 0,
    sys' = retireSys,
  }

  // ------------------------------------------------ chat link (remotechat.go)

  // The link opens its logical connection on the published transport. Direct:
  // a second stream on the same QUIC connection.
  action chatOpenShared = all {
    MODE == "direct",
    carOf("chat") == 0,
    not(sys.l.closed),
    sys.l.phase == "connecting" or sys.l.phase == "offline",
    sys.l.backoff == 0,
    sys.w.pub != 0,
    sys.w.accept,
    sys.w.connCarrier != 0,
    streamsOnPub < MAX_STREAMS,
    sys' = sys
      .with("cls", sys.cls.set("chat", sys.cls.get("chat")
        .with("closes", 0)
        .with("carrier", sys.w.connCarrier)
        .with("onT", sys.w.pub)))
      .with("l", sys.l.with("phase", "opening")
        .with("pendingGen", sys.cls.get("chat").gen + 1)),
  }

  // The link dials a carrier of its own: before the worker published (the
  // launch race), after a transport failure, or always on relay (one socket
  // per logical connection, all in the same link group).
  action chatDialStart = all {
    carOf("chat") == 0,
    not(sys.l.closed),
    sys.l.phase == "connecting" or sys.l.phase == "offline",
    sys.l.backoff == 0,
    sys.l.dials == 0,
    MODE == "relay" or sys.w.pub == 0 or not(sys.w.accept),
    canJoinGroup,
    sys' = sys.with("l", sys.l.with("phase", "dialing").with("dials", 1)),
  }

  // No free relay slot and no socket of our group yet: the relay refuses the
  // socket ("room full") and the link backs off.
  action chatDialRefused = all {
    carOf("chat") == 0,
    not(sys.l.closed),
    sys.l.phase == "connecting" or sys.l.phase == "offline",
    sys.l.backoff == 0,
    sys.l.dials == 0,
    not(canJoinGroup),
    sys' = sys
      .with("room", sys.room.with("refused", sys.room.refused + 1))
      .with("l", linkRetry),
  }

  action chatDialOk = all {
    sys.l.phase == "dialing",
    sys.l.dials == 1,
    canJoinGroup,
    sys' = sys
      .with("net", sys.net
        .with("carriers", sys.net.carriers.union(Set(sys.net.next)))
        .with("next", sys.net.next + 1))
      .with("cls", sys.cls.set("chat", sys.cls.get("chat")
        .with("closes", 0)
        .with("carrier", sys.net.next)
        .with("onT", if (MODE == "relay" and sys.w.pub != 0 and sys.w.accept)
                     sys.w.pub else 0)))
      .with("room", if (MODE == "relay")
        sys.room.with("sockets", sys.room.sockets.union(Set("chat")))
        else sys.room)
      .with("l", sys.l.with("phase", "opening").with("dials", 0)
        .with("pendingGen", sys.cls.get("chat").gen + 1)),
  }

  action chatBackoffTick = all {
    sys.l.backoff > 0,
    sys' = sys.with("l", sys.l.with("backoff", sys.l.backoff - 1)),
  }

  action chatDialFail = all {
    sys.l.phase == "dialing",
    sys' = sys.with("l", linkRetry.with("dials", 0)),
  }

  // The chat link's own carrier dies (relay socket, or a direct connection the
  // link dialed itself). The sync client is untouched.
  action chatSocketBreaks = all {
    carOf("chat") != 0,
    not(MODE == "direct" and carOf("chat") == sys.w.connCarrier),
    sys' = sys
      .with("cls", sys.cls.set("chat", chatDown))
      .with("net", dropCarriers(Set(carOf("chat"))))
      .with("room", if (MODE == "relay") roomDrop("chat") else sys.room)
      .with("l", linkBackoff),
  }

  // postOpen runs on the UI loop with the generation the connection loop
  // allocated. A stale generation (an older connection) must not report the
  // link online again.
  action chatPostOpenAt(g: int): bool = all {
    sys.l.phase == "opening",
    not(sys.l.closed),
    g >= 0,
    g <= sys.l.pendingGen,
    sys' = if (g == sys.l.pendingGen and sys.l.pendingGen > sys.cls.get("chat").gen)
        sys
          .with("cls", sys.cls.set("chat", sys.cls.get("chat")
            .with("online", true)
            .with("gen", g)))
          .with("l", sys.l.with("phase", "online").with("pendingGen", 0)
            .with("projChat", "").with("projGen", 0))
        else sys.with("l", sys.l.with("staleOpens", sys.l.staleOpens + 1)),
  }

  // The UI loop's postOpen task may carry an older connection's generation.
  action chatPostOpen = all {
    nondet g = 0.to(sys.l.pendingGen).oneOf()
    all { chatPostOpenAt(g) }
  }

  // A user-visible watch change; postWatchReset clears the projection.
  action chatWatch(c: str): bool = all {
    not(sys.l.closed),
    CHAT_IDS.contains(c),
    sys' = sys.with("l", sys.l.with("watch", c).with("projChat", "").with("projGen", 0)),
  }

  action chatUnwatch = all {
    not(sys.l.closed),
    sys.l.watch != "",
    sys' = sys.with("l", sys.l.with("watch", "").with("projChat", "").with("projGen", 0)),
  }

  // The reader goroutine queues one pushed event with the generation of the
  // connection that read it and the chat id the event names.
  action chatEventQueuedAt(g: int, c: str): bool = all {
    not(sys.l.queued),
    g >= 0,
    g <= sys.cls.get("chat").gen,
    CHAT_IDS.contains(c),
    sys' = sys.with("l", sys.l
      .with("queued", true).with("evGen", g).with("evChat", c)),
  }

  // The reader goroutine may deliver an event of any generation it has seen.
  action chatEventQueued = all {
    nondet g = 0.to(sys.cls.get("chat").gen).oneOf()
    nondet c = CHAT_IDS.oneOf()
    all { chatEventQueuedAt(g, c) }
  }

  // handleEvent(gen, ev): the closed check, the generation guard and the
  // chat-id guard decide whether the projection moves.
  def eventMatches: bool =
    not(sys.l.closed)
    and sys.l.evGen == sys.cls.get("chat").gen
    and sys.l.evChat == sys.l.watch
    and sys.l.watch != ""

  action chatEventApply = all {
    sys.l.queued,
    sys' = if (eventMatches)
      sys.with("l", sys.l
        .with("queued", false)
        .with("projChat", sys.l.evChat)
        .with("projGen", sys.l.evGen)
        .with("delivered", sys.l.delivered + 1))
      else sys.with("l", sys.l
        .with("queued", false)
        .with("staleDrops", sys.l.staleDrops + 1)),
  }

  // ------------------------------------------------- per-client operations

  // One Call acquires this Client's own sendMu for the frame write; the wait
  // for the response is bounded by this Client's budget only.
  action requestStart(c: str): bool = all {
    CLIENTS.contains(c),
    isOnline(c),
    not(sys.cls.get(c).sd),
    sys.cls.get(c).req != "inflight",
    if (c == "sync") sys.w.connected else not(sys.l.closed),
    sys' = sys.with("cls", sys.cls.set(c, sys.cls.get(c)
      .with("sd", true).with("req", "inflight").with("elapsed", 0))),
  }

  action requestTick(c: str): bool = all {
    CLIENTS.contains(c),
    sys.cls.get(c).req == "inflight",
    sys.cls.get(c).elapsed < budget(c),
    sys' = sys.with("cls", sys.cls.set(c, sys.cls.get(c)
      .with("elapsed", sys.cls.get(c).elapsed + 1))),
  }

  action requestSucceeds(c: str): bool = all {
    CLIENTS.contains(c),
    sys.cls.get(c).req == "inflight",
    sys.cls.get(c).elapsed < budget(c),
    isOnline(c),
    if (c == "chat") not(sys.l.closed) else true,
    sys' = sys.with("cls", sys.cls.set(c, sys.cls.get(c)
      .with("req", "done").with("sd", false))),
  }

  action requestExpires(c: str): bool = all {
    CLIENTS.contains(c),
    sys.cls.get(c).req == "inflight",
    sys.cls.get(c).elapsed >= budget(c),
    sys' = sys.with("cls", sys.cls.set(c, sys.cls.get(c)
      .with("req", "expired").with("sd", false))),
  }

  // The chat link closes its own logical connection (serve returned, the loop
  // retries, app.closeRemoteChatLink). Closing a stream must not free a
  // connection the sync client still rides: quicClientStream.Close with
  // ownsConn == false cancels that stream only.
  action chatCloseClient = all {
    carOf("chat") != 0,
    sys.cls.get("chat").closes == 0,
    sys' = sys
      .with("cls", sys.cls.set("chat", sys.cls.get("chat")
        .with("online", false).with("carrier", 0).with("onT", 0)
        .with("closes", 1).with("sd", false)
        .with("req", "idle").with("elapsed", 0)))
      .with("net", if (siblingShares("chat")) sys.net else dropCarriers(Set(carOf("chat"))))
      .with("room", if (MODE == "relay") roomDrop("chat") else sys.room)
      .with("l", sys.l.with("phase", "offline").with("dials", 0).with("queued", false)),
  }

  // closeRemoteChatLink / stopRemoteChatLinks: the link forgets its connection
  // and cancels its loop. Nothing may be reported online or delivered after.
  action linkClose = all {
    not(sys.l.closed),
    all {
      sys' = sys
        .with("cls", sys.cls.set("chat", sys.cls.get("chat")
          .with("online", false).with("carrier", 0).with("onT", 0)
          .with("closes", if (carOf("chat") != 0) 1 else sys.cls.get("chat").closes)
          .with("sd", false).with("req", "idle").with("elapsed", 0)))
        .with("net", if (carOf("chat") == 0 or siblingShares("chat"))
          sys.net else dropCarriers(Set(carOf("chat"))))
        .with("room", if (MODE == "relay" and carOf("chat") != 0)
          roomDrop("chat") else sys.room)
        .with("l", sys.l
          .with("closed", true).with("phase", "offline")
          .with("dials", 0).with("backoff", 0).with("queued", false)
          .with("deliveredAtClose", sys.l.delivered)),
    }
  }

  // ------------------------------------------------------- relay room churn

  action roomOtherJoin = all {
    MODE == "relay",
    slotCount < MAX_SLOTS,
    sys' = sys.with("room", sys.room.with("other", sys.room.other + 1)),
  }

  action roomOtherLeave = all {
    MODE == "relay",
    sys.room.other > 0,
    sys' = sys.with("room", sys.room.with("other", sys.room.other - 1)),
  }

  action step = any {
    workerDialStart, workerDialOk, workerDialFail, workerBackoffTick, workerPublish,
    syncSessionFails, transportBreaks, syncSocketBreaks,
    chatOpenShared, chatDialStart, chatDialRefused, chatDialOk, chatDialFail,
    chatBackoffTick,
    chatSocketBreaks, chatPostOpen, chatWatch("chatA"), chatWatch("chatB"),
    chatUnwatch,
    chatEventQueued, chatEventApply,
    requestStart("sync"), requestStart("chat"),
    requestTick("sync"), requestTick("chat"),
    requestSucceeds("sync"), requestSucceeds("chat"),
    requestExpires("sync"), requestExpires("chat"),
    chatCloseClient, linkClose,
    roomOtherJoin, roomOtherLeave,
  }

  // ============================================================ invariants

  // I1 -- one host, at most one live transport; a retired transport is never
  // live again and never receives a new client.
  val I1_SingleLiveTransport = sys.w.live.size() <= 1
  val I1_NoTransportReuse = sys.w.live.intersect(sys.w.retired).size() == 0
  val I1_PublishedIsLive =
    sys.w.pub == 0 or (sys.w.live.contains(sys.w.pub) and sys.w.accept)
  val I1_DirectAttachLive =
    MODE != "direct" or CLIENTS.forall(c =>
      not(isOnline(c)) or sys.cls.get(c).onT == 0 or sys.w.live.contains(sys.cls.get(c).onT))
  val I1_StreamCap = streamsOnPub <= MAX_STREAMS

  // I2 -- each live logical client keeps a live carrier; closing the sibling
  // frees the shared carrier only when nobody rides it any more.
  val I2_LiveCarrier =
    CLIENTS.forall(c => not(isOnline(c)) or sys.net.carriers.contains(carOf(c)))

  // I3 -- no client reports online on a dead transport, the host row only says
  // connected while the sync client is up, and a direct break takes every
  // rider down (the only way back is a fresh dial).
  val I3_HostConnectedImpliesSyncOnline = not(sys.w.connected) or isOnline("sync")
  val I3_ChatOnlineNeedsCarrier = not(isOnline("chat")) or carOf("chat") != 0

  // I4 -- a projection may only come from the current connection generation
  // and the chat this link watches.
  val I4_ProjectionCurrent = sys.l.projChat == "" or sys.l.projGen == sys.cls.get("chat").gen
  val I4_ProjectionWatched = sys.l.projChat == "" or sys.l.projChat == sys.l.watch
  val I4_ProjectionNotFuture = sys.l.projGen <= sys.cls.get("chat").gen

  // I5 -- relay slots: the room never exceeds MAX_DEVICES, our sockets of one
  // link group always cost exactly one slot, and a group with no socket costs
  // none (no leak).
  val I5_SlotCap = slotCount <= MAX_SLOTS
  val I5_GroupOneSlot =
    sys.room.sockets.size() == 0 or slotCount == sys.room.other + 1
  val I5_NoSlotLeak =
    not(sys.room.sockets.size() == 0) or slotCount == sys.room.other
  val I5_SocketsMatchClients =
    MODE != "relay" or sys.room.sockets == CLIENTS.filter(c => carOf(c) != 0)

  // I6 -- a Client is closed at most once, a closed link reports nothing and
  // delivers nothing, and an open client is not already closed.
  val I6_SingleClose = CLIENTS.forall(c => sys.cls.get(c).closes <= 1)
  val I6_LiveClientNotClosed = CLIENTS.forall(c => carOf(c) == 0 or sys.cls.get(c).closes == 0)
  val I6_NoDeliveryAfterClose = not(sys.l.closed) or sys.l.delivered == sys.l.deliveredAtClose
  val I6_LinkClosedOffline = not(sys.l.closed) or (not(isOnline("chat")) and sys.l.phase == "offline")
  val I6_SendLockImpliesInflight =
    CLIENTS.forall(c => not(sys.cls.get(c).sd) or sys.cls.get(c).req == "inflight")

  // I7 -- the send lock, the wait and the budget are per logical client: a
  // request may only be in flight on its own lock, elapsed never passes the
  // budget, and only the budget can expire it.
  val I7_ElapsedWithinBudget = CLIENTS.forall(c => sys.cls.get(c).elapsed <= budget(c))
  val I7_ExpiredOnlyAtBudget =
    CLIENTS.forall(c => sys.cls.get(c).req != "expired" or sys.cls.get(c).elapsed >= budget(c))

  // I8 -- at most one worker dial in flight, no dial while the ladder waits,
  // and at most one chat dial at a time.
  val I8_OneWorkerDial = sys.w.dials <= 1
  val I8_NoDialDuringBackoff = sys.w.phase != "backoff" or sys.w.dials == 0
  val I8_OneChatDial = sys.l.dials <= 1

  // ================================================== expectation probes
  // These are NOT claimed invariants: they state what one would like to be
  // true without reading the mode. Each is expected to fail on one module,
  // which is what the findings in README.md are.
  //
  // A host that shares a transport should still cost one byte transport.
  val Expect_OneCarrier = sys.net.carriers.size() <= 1
  // The sync worker's retire should not tear down a live chat sibling.
  val Expect_SyncRetireKeepsChat = not(sys.w.retireKilledChat)
  // Retiring the shared transport should take both clients offline.
  val Expect_RetireOfflinesBoth = not(sys.w.chatSurvivedRetire)

  // ============================================================= witnesses
  // Reachability witnesses: these make the interesting states of the model
  // explicit, so "no counterexample" is not confused with "nothing happens".
  val w_BothOnline = isOnline("sync") and isOnline("chat")
  val w_SharedOneConn =
    MODE == "direct" and isOnline("sync") and isOnline("chat")
    and carOf("sync") == carOf("chat") and carOf("chat") != 0
  val w_TwoCarriers = sys.net.carriers.size() == 2
  val w_BothInFlight =
    sys.cls.get("sync").req == "inflight" and sys.cls.get("chat").req == "inflight"
  val w_ChatDoneWhileSyncInflight =
    sys.cls.get("chat").req == "done" and sys.cls.get("sync").req == "inflight"
  val w_SyncExpired = sys.cls.get("sync").req == "expired"
  val w_ChatDone = sys.cls.get("chat").req == "done"
  val w_AfterBreakBothOffline =
    not(isOnline("sync")) and not(isOnline("chat"))
    and sys.w.live.size() == 0 and sys.w.retired.size() > 0
  val w_StaleEventDropped = sys.l.staleDrops > 0
  val w_StaleOpenDropped = sys.l.staleOpens > 0
  val w_ProjectionInstalled = sys.l.projChat != ""
  val w_TwoSocketsOneSlot =
    MODE == "relay" and sys.room.sockets.size() == 2
    and slotCount == sys.room.other + 1
  val w_GroupedJoinAtCap =
    MODE == "relay" and sys.room.sockets.size() >= 1
    and sys.room.other + 1 == MAX_SLOTS
  val w_RelayRefused = sys.room.refused > 0
  val w_SyncSurvivesChatClose =
    isOnline("sync") and sys.cls.get("chat").closes == 1 and carOf("sync") != 0
  val w_ChatSurvivedRetire = sys.w.chatSurvivedRetire
  val w_RetireKilledChat = sys.w.retireKilledChat
}

// Deterministic scenarios: reachability proofs for the interesting states.
// `quint test --match=...` runs them; each one is a scripted trace through the
// same actions `step` uses, so it cannot pass by accident.
module DirectShare {
  import TransportSharing(
    MODE = "direct",
    MAX_SLOTS = 3,
    MAX_STREAMS = 2,
    BUDGET_SYNC = 3,
    BUDGET_CHAT = 5,
    MAX_BACKOFF = 8,
  ).*

  // I7: a long sync Call is in flight while the chat link's Call starts and
  // completes on its own stream, its own send lock and its own budget.
  run i7_chatCallCompletesWhileSyncWaits = init
    .then(workerDialStart)
    .then(workerDialOk)
    .then(workerPublish)
    .then(chatOpenShared)
    .then(chatPostOpenAt(1))
    .then(chatWatch("chatA"))
    .then(requestStart("sync"))
    .then(requestTick("sync"))
    .then(requestTick("sync"))
    .then(requestStart("chat"))
    .then(requestTick("chat"))
    .then(requestSucceeds("chat"))
    .then(all {
      assert(isOnline("sync")),
      assert(isOnline("chat")),
      assert(sys.cls.get("sync").req == "inflight"),
      assert(sys.cls.get("chat").req == "done"),
      assert(carOf("sync") == carOf("chat")),
      assert(sys.net.carriers.size() == 1),
      sys' = sys,
    })

  // I8 finding: the chat link dials its own connection while the worker's
  // first dial is still in flight, so the host ends up with two QUIC
  // connections even though it shares one Transport object.
  run i8_launchRaceTwoCarriers = init
    .then(workerDialStart)
    .then(chatDialStart)
    .then(chatDialOk)
    .then(chatPostOpenAt(1))
    .then(workerDialOk)
    .then(workerPublish)
    .then(all {
      assert(isOnline("sync")),
      assert(isOnline("chat")),
      assert(sys.net.carriers.size() == 2),
      assert(carOf("sync") != carOf("chat")),
      sys' = sys,
    })

  // I2 finding: the sync worker retires the shared transport after a session
  // error, which closes the QUIC connection and takes the chat stream with it.
  run i2_syncRetireKillsChat = init
    .then(workerDialStart)
    .then(workerDialOk)
    .then(workerPublish)
    .then(chatOpenShared)
    .then(chatPostOpenAt(1))
    .then(syncSessionFails)
    .then(all {
      assert(not(isOnline("sync"))),
      assert(not(isOnline("chat"))),
      assert(sys.w.retireKilledChat),
      assert(sys.net.carriers.size() == 0),
      sys' = sys,
    })

  // I6/I4: a late postOpen of an older generation is dropped.
  run i6_stalePostOpenDropped = init
    .then(workerDialStart)
    .then(workerDialOk)
    .then(workerPublish)
    .then(chatOpenShared)
    .then(chatPostOpenAt(0))
    .then(all {
      assert(sys.l.staleOpens == 1),
      assert(not(isOnline("chat"))),
      sys' = sys,
    })
}

module RelayShare {
  import TransportSharing(
    MODE = "relay",
    MAX_SLOTS = 3,
    MAX_STREAMS = 2,
    BUDGET_SYNC = 3,
    BUDGET_CHAT = 5,
    MAX_BACKOFF = 8,
  ).*

  // I5: two relay sockets of one link group cost exactly one slot, and the
  // group may join a room that is already full.
  run i5_groupedSocketsOneSlot = init
    .then(roomOtherJoin)
    .then(roomOtherJoin)
    .then(workerDialStart)
    .then(workerDialOk)
    .then(workerPublish)
    .then(chatDialStart)
    .then(chatDialOk)
    .then(chatPostOpenAt(1))
    .then(all {
      assert(sys.room.other == 2),
      assert(sys.room.sockets.size() == 2),
      assert(slotCount == MAX_SLOTS),
      assert(isOnline("sync")),
      assert(isOnline("chat")),
      sys' = sys,
    })

  // I3 finding: retiring the relay transport closes the sync socket only; the
  // chat socket in the same link group keeps its slot and stays online.
  run i3_chatSurvivesSyncSocketBreak = init
    .then(workerDialStart)
    .then(workerDialOk)
    .then(workerPublish)
    .then(chatDialStart)
    .then(chatDialOk)
    .then(chatPostOpenAt(1))
    .then(syncSocketBreaks)
    .then(all {
      assert(not(isOnline("sync"))),
      assert(isOnline("chat")),
      assert(sys.w.chatSurvivedRetire),
      assert(slotCount == 1),
      sys' = sys,
    })

  // I7 for relay: each logical client has its own socket and budget.
  run i7_chatCallCompletesWhileSyncWaits = init
    .then(workerDialStart)
    .then(workerDialOk)
    .then(workerPublish)
    .then(chatDialStart)
    .then(chatDialOk)
    .then(chatPostOpenAt(1))
    .then(chatWatch("chatA"))
    .then(requestStart("sync"))
    .then(requestTick("sync"))
    .then(requestTick("sync"))
    .then(requestStart("chat"))
    .then(requestSucceeds("chat"))
    .then(all {
      assert(sys.cls.get("sync").req == "inflight"),
      assert(sys.cls.get("chat").req == "done"),
      assert(carOf("sync") != carOf("chat")),
      sys' = sys,
    })
}
