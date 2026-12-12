# Releasing

On the commit that gets the tag:

```sh
make check               # format, vet, licences, tests with the race detector
make vuln                # known vulnerabilities in the code that is reached
make dist                # every platform builds
make notes TAG=v0.X.Y    # CHANGELOG.md has a section "## v0.X.Y": the notes of the release
goreleaser check         # the release config is valid
```

Then tag, rehearse, and publish:

```sh
git tag -a v0.X.Y -m v0.X.Y
make release RELEASE_FLAGS=--skip=publish   # the archives, in dist/; nothing leaves the machine
git push origin v0.X.Y
GITHUB_TOKEN=$(gh auth token) make release
```

GoReleaser publishes the GitHub release of this repository: an archive for macOS, Linux and Windows on amd64 and arm64, each with the binary, `LICENSE`, `NOTICE`, `THIRD_PARTY_LICENSES`, `README.md`, `CHANGELOG.md`, `SECURITY.md` and `docs/`, and `checksums.txt`. Its notes are the section of `CHANGELOG.md` for the tag. The token needs `repo` access to this repository. The archives are built on the machine that runs this, not by CI, and they are not signed or notarized.

A tag cannot be taken back. The Go module proxy keeps a version once anyone has fetched it, and `go install github.com/moldabekov/herdr-push@latest` gives that code from then on. Tag what was run.

Versions go on after `v0.1.0`, the last release of the project this one was forked from. Push the one new tag and never `--tags`: a clone that also follows the original holds its `v0.1.0`, and the `go.mod` of that commit names the original's path. With that tag here and no newer one, `go install …@latest` would pick it and fail.
