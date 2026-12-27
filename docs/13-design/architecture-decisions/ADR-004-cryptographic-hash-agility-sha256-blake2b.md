# ADR-004: Cryptographic Hash Agility (`sha256` and `blake2b-256`)

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Hardcoding a single unlabeled hash digest format into manifests and CAS directory paths makes long-lived backup systems brittle when regulatory rules require SHA-2 (`sha256`), when CPUs lack SHA-NI extensions (favoring `blake2b-256`), or when future cryptographic research necessitates migrating to a successor algorithm.

## Decision

Enforce **Cryptographic Hash Agility** from Protocol v1 day one:

1. **Self-Describing Prefixed Digests**: Every digest carries its algorithm prefix (`sha256:<64-hex>` or `blake2b-256:<64-hex>`).
2. **Algorithm-Namespaced Object Paths**: CAS chunks reside under `<storage>/objects/<algo>/<2hex>/<2hex>/<digest>`, guaranteeing zero path collision across algorithms.
3. **Supported v1 Algorithms**:
   - `sha256` (**default**): Broad FIPS/compliance ecosystem compatibility and hardware SHA-NI / ARMv8 Crypto acceleration.
   - `blake2b-256`: High software throughput on CPUs lacking SHA-NI extensions while providing 256-bit security margins.
4. **Explicit Workspace Selection**: Set once at `ure init --hash sha256|blake2b-256` and recorded in both `config.json` and every manifest's `hash_algo` field.

## Alternatives Considered

- **SHA-256 only (unprefixed hex)**: Rejected—blocks frictionless future hash migration and lacks explicit self-description in forensic logs.
- **MD5 / SHA-1**: Rejected outright due to broken collision resistance.
- **BLAKE3 as sole default**: Deferred from v1 baseline to minimize third-party primitive surface while retaining standard library `crypto/sha256` and `golang.org/x/crypto/blake2b` (candidates for future protocol revisions).

## Consequences

### Positive
- Clean compliance posture (`sha256` default) with fast software option (`blake2b-256`).
- Zero ambiguity during audits, verification, or future algorithm transitions.

### Negative
- Slightly longer JSON digest strings (prefix adds 7–12 bytes per digest).
- Cross-algorithm deduplication between two workspaces using different `--hash` algorithms does not occur.
