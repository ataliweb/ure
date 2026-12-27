# CI/CD Integration

URE slots directly into GitHub Actions, GitLab CI, Jenkins, and self-hosted deployment runners as a deterministic **pre-deploy checkpoint, integrity verification, rehearsal, and automated rollback gate**.

## Core CI/CD Pattern

1. **Snapshot** current live state (`ure checkpoint create --label ... --sign-key ... --json`).
2. **Verify** Merkle integrity & signature (`ure checkpoint verify <id>`).
3. **Rehearse** restoration in isolation (`ure recovery rehearsal <id>`).
4. **Deploy** the new release.
5. **Probe** runtime readiness; on failure, execute `ure recovery execute <id> --approve --health-http ...`.
6. **Audit** (`ure audit verify`) and archive `audit.jsonl` as a pipeline artifact.

## GitHub Actions Deployment Job Example

```yaml
name: Safe Production Deploy

on:
  workflow_dispatch:

concurrency:
  group: prod-deploy
  cancel-in-progress: false

jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - name: Checkout repository
        uses: actions/checkout@v4

      - name: Verify pre-installed URE binary
        run: ure version --json

      - name: Create signed pre-deploy checkpoint
        id: chk
        env:
          URE_STORAGE: /srv/app/.ure
          URE_PASSPHRASE: "${{ secrets.URE_PASSPHRASE }}"
        run: |
          out="$(ure checkpoint create \
            --label "pre-deploy-${GITHUB_SHA}" \
            --tag commit="${GITHUB_SHA}" \
            --sign-key /etc/ure/ed25519.key \
            --worm-hours 24 \
            --json)"
          chk_id="$(echo "${out}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
          echo "id=${chk_id}" >> "${GITHUB_OUTPUT}"

      - name: Verify & rehearse checkpoint before deployment
        env:
          URE_STORAGE: /srv/app/.ure
          URE_PASSPHRASE: "${{ secrets.URE_PASSPHRASE }}"
        run: |
          ure checkpoint verify "${{ steps.chk.outputs.id }}" --pub-key /etc/ure/ed25519.pub
          ure recovery rehearsal "${{ steps.chk.outputs.id }}"

      - name: Execute deployment
        id: deploy
        run: ./scripts/deploy.sh

      - name: Roll back automatically on failure
        if: failure()
        env:
          URE_STORAGE: /srv/app/.ure
          URE_PASSPHRASE: "${{ secrets.URE_PASSPHRASE }}"
        run: |
          ure recovery execute "${{ steps.chk.outputs.id }}" \
            --approve \
            --health-http http://127.0.0.1:8080/health

      - name: Verify & upload audit ledger
        if: always()
        env:
          URE_STORAGE: /srv/app/.ure
        run: |
          ure audit verify
          ure audit export --out audit-${{ github.run_id }}.jsonl

      - uses: actions/upload-artifact@v4
        if: always()
        with:
          name: ure-audit-${{ github.run_id }}
          path: audit-${{ github.run_id }}.jsonl
```

## Handling Exit Codes in Pipelines

| Exit Code | Meaning | Recommended CI Behavior |
| --- | --- | --- |
| `0` | Success | Proceed to next stage |
| `4` | Integrity / signature / decryption error | **Fail hard**, block deploy, page security/on-call |
| `5` | Policy block / approval missing / WORM lock | Fail stage and require explicit manual approval job |
| `6` | Health probe failed; auto-rollback executed | Mark deploy failed, link rollback operation from `ure history` |
| `7` | Lock contention (`workspace.lock`) | Prevent concurrent jobs via `concurrency:` group |

## Secret Hygiene in CI

- Store `URE_PASSPHRASE`, `URE_API_TOKEN`, and signing keys in protected CI secrets with environment approval rules.
- Never run `set -x` around commands exporting secret variables.
- Prefer publishing `ed25519.pub` separately from the private signing key runner.

## See Also

- [CLI Automation](../05-cli/automation.md)
- [Failed Deployment Example](../12-examples/failed-deployment.md)
