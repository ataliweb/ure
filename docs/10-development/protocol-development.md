# Protocol Development & Versioning

Universal Recovery Engine (URE) treats its **wire protocol**, **CLI contract**, **storage layout**, **manifest format**, and **MCP tool surface** as a long-lived public contract (**URE Protocol v1**), independent of any single implementation language.

## What Constitutes a Protocol Change

Any modification to:
- `<storage>` directory layout or chunk naming (`objects/<algo>/<2hex>/<2hex>/<digest>`)
- Canonical Merkle manifest schema (`manifests/<checkpoint_id>.json`) or Ed25519 signature bytes
- Envelope AEAD binary header / AAD derivation
- WAIJ journal state names or transition invariants (`journal/<op_id>.json`)
- CLI exit codes (`0..7`), flags, or `--json` output envelopes
- HTTP REST v1 routes (`/v1/...`), auth headers, or JSON payloads
- MCP tool names or schemas (`ure_*`)

## Governance Process

1. **Draft an ADR** in `docs/13-design/architecture-decisions/ADR-NNN-<slug>.md` explaining context, alternatives, security impact, and migration path.
2. **Preserve Backward Compatibility Within `v1`**:
   - Additive optional JSON fields are permitted in `v1.x`.
   - Removing fields, changing digest inputs, altering exit codes, or breaking Ed25519 canonicalization requires a major protocol bump (`v2`) or explicit hash-algorithm/version field negotiation.
3. **Update All Canonical Specifications Together**:
   - [`docs/13-design/protocol-specification.md`](../13-design/protocol-specification.md)
   - [`docs/13-design/checkpoint-format.md`](../13-design/checkpoint-format.md)
   - [`docs/13-design/manifest-format.md`](../13-design/manifest-format.md)
   - [`docs/13-design/recovery-state-machine.md`](../13-design/recovery-state-machine.md)
   - [`docs/11-reference/api-reference.md`](../11-reference/api-reference.md) and [`cli-reference.md`](../11-reference/cli-reference.md)
4. **Add Cross-Engine Conformance Vectors**: Store golden test vectors (canonical manifest JSON, expected `sha256` and `blake2b-256` roots, Ed25519 signature fixtures, AEAD test vectors) so future secondary engines (e.g., Rust) can prove byte-for-byte interoperability.
