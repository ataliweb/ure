# Glossary

Canonical definitions for terminology used across Universal Recovery Engine (URE) documentation, code, and protocol specifications.

- **AAD (Associated Data)**: Additional authenticated, non-encrypted context (object ID and object type) bound into AEAD encryption tags so ciphertext swapping between objects fails verification.
- **AEAD (Authenticated Encryption with Associated Data)**: Cipher construction providing both confidentiality and tamper detection simultaneously (`AES-256-GCM`, `XChaCha20-Poly1305`).
- **Argon2id**: Memory-hard password-based key derivation function (KDF) used to derive a 256-bit KEK from `URE_PASSPHRASE`.
- **Audit Ledger (`audit_log`)**: Append-only table in `metadata.db` where each row commits `SHA256(seq || timestamp || action || prev_hash || payload)`, verifiable with `ure audit verify`.
- **Blast Radius**: Quantitative scope of change caused by a deployment, recovery, or autonomous AI agent run (added/modified/deleted files, matched deny/immutable globs, entropy delta).
- **CAS (Content-Addressed Storage)**: Immutable object storage under `<storage>/objects/<algo>/<2hex>/<2hex>/<digest>` indexed by cryptographic digest.
- **Checkpoint**: Immutable, point-in-time sealed snapshot capturing registered resources as a canonical Merkle manifest and deduplicated CAS chunks.
- **Compensating Transaction (Compensation)**: Idempotent semantic undo action (`http`, `file_delete`, `sql`) registered inside a Saga transaction and executed in reverse (LIFO) order on `tx abort`.
- **DEK (Data Encryption Key)**: Random per-object 256-bit symmetric key that encrypts an individual CAS chunk payload and is itself wrapped by the KEK.
- **Envelope Encryption**: Two-tier encryption scheme where an external KEK wraps unique per-object DEKs stored inside object headers.
- **FastCDC**: Gear-hash rolling Content-Defined Chunking (`16 KiB`–`256 KiB`, avg `64 KiB`) that resists byte-shift misalignment and maximizes deduplication on large files.
- **Health Evaluator**: Post-swap verification stage running operator-configured probes (`http`, `tcp`, `sqlite`); failure automatically triggers rollback and exit code `6`.
- **KEK (Key Encryption Key)**: External 256-bit key derived from `URE_PASSPHRASE` or loaded from `URE_MASTER_KEY_FILE`, never stored inside `<storage>/objects/`.
- **Mark-and-Sweep GC (`ure gc`)**: Safe CAS reclamation that marks every chunk referenced by surviving manifests and active WAIJ journals before sweeping unreferenced blobs.
- **MCP (Model Context Protocol)**: JSON-RPC 2.0 over stdio tool interface (`ure mcp serve`) exposing deterministic URE operations to AI agents and IDEs.
- **Merkle Manifest**: Canonical sorted JSON file (`manifests/<checkpoint_id>.json`) mapping resource entries and chunk digests to a single root hash.
- **Pre-Recovery Safety Checkpoint**: Baseline checkpoint (`pre_recovery_checkpoint_id`) captured and pinned in the WAIJ journal prior to swapping live targets so failed probes or crashed swaps revert cleanly.
- **Rehearsal (`ure recovery rehearsal`)**: Zero-touch isolated sandbox restore validating integrity, decryption, optional DB health probes, and empirical RTO without modifying live paths.
- **RPO (Recovery Point Objective)**: Maximum acceptable age of data loss (elapsed time since last verified checkpoint).
- **RTO (Recovery Time Objective)**: Maximum acceptable duration to restore verified operational state.
- **Saga Transaction**: Mutable recovery scope (`tx begin` -> `tx compensate` -> `tx commit` | `tx abort`) combining local checkpoint rollback with ordered external compensations.
- **Shannon Entropy (`H` / `ΔH`)**: Measure of byte randomness (`0.0..8.0` bits/byte); sudden upward spikes (`ΔH`) indicate potential ransomware encryption or binary corruption.
- **WAIJ (Write-Ahead Intent Journal)**: Durable JSON record (`journal/<op_id>.json`) capturing every state transition of the 12-state recovery orchestrator before mutating live targets.
- **WORM (Write-Once-Read-Many)**: Immutability retention lock (`--worm-hours`) blocking checkpoint deletion until expiration (exit code `5`, `ERR_WORM_LOCKED`).
- **Zero-CGO**: Go build mode (`CGO_ENABLED=0`) producing static native binaries with zero dependency on external C/C++ compilers or shared libraries.
