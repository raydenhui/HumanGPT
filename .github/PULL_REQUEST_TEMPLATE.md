## Summary

<!-- What changed and why. Link related issues (e.g. Closes #123 or Refs #123). -->

## Verification

- [ ] `make lint` passes
- [ ] `python -m pytest -q` passes
- [ ] `make test-ui` passes (if `ui/` changed)
- [ ] Checked by hand against a running server (or not needed for this change)

## Checklist (check what applies)

- [ ] Added or updated unit/integration tests for testable logic
- [ ] Raised `MINIMUM_PYTHON_TESTS` / `MINIMUM_UI_TESTS` in `.github/workflows/ci.yml` if tests were added
- [ ] Rebuilt and committed `humangpt/web/static/dist` with `make build-ui` (if `ui/src` changed)
- [ ] Updated `README.md` and the doc in `docs/` that owns the behaviour (if behaviour or setup changed)
- [ ] Wire formats still work with the official `openai` SDK (`tests/test_sdk_integration.py`)
