## Summary

<!-- Briefly describe what this pull request changes and why. -->

## Related Issue(s)

Closes #

## Checklist

- [ ] Changes stay strictly within the documented URE v1 protocol / CLI / REST / MCP contract (or update `docs/13-design/protocol-specification.md` and an ADR).
- [ ] Security impact reviewed (no secret logging, path traversal/symlink escape protection preserved, no execution of restored data).
- [ ] Automated tests added/updated and executed locally:
  - [ ] `go vet ./...` & `go test ./...` (if Go core changed)
  - [ ] `py -m unittest discover -s sdks/python/tests` (if Python SDK changed)
  - [ ] `node --test sdks/typescript/tests/sdk.test.mjs` (if TypeScript SDK changed)
  - [ ] `php -l` / PHPUnit (if PHP SDK changed)
- [ ] Documentation updated in English (`docs/`) and Turkish (`docs/tr/`) where user-facing behavior changed.
- [ ] Commit history is clean and contains no credentials, `.ure/` state, or generated artifacts.

## Verification Notes

<!-- Paste exact commands and summary results from test execution. -->
