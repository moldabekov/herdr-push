# Releasing

```sh
git tag -a v0.X.Y -m v0.X.Y && git push origin v0.X.Y
GITHUB_TOKEN=$(gh auth token) goreleaser release --clean
```

GoReleaser publishes the GitHub release (binaries for macOS, Linux and Windows on amd64 and arm64) and updates the cask in [yatping/homebrew-tap](https://github.com/yatping/homebrew-tap). The token needs `repo` access to both repositories.
