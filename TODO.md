# gonetdicom TODO

Working notes for *gonetdicom*. The public overview lives in [README.md](README.md);
this file tracks deferred work.

## Status

v0.25.0, on [godicom](https://github.com/godicom-dev/godicom) `v0.43.0`:
DIMSE (association, C-ECHO / C-STORE / C-FIND / C-MOVE / C-GET / C-CANCEL,
DIMSE-N including meta SOP Class selection (`MetaSOPClassUID`, so Basic Print
Management negotiates the print management meta SOP Class while its commands
name the concrete SOP Classes), role selection, user identity, asynchronous
operations window, SOP
Class extended and common extended negotiation, storage commitment), streamed
inbound datasets and streamed handler results, admission control, the SOP Class
service class table with the statuses each may answer, per-service presentation
contexts (`BuildContext`, `Contexts`, `ServiceClass.Contexts`, and the curated
`StorageSOPClasses` / `MediaStorageSOPClasses`), Query/Retrieve identifier
validation, and DICOMweb (WADO-RS including frames, rendered at instance /
series / study level, and bulkdata, STOW-RS, QIDO-RS with the parameters about
the answer — `limit`, `offset`, `fuzzymatching`, `includefield` — the
Non-Patient Instance Service, and the top-level Search targets).

Where this stands against `pynetdicom/` is tracked in [PARITY.md](PARITY.md),
which lists the covered, partial and deliberately out-of-scope behaviour groups
rather than a raw test count.

## Principles

- Prefer protocol behaviour and golden fixtures from the `pynetdicom/` submodule
  (and DICOM PS3.x). Do not reinvent DIMSE semantics.
- Call godicom for Dataset / pixel / JSON work. If godicom is blocking, fix
  godicom first — do not work around missing APIs here.
- Prefer named constants (`status`, godicom `tag` / `uid`) over bare hex.
- Where behaviour is equivalent, use Go strengths (goroutines, fan-out
  associations, streaming I/O) instead of mirroring a single-threaded pace.

## Deferred (need a concrete use case)

- Full SCP framework parity with pynetdicom
- DICOM WebSockets
- Retrieval Capabilities (PS3.18 8.9), which no DICOMweb implementation in Go
  has and pynetdicom does not implement either
- Production origin-server auth and persistence backends
- A multi-PACS soak matrix in CI. `TestRetrieveSoak` soaks one association
  against this module's own SCP; it cannot tell us what a second archive's
  timing does to the same loop

## Decided

- The association handle inside an SCP handler is not going to be an
  `*Association`. Identity is the context's `AssocInfo`; initiation stays with
  the two named paths (C-GET's `StoreRequest` items and the
  `*EventReportRequest` return of `NActionHandler`), and a general handle
  returns only with an asynchronous-operations implementation. See
  [ADR 0003](docs/adr/0003-scp-handler-association.md), which also records the
  shape a third-party initiation would get.

## See also

- [README.md](README.md)
- [CHANGELOG.md](CHANGELOG.md)
- [docs/adr/](docs/adr/)
