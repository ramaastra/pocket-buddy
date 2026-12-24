# Dependency maintenance policy

Pocket Buddy is deployed in production. Dependency pull requests are proposals and require review; Dependabot does not merge or deploy them automatically.

## Routine updates

Dependabot checks the npm, Go modules, Docker, Docker Compose, and GitHub Actions ecosystems every Monday at 09:00 in the Asia/Makassar timezone. It can keep up to two routine version-update pull requests open per ecosystem. The limit does not cap security-update pull requests.

Routine version updates are restricted to semantic minor and patch updates and grouped by ecosystem. npm production and development dependencies use separate groups. Mantine packages are grouped together, as are the Gin/CORS and GORM/PostgreSQL Go module families, so related packages can be reviewed and tested as a set. Major-version changes remain out of routine version-update PRs.

A group is a review unit, not a compatibility guarantee. Review release notes and the resulting lockfile or module changes, then require the applicable CI checks before merging. In Go modules, a v0.x minor increment is still a SemVer minor update and can include breaking changes; verify those packages individually before accepting a grouped update. The current direct Go dependencies use v1 versions.

Docker tags need the same care. Dependabot classifies the version portion of each tag using SemVer. For example, golang:1.26.12-alpine to golang:1.27.5-alpine is a minor update under that tag format, even though it changes the Go toolchain release. The Go builder image is excluded from the routine Docker group so it receives a standalone PR for runtime review. postgres:17.x to postgres:19.x and node:22-alpine to node:26-alpine are major updates and are excluded from routine version updates.

## Security updates

Keep GitHub Dependabot security updates enabled. The allow rules only restrict routine version updates; GitHub documents that semantic update-type restrictions do not restrict security updates. Security fixes must continue to be proposed even when their minimum fixed version crosses a routine major-version boundary. Review any compatibility work required by such a fix separately and promptly. Do not add dependency ignore rules that suppress security updates.

## Review and release

- Do not enable auto-merge for dependency updates.
- Keep required branch protection, CI, and security scanning unchanged.
- Review dependency changes as independent PRs by ecosystem and risk. Do not combine database or runtime major upgrades with routine batches.
- For Go module updates, review go.mod and go.sum together. Run unit, integration, migration, auth, and demo lifecycle checks.
- For frontend updates, review package.json and package-lock.json together. Run lint, type-check, unit tests, production build, and browser lifecycle tests.
- For container updates, validate image builds and Compose behavior. Treat PostgreSQL major changes as data-migration work requiring a tested upgrade or restore plan; a new image tag alone does not upgrade an existing database volume.
- For GitHub Actions updates, preserve pinned commit SHAs and review upstream action release notes for permission, runtime, and input changes.
- Merge only after required CI and security checks pass and the repository owner approves. A merge to master may start the configured production release workflow, so review the deployment implications before merging.

## Current backlog handling

Review the existing Dependabot backlog before closing any PR. Record its proposed version, CI and merge state, security status, compatibility implications, and disposition. If consolidating or superseding a PR, link the replacement and document the relationship before closing the original. Defer risky changes with a clear reason and revisit them deliberately.

## Official configuration references

- [Dependabot options reference](https://docs.github.com/en/code-security/reference/supply-chain-security/dependabot-options-reference)
- [Controlling which dependencies are updated](https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/manage-your-dependency-security/controlling-dependencies-updated)
- [Optimizing Dependabot version-update PRs](https://docs.github.com/en/code-security/tutorials/secure-your-dependencies/optimizing-pr-creation-version-updates)
- [Dependabot security updates](https://docs.github.com/en/code-security/concepts/supply-chain-security/dependabot-security-updates)
