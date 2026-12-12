# Durable offline job sessions

This package does not enable a production execution mode by itself. The caller must
validate the operator's disabled-by-default runtime policy, authenticated execution
claim, controller binding, runtime-binding digest, approved image/resources, and
supported shell-only pipeline before allocating a session. A non-root caller with
access to the rootful containerd socket still holds effectively root-equivalent
host privilege; this package does not isolate the host from that trusted caller.
Job containers must not receive the socket or Agent configuration/state roots.

## Lifecycle

1. Open a `Controller` with an exact `DurableBackend` and separate, existing, private
   journal/workspace roots. Both roots must be absolute, symlink-free, owned by the
   Agent UID, and mode `0700`; their ancestors must be trusted. A journal is bound
   permanently to the controller identity, Agent identity, workspace root, and
   containerd namespace, and held with an exclusive process lock.
2. Inspect `Recoveries()`. Opening validates all records and resource ownership
   before the first removal, then removes only the exact recorded owned resources.
   Every interrupted claim becomes a cleanup-complete tombstone. `Ready()` stays
   false and allocation remains blocked until the caller reconciles authoritative
   business outcomes and calls `AcknowledgeCompletion` for each original claim.
   Cleanup completion never means a job succeeded, and recovery never starts or
   reruns a shell command.
3. `Allocate` records controller/Agent/pipeline/job/claim/runtime-binding identities,
   the namespace/container/snapshotter identity, and workspace identity. The runtime
   owner digest binds all of these fields. The complete runtime intent is durably
   written before `Create`; allocation creates only a private workspace. Journal
   records do not contain image credentials, commands, environment, input data,
   output, or execution results.
4. Stage trusted source and input artifacts in `Session.Workspace()` from the host.
   Then call `Start`. Durable sessions require an explicit canonical nonzero
   `UID:GID`; the production adapter must additionally require it to match the
   Agent's actual unprivileged UID/GID. No ownership changes are performed here.
5. Execute explicit shell/run steps through the normal executor manager so its
   logging, redaction, cancellation, and event behavior remains in effect. Commands
   run only in `/workspace`; there is no host-shell fallback. Steps are serialized.
6. Call `Seal` before any host-side output artifact traversal. It cancels and waits
   for an active step, then asks the runtime to kill and verify all container
   processes have stopped. Success preserves the workspace and disallows further
   execution. If sealing fails, do not read/upload output artifacts.
7. Perform the trusted host-side artifact operation, then call `Close`. Close removes
   the exact owned runtime resources before deleting the recorded workspace. Cleanup
   uses a bounded context independent of caller cancellation. Failures preserve the
   journal and workspace, block new allocation, and can be retried when ownership
   remains unambiguous.
8. After durable authoritative terminal evidence exists, call
   `AcknowledgeCompletion(originalClaimID)` to delete the cleanup tombstone. Never
   acknowledge solely because Close succeeded. This protects the interval between
   cleanup, terminal delivery, and acknowledgement. The control plane still owns
   deduplication after a tombstone has been acknowledged.

`Controller.Close` releases journal ownership only after every live session has
been closed. It can retain terminal tombstones for subsequent startup recovery.
It does not silently abandon a session whose cleanup failed.

## Fail-closed storage

Journal documents have a bounded canonical encoding and SHA-256 corruption
checksum. Writes use a new exclusive `0600` staging file, file fsync, atomic rename,
and directory fsync. Workspace directory creation/removal is also directory-synced.
Record count and size are bounded. Records, lock files, directory ownership,
permissions, hardlinks, symlinks, and workspace device/inode identity are checked.
The checksum is a corruption detector, not authentication against the trusted UID.

Unknown or interrupted staging files, invalid/corrupt records, foreign ownership,
namespace/binding mismatch, quota overflow, changed workspace identity, runtime
identity conflicts, or unresolved cleanup prevent readiness and retain evidence.
A live session can still stop its exactly owned processes using its immutable
in-memory identity when journal persistence or workspace validation fails. After
startup has validated every journal/runtime identity, later recovery failures also
attempt stop-only cleanup. Neither path deletes uncertain files, acknowledges an
outcome, or admits artifact reads. Corrupt startup identity records or foreign
runtime ownership cannot authorize even a stop operation.
There is no namespace-wide cleanup, resource-name guessing, auto-delete of unknown
files, or automatic execution retry. If a process crashes between workspace mkdir
and persisting its device/inode, startup deliberately requires operator review
rather than assuming that the unbound directory is safe to delete. Interrupted
journal staging is likewise retained for operator review.

This is a trusted-host execution/recovery foundation. It is not a claim of safe
hostile multi-tenancy or protection against a malicious local administrator or a
host process running with the same UID. Shell/tool writes may alter the contents of
the mounted workspace; callers must retain their existing artifact path validation.

## Compatibility and verification

`NewSession` remains the legacy standalone, auto-start, non-durable helper used by
existing tests. New production wiring must use `OpenController` and `Allocate`.
Legacy `Seal` removes the runtime via the original backend contract while retaining
the workspace. A legacy session cannot be migrated into a durable controller.

The ordinary tests use an injected runtime; they cover phase-boundary recovery,
exclusive ownership, tombstones, exact cleanup, no rerun, sealing/cancellation,
quotas, corrupt and linked files, workspace replacement, and journal write/sync/
rename failures. They do not constitute real-containerd acceptance. The separately authorized hosted runtime stage passed; it is distinct from these
injected tests. The independent gate-enabled production-entry stage also passed in hosted test binaries.

### Durable runtime acceptance harness (hosted implementation and ordinary-entry passes)

[Run 38508866022](https://github.com/arcentrix/arcentra/actions/runs/38508866022)
passed both durable tests, including `TestDurableControllerActiveRecoveryContainerdAcceptance`:
a separate Agent test process exits while its container/background writer is still
live, then a new client recovers the exact journaled resources. Foreign ownership
and workspaces remain untouched. The same hosted suite passed the complete
Process/message-queue/Agent/MySQL/S3 job and clean FIFO/runtime cleanup. Exact PR head:
`e7132be275c144a2eadc03b61e3c4f16dd302c4e`; tested merge:
`12e6cd81e2ca6f79bb5967f457aa6b3f377b1a9d`.

The compiled production gate was false in that run. Independent gate-enabled
[run 38512588313](https://github.com/arcentrix/arcentra/actions/runs/38512588313) passed the same five runtime tests; its integrated whole-job path used normal
production configuration and actual `NewProcess`/`StartWorker` constructors, with
a clean cleanup receipt.
Exact PR head: `69baaebef85e1f161d4ea2298e6e180e1c56aa8c`; tested merge:
`1d2e29030741963897b7056c7d15249f2637d757`. These are hosted test-binary results, not
packaged-service or release-OCI startup certification. Operator policies remain
disabled by default. See [the evidence and operator guide](../../../docs/offline-runtime-acceptance.md)
for the exact verified scope and the independent release/deployment limitations.

`TestDurableControllerContainerdAcceptance` is separately build-tagged and requires
`ARCENTRA_DURABLE_SESSION_ACCEPTANCE=1` in addition to explicit authorization. It
requires Linux, cgroup v2, a nonzero Agent UID/GID, an already provisioned daemon,
and these explicit operator settings:

- `ARCENTRA_CONTAINERD_SOCKET`: the isolated authorized Unix socket
- `ARCENTRA_CONTAINERD_RUNC_ROOT`: explicit daemon-side runc state root
- `ARCENTRA_CONTAINERD_FIFO_DIR`: separate pre-existing private Agent-owned mode-0700 IO root
- `ARCENTRA_SANDBOX_TEST_IMAGE`: approved Alpine-compatible `image@sha256:...`
- `ARCENTRA_DURABLE_SESSION_NAMESPACE`: dedicated
  `arcentra-durable-acceptance-*` namespace
- `ARCENTRA_DURABLE_SESSION_JOURNAL_ROOT`: existing private journal directory
- `ARCENTRA_DURABLE_SESSION_WORKSPACE_ROOT`: existing separate private workspace root

It exercises staged input, start, shell execution, a background writer that survives
the foreground step, Seal stopping that writer, host artifact reads, Close, and a
new client/controller reopening the exact pending terminal tombstone. A separately
owned bounded foreign resource must remain running through this recovery. Cleanup
uses exact refs only; failure evidence and the successful terminal tombstone are
retained. The harness has no authoritative control-plane outcome, so it deliberately
does not acknowledge that tombstone or make the journal reusable by inventing one.
A fresh explicitly approved root pair is required for another clean acceptance run
unless an operator reconciles the retained evidence.

Compile-only verification does not connect to containerd or run either acceptance
suite:

```
go test -tags sandbox_acceptance -run '^$' ./internal/agent/sandboxexec
```

Do not run the tagged test, provision its daemon, change host permissions, use sudo,
or install runtime software merely because the test compiles. Those remain a
separate authorized acceptance stage. Follow the existing hosted harness; a passing
implementation or ordinary-entry test does not automatically opt in a deployment
or certify its packaged services, release OCI images or destination infrastructure.

### Bounded whole-job generation journals

Retry-aware callers retain the original JobRun execution claim. Before the first
admission RPC they persist its exact canonical request with
`RecordGenerationIntent`; an `admission-<UUID>.json` document contains only that
identity and request, never fabricated runtime resources. The exact controller
response is persisted with `RecordGenerationAdmission` before
`AllocateGeneration`. Initial preparation-only admission permits allocation and
trusted input staging; it does not replace the controller's pinned-input and
step-RUNNING checks. An inspection response is retained separately and cannot
become runnable by changing its authority flags.

Each admitted generation receives a distinct controller-issued runtime claim
UUID, container/snapshot identity, owner digest and workspace. Generation
session documents use version 2. Existing non-retry version-1 documents retain
their original canonical encoding and ownership digest; they cannot be promoted
into generation records. Mixed, downgraded, missing or contradictory ownership
evidence fails closed before cleanup and is not silently rewritten.

After `Close`, `CleanupReceipt` independently verifies that the exact owned task,
container, snapshot and workspace are absent. The durable receipt contains
resource names, namespace, snapshotter, owner digest, workspace device/inode and
original/generation identities. The backend does not create an independent lease,
so the receipt does not invent lease cleanup evidence. A successor transition
must contain that exact receipt. Its request is persisted before the advance RPC,
and its exact response before allocating any new workspace. Only the consecutive
successor of a completely closed generation can allocate; duplicate, stale,
changed-binding and simultaneously live generations are rejected.

Intermediate acknowledgements retain all admission, cleanup and response evidence.
Only the real authoritative final job ACK permits `AcknowledgeCompletion` to remove
all generations under the original claim. Final-ACK markers make an interrupted
multi-record deletion recoverable without inventing another business result.
Startup always cleans/replays or blocks for explicit reconciliation. An
admitted-but-unallocated generation is never executed automatically, including
crashes before or after the first admission RPC. A pending handoff blocks readiness.

Injected ordinary tests cover these lifecycle and persistence boundaries. They do
not establish real-container retry acceptance or enable an operator retry policy.

### Live-only failed-step journal adapter (default off)

`AllocateStepRetryGeneration` accepts only generation 1 and a complete canonical
failed-step retry plan whose digest matches that generation. It reserves all
preallocated attempt slots against the shared journal quota before any shell
runs. Each attempt has its own bounded `step-<UUID>.json` audit document; a
version-3 session document contains only its fixed resource identity, a fresh
session-incarnation nonce, reservation count and current audit reference. No
whole-job ledger is accumulated in a single 16-KiB record. Existing version-1 and
version-2 encodings and ownership digests remain unchanged.

The initial intent precedes CAS, the exact immutable admission precedes execution,
and durable one-use consumption precedes every Exec or Resume. Denied responses
are retained separately as nonexecutable observations. Attempt audits remain until
exact cleanup and the authoritative final job ACK. Partial writes and failed
cleanup retain evidence and fail closed. Every startup phase, including admitted
and consumed attempts, is cleanup-only: no live proof is serialized, reconstructed
or installed from the journal. Whole-job generation advance and the ordinary
`Session.Execute` entry point cannot bypass a live step-bound session.

Retries keep the original workspace, writable rootfs, tmpfs, snapshot and running
init. Earlier successful commands are not replayed, and a failed command's partial
file changes are retained. This is not rollback or checkpoint restoration. A live
or zombie descendant makes continuation unavailable; terminal cleanup may stop it,
but stopping it does not turn the refusal into successful nondestructive retry.

`CreateLiveSession` and `Start` remain separated by the durable creating, created
and starting phases. Runtime checks bind the one-use failed boundary to the exact
resource and original init. Workspace device/inode, private root ownership and
runtime IO identity are rechecked before effects. A Resume error or lost ACK never
replays Resume. Cancellation and drain cancel the active execution context; fresh
local gates check those signals and admission validity after durable writes and
again inside the runtime's Resume/Exec boundaries. The admission expiry is a start
window, not an extra timeout for an already-running command or artifact transfer.
The original job deadline is captured once at allocation; a command's shorter
step timeout does not become the retry boundary's lifetime.

`Seal` remains final-only and destructive. Trusted artifact execution is wrapped
in the same one-use, cancellation and post-write validity gate. Once sealed, only
exact attempt-1 upload steps in the original immutable plan may be admitted or
consumed; shell execution, changed definitions, drain and permanent refusal remain
blocked. This permits multiple final uploads without reopening the runtime.

The ordinary tests exercise injected journal write/sync/rename failures, all
startup and step-handoff recovery phases, quota reservations, unchanged failed
mutations, one-use consumption, lost Resume ACK, delayed/expired or changed
admissions, root/workspace/runtime-IO changes, denied observations, drain and
plan-bound sealed uploads. These tests use injected runtime boundaries. They are
not real containerd, authenticated controller or MySQL acceptance. The feature
must remain independently default-off until the separately authorized complete
acceptance suite has passed.
