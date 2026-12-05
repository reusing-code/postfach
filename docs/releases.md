# Publishing a release

CI publishes the image to `forgejo.reusing.dev/tobi/postfach` and mirrors it to `ghcr.io/reusing-code/postfach`, which `compose.yml` uses. Tags: `sha-<commit>`, `main`, and per release `X.Y.Z`, `X.Y` and `latest`. Pre-release tags (anything not shaped like `vX.Y.Z`) only get their version.

Releases are created on Forgejo, either in the UI or by pushing a `v*` tag (CI then creates the release, with the message of an annotated tag as its text). For every `v*` tag CI appends the commits since the previous tag, the image and a compare link to the Forgejo release text and creates the same release on [GitHub](https://github.com/reusing-code/postfach), where the push mirror only brings the tag (`ci/publish-release`). To publish a missed release by hand, run `FORGEJO_TOKEN=<token with write:repository> GH_TOKEN=$(gh auth token) GH_REPO=reusing-code/postfach FORGEJO_API=https://forgejo.reusing.dev/api/v1/repos/tobi/Postfach ci/publish-release vX.Y.Z` (`DRY_RUN=1` prints the writes instead and needs no Forgejo token).

## Setup

- **Repository secrets** on Forgejo (`tobi/Postfach` → Settings → Actions → Secrets):
  - `PACKAGES_TOKEN`: Forgejo token with `write:package` (the automatic job token cannot push packages); pushes the CI image and the app image.
  - `GHCR_TOKEN`: GitHub token of `reusing-code` with `write:packages`; pushes the mirror to ghcr.io.
  - `GH_RELEASE_TOKEN`: fine-grained GitHub token for `reusing-code/postfach` with *Contents: Read and write*; creates the GitHub release.
- **Push mirror** (`tobi/Postfach` → Settings → Repository → Mirror settings): pushes branches and tags to `https://github.com/reusing-code/postfach.git`.
- **ghcr.io visibility:** the package starts private on its first push; make `postfach` public in its package settings on GitHub.
- **Cleanup:** every push to `main` adds a `sha-*` tag on Forgejo. A package cleanup rule keeps that bounded while keeping release tags, `main` and `latest`. Forgejo allows only one rule per package type and owner, so Postfach shares the container rule with Kontor (user settings → Packages → Cleanup rules → edit the Container rule):
  - Type: Container, "Apply pattern to full package name" checked
  - Keep the most recent: 10 versions per package
  - Remove versions matching: `^(?:kontor|postfach)/sha-`

  The remove pattern limits the rule to the `sha-*` tags of `kontor` and `postfach` (not the `-ci` images); the count applies to each package separately. The preview in the rule editor shows what would be deleted.
