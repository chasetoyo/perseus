# Releasing

`VERSION` (repo root) is the single source of truth for the service version. It is
embedded into the binary by `version.go` and served at `GET /version`, together with
the deployed commit SHA (`COMMIT_SHA`, set by the deploy workflow).

Everything else is derived from it, and `scripts/check-version.sh` (`make check-version`)
fails if anything disagrees: the `@version` swagger annotation in `cmd/api/main.go`, the
generated `docs/docs.go`, `docs/swagger.json`, `docs/swagger.yaml`, and, on a tag push,
the git tag. CI runs it in the `Test` job, so a PR with mismatched versions can't merge.

## Cut a release

1. `make set-version V=1.2.3` (updates `VERSION`, the annotation, and regenerates the docs).
2. Open a PR, merge to `main`, and wait for the `Go` workflow to pass.
3. `git tag v1.2.3 && git push origin v1.2.3` from the merged commit on `main`.

The `Release` workflow then verifies the tag matches `VERSION`, is on `main`, and passed
`Go`, and publishes a GitHub Release with generated notes, `linux`/`darwin` binaries
(`amd64`, `arm64`) and `checksums.txt`. A tag with a suffix (`v1.2.3-rc.1`) is marked
a pre-release.

Deploys are separate and manual: run **Actions > Deploy > Run workflow** on `main` when you want
Cloud Run to pick up what is merged. Releasing a tag never deploys, and merging never deploys.
