# 3. The SCP handler's view of the association: information, plus two named initiations

- Status: accepted
- Date: 2026-12-13
- Implemented: the information half already exists — `ae.AssocInfo` and
  `ae.AssocFromContext` carry the peer identity and the presentation context to
  every handler. The initiation half is `GetPlan` / `StoreRequest` for C-GET and
  the `*EventReportRequest` return of `NActionHandler`. This ADR fixes the
  boundary; it does not add a general association handle.

## The question

pynetdicom puts a live `Association` on every event as `event.assoc`. A handler
can call `event.assoc.send_c_store(...)`, `send_n_event_report(...)`,
`send_c_find(...)`, or release the association, all from inside the handler.
`TODO.md` listed "the association handle inside an SCP handler" as an absence
and said it needed an ADR rather than a signature. This is that ADR: is a
handle needed, and what shape can this package's association loop support?

## What the reference does

Each pynetdicom association is served by a thread, and handlers run in it. The
`Association` owns a DIMSE state machine (`event.Set`) and a reader; a handler
that blocks on `send_c_store` re-enters the state machine and waits for the
C-STORE-RSP while the same thread keeps the socket coherent. The two places
pynetdicom's own service classes use it are:

- **C-GET**: the generator calls `event.assoc.send_c_store(...)` and yields; the
  framework tallies the yielded status. `TODO.md` and ADR 0002 already record
  that the counts there are the handler's claim, not a measurement.
- **Storage Commitment**: the N-ACTION handler calls
  `event.assoc.send_n_event_report(...)` on the same association.

Both are "send one request while the peer is waiting for the response to the
request this handler is serving". Nothing in pynetdicom's own classes uses the
handle to run a *second* conversation, release the association, or act after
the handler returns.

## The constraint on our side

- One goroutine per association. `handleAssociation` reads, dispatches
  (`scpHandleMessage`) and writes on the same goroutine; there is no write
  mutex because there is no second writer.
- One shared reader, `assocReader`. C-GET already performs a handler-initiated
  request inline: `scpPerformGetStore` writes a C-STORE-RQ and reads whatever
  arrives next through `r.message`, expecting a C-STORE-RSP or a C-CANCEL for
  the retrieval. `scpSendEventReport` does the same for N-EVENT-REPORT. So the
  capability exists today; what is missing is a name that handlers can reach
  it by.
- The peer has nothing else in flight only under RW=1. `ServerConfig`
  advertises 1/1 when it answers an Asynchronous Operations Window unless
  `AsyncOperationsWindow` is set to something larger, and that setting is
  documented as "the value describes the window the peer may use, not a
  scheduler this package implements". A peer that honours RW>1 may pipeline a
  second request, and a handler-initiated inline read would then consume that
  request where it expected a response.
- Association identity is already in the context: `AssocInfo` carries the
  calling and called AE titles, the remote address, the peer's implementation
  identification, the presentation-context ID, abstract syntax and negotiated
  transfer syntax, and the async-ops window. "A handler that wants to know who
  is asking" — the first half of the TODO line — is solved and needs no handle.

## Decision

1. **No `*Association`, and no object that owns the socket, is handed to a
   handler.** The `Association` type owns the reader, the operation table and
   `Release`; handing it over hands over the state machine the SCP loop is
   already running, and two entry points into one socket is the race ADR 0001
   and the single-reader design exist to prevent.

2. **Identity stays a context value.** `AssocFromContext` is the whole answer
   to "who is asking"; no handler signature changes for it.

3. **Initiation is a named capability per use, not a general channel.** The
   two protocol shapes that need it have their own APIs, and they stay:
   `GetPlan` items of type `StoreRequest` for C-GET, and the
   `*EventReportRequest` return of `NActionHandler` for Storage Commitment.
   Both are written by the association goroutine, which is what keeps them
   safe, and both leave the SCP in charge of what the wire says (the counts in
   a C-GET-RSP, the status of the report).

4. **A `Peer` value is the recorded shape for a third-party initiation, and is
   not built until a consumer exists.** If a service class needs another
   operation, the smallest API this loop can support is a context value with
   two methods — `CStore(ctx, StoreRequest)` and
   `NEventReport(ctx, EventReportRequest)` — that run on the association
   goroutine, are valid only for the duration of the handler call, and are
   refused (not queued) when the association is going away. It must satisfy
   the same precondition as the built-in paths: the peer is waiting for this
   handler's response, which is true under RW=1 and not otherwise. It is not
   added now because no consumer exists to test it against, which is the
   package's rule for new surface — `PARITY.md`'s "next cuts" list has carried
   the same rule since the start.

5. **Report-back after the handler returns is a new association, not this
   one.** `EventReportRequest.AsyncDestination` already opens a second
   association for a storage-commitment report, and the handler can do the
   same with `ae.Dial`. Both depend on the remote AE, not on requestor
   cooperation, and neither requires the SCP loop to become a scheduler.

6. **RW>1 and handler-initiated requests do not mix.** A server that sets
   `AsyncOperationsWindow` above 1/1 must not use the inline initiation paths
   (or must keep the peer from pipelining by contract); the C-GET store read
   treats whatever arrives next as its response. This is a property of the
   loop, and the ADR records it rather than pretending the two features
   compose.

## Consequences

- A handler cannot issue arbitrary DIMSE on the accepted association. A
  service class that needs to must first show that the protocol leaves the
  peer waiting, then get a named path with a test — the same bar C-GET and
  Storage Commitment met.
- No concurrency promise beyond what the loop delivers. The async window's
  1/1 default is not a limitation to work around; it is the contract the
  reader is written to.
- `PARITY.md`'s "association handle" row stays as an absence but stops being
  an unexamined gap: it names this decision, and `TODO.md` no longer carries
  it as deferred work.
- Reopening requires an asynchronous-operations implementation: a write
  serializer, a demultiplexer that routes responses to their initiator, and a
  reader that can hand a request to the loop while a handler waits. That is a
  larger change than a signature, and it needs its own ADR.

## Alternatives considered

- **Hand the `*Association` to handlers.** Rejected: it exposes `Release`,
  `Abort`, the operation table and the reader; a handler that calls any of
  them while the loop is still serving the request is a race, and one that
  calls none of them has gained only the identity already in the context.
- **Build `Peer` now.** Rejected for the moment: no consumer, and an API
  shaped by a hypothetical cannot be tested against a protocol shape. The
  precondition above is the part worth writing down now.
- **Document only, with no decision.** Rejected: the TODO asked for a
  decision, and the next person to hit the absence should not have to
  re-derive why the loop is single-writer.
