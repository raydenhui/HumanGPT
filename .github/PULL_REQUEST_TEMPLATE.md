## Summary

<!-- What changed and why. Link related issues (e.g. Closes #123 or Refs #123). -->

## Verification

- [ ] `make lint` passes (`gofmt -l cmd internal` empty and `go vet ./...`)
- [ ] `make test` passes (`go test -race -count=1 ./...`)
- [ ] `make test-compat` passes against a built binary
- [ ] `make test-install` passes (if `install.sh` or packaging changed)

## Checklist (check what applies)

- [ ] Added or updated Go unit/integration/compat tests for testable logic
- [ ] Raised `MINIMUM_GO_TESTS` / `MINIMUM_COMPAT_TESTS` in `.github/workflows/ci.yml` if tests were added
- [ ] Updated `README.md` and the doc in `docs/` that owns the behaviour (if behaviour or setup changed)
- [ ] Wire formats still work with the official `openai` SDK (`compat/test_sdk_compat.py`)
