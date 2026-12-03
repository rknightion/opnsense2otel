# API contract tooling

`extract.py` emits the OPNsense API endpoint manifest as JSON by reusing the
`opnsense/docs` PHP parser; `cmd/apicontract` diffs it against the exporter's own
endpoint manifest (the API-contract drift canary, `.github/workflows/api-contract.yml`).

## Running the tests locally

`extract_test.py` pins the parser-wrapper contract (`isPost()`-based verb detection,
default-GET classification, the `mvc/app/controllers/.../Api` path filter, and per-file
fault isolation). It requires a checkout of [`opnsense/docs`](https://github.com/opnsense/docs)
(the parser lib). The `api-contract` dependency group supplies the locked Python deps:

```bash
git clone --depth 1 https://github.com/opnsense/docs /tmp/opnsense-docs
OPNSENSE_DOCS_REPO=/tmp/opnsense-docs just api-contract-test
```

CI runs exactly this (against the SHA-pinned docs clone) in the `api-contract` job, so a
docs-side change that breaks the parser contract fails there rather than silently
producing a wrong manifest.
