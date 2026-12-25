# AGENTS.md — provider-umami

Conventions for AI agents working in this repo. This is the **canonical** instructions file (plain
Markdown, read natively by GitHub Copilot, Cursor, Codex, … and by Claude Code via the `CLAUDE.md` →
`@AGENTS.md` shim). The monorepo's root [`AGENTS.md`](https://github.com/devantler-tech/monorepo/blob/main/AGENTS.md)
holds the **shared engineering contract** (PR/commit conventions, trust gate, guardrails, draft-PR
discipline); the rules below are what's **specific to this repo**.

## What this repo is

A native [Crossplane](https://crossplane.io) provider for [Umami](https://umami.is) 3.x analytics. It
manages Umami **teams, websites, users and team memberships** as namespaced Kubernetes resources
(API group `umami.m.crossplane.io`, version `v1alpha1`), so a GitOps repository can declare them
instead of a script provisioning them. It is hand-written Go on
[crossplane-runtime](https://github.com/crossplane/crossplane-runtime) v2, started from
[`crossplane/provider-template`](https://github.com/crossplane/provider-template): no Upjet and no
Terraform. It talks to Umami's own HTTP API.

## Repository layout

| Path                                               | Contents                                                                   |
|----------------------------------------------------|----------------------------------------------------------------------------|
| `apis/v1alpha1/*_types.go`                         | the API: `Team`, `Website`, `User`, `TeamUser` and the provider configs    |
| `apis/v1alpha1/zz_generated.*.go`                  | **generated** deepcopy, managed-resource methods and reference resolvers   |
| `package/crds/**`                                  | **generated** CRDs                                                         |
| `apis/validation_test.go`                          | checks `examples/` and the CEL rules against the generated CRDs, offline   |
| `internal/clients/umami`                           | the Umami HTTP client: login, token cache, one method per endpoint         |
| `internal/clients/umami/umamitest`                 | an in-memory fake of the Umami API for tests, mirroring its quirks         |
| `internal/controller/reconciler`                   | what every controller shares: ProviderConfig → client, reconciler wiring   |
| `internal/controller/{team,website,user,teamuser}` | one controller per kind: `Observe`, `Create`, `Update`, `Delete`           |
| `internal/controller/config`                       | the `ProviderConfig` and `ClusterProviderConfig` controllers               |
| `cmd/provider`                                     | the provider binary                                                        |
| `examples/**`                                      | install, provider config and one manifest per kind (placeholders only)     |
| `hack/first-use.sh`, `hack/fake-api`               | tries `examples/` in a kind cluster, against the fake API (CI)             |
| `hack/validate-examples.sh`                        | applies `examples/` to a throwaway cluster with `--dry-run=server` (CI)    |
| `build/`                                           | the `crossplane/build` submodule: make targets for build, lint, test, xpkg |

## Authentication

A provider config's credentials are one JSON value: `{"url": "...", "username": "...",
"password": "..."}`. `url` is the Umami base URL (a path prefix is kept), and the login must be an Umami
**admin without two-factor authentication**. The client logs in with `POST /api/auth/login`, keeps the
token per credentials in memory, and logs in again once when Umami answers 401. A namespaced
`ProviderConfig` may only read a `Secret` in its own namespace (its `secretRef.namespace` is ignored);
other credential sources need a `ClusterProviderConfig`.

## Umami API

Verified against `umami-software/umami` **v3.5.1** (`src/app/api/**/route.ts`, `src/queries/prisma`,
`src/permissions`, `src/lib/schema.ts`):

| Kind     | Observe                               | Create                       | Update                                                      | Delete                          |
|----------|---------------------------------------|------------------------------|-------------------------------------------------------------|---------------------------------|
| Team     | `GET /api/teams/:id` (404 = gone)     | `POST /api/teams`            | `POST /api/teams/:id`                                       | `DELETE /api/teams/:id`         |
| Website  | `GET /api/websites/:id` (`null`)      | `POST /api/websites` (+`id`) | `POST /api/websites/:id/transfer`, `POST /api/websites/:id` | `DELETE /api/websites/:id`      |
| User     | `GET /api/users/:id` (`null`)         | `POST /api/users` (+`id`)    | `POST /api/users/:id` (username, role — never password)     | `DELETE /api/users/:id`         |
| TeamUser | `GET /api/teams/:t/users/:u` (`null`) | `POST /api/teams/:t/users`   | `POST /api/teams/:t/users/:u`                               | `DELETE /api/teams/:t/users/:u` |

`FindUserByUsername` uses `GET /api/admin/users?search=` to name the existing user when a create
collides. Quirks the code relies on, each covered by a test against `umamitest`: a missing website,
user or membership is HTTP 200 with the body `null`; Umami answers a malformed id with HTTP 500, so the
client refuses non-UUID ids before sending; every new `shareId` adds a share link, so the provider
clears the old ones before setting a new one; a website reports only its newest share link, so
`Observe` lists them all (`GET /api/websites/:id/shares`) when the spec sets one; creating a website
saves it before its share link and answers HTTP 500 when that slug is taken, so `Create` never sends
a `shareId` and `Update` sets it;
`team-owner` cannot be assigned; usernames are stored lowercased the way JavaScript does it (full
Unicode, so `umami.NormalizeUsername` uses `x/text/cases`, not `strings.ToLower`); deleting a team
deletes its websites. Only a resource route's 404 or `null` means "not found": a 404 from the login
route and an empty body are errors.
Not tested here, but documented for users: deleting a user also deletes the teams and websites it owns.

## Behaviour that must not regress

- **A user's password is set once.** It is read from `passwordSecretRef` only in `Create`;
  `umami.UpdateUserInput` has no password field. `TestPasswordNeverReset` guards it.
- **A website keeps its tracking id.** The external name is the website id: set, it is adopted or the
  website is created with exactly that id.
- **A create is never repeated.** With no external name, `Create` of a `Website` or `User` picks a
  UUID and records it as the external name *before* the POST, so a create that fails after Umami
  saved the object is found by `Observe` on the retry. `TestCreateFailureAfterSaveIsFoundOnRetry`
  guards both.
- **A team owner is never managed.** `Observe` of a `TeamUser` whose membership is `team-owner`
  returns an error, so it is never adopted, changed or removed. `TestOwnerIsNeverManaged` guards it.
- **An adopted membership is saved.** The managed reconciler saves a late-initialized external name
  only when the management policies include `LateInitialize`, so `Observe` of a `TeamUser` patches
  the external name itself. `TestAdoptionIsSaved` guards it under `[Observe, Delete]`.
- **Credentials leave the cluster only over TLS.** The credentials `url` must be `https`, except a
  host that looks like a cluster-local Service. That exception sends the admin password and token in
  clear over the cluster network, so use `https` where that network is not trusted. The check reads
  the host name only. `TestPlainHTTPOnlyInsideTheCluster` guards it.
- **A team's access code is never stored.** Anyone holding it can join the team, and `status` is
  readable by everyone who can read the resource. The team `TestObserve` guards it.
- **Only real drift updates.** `Observe` compares only fields the spec sets, so `Observe`-only
  management policies work with an empty `forProvider`. Nothing is late-initialized into the spec.

## Validate before every PR

```sh
make generate            # go generate ./apis/... + go mod tidy; never hand-edit generated output
git diff --exit-code     # generated tree must be clean (no codegen drift)
go build ./...           # compiles
go vet ./...
go test ./...            # includes the example and CEL-rule validation
make lint                # golangci-lint, 0 issues
```

`make build` additionally assembles the Crossplane package image (xpkg) — it needs Docker and is what CI
publishes on release. `make local-deploy` installs it into Crossplane on a kind cluster, `make first-use`
then tries `examples/` there against the fake API, and
`hack/validate-examples.sh` dry-runs `examples/` against a disposable cluster; CI runs all three.

## Generated artifacts — never hand-edit

`apis/v1alpha1/zz_generated.*.go` and `package/crds/**` are produced by `make generate` (controller-gen
and angryjet, pinned as `tool` dependencies in `go.mod`). Change the API in `apis/v1alpha1/*_types.go`
(field markers, `+kubebuilder:validation:XValidation` rules, `+crossplane:generate:reference` markers),
then **re-run the generator**.

## Maintenance

The **roadmap of record** is this repo's GitHub Issues (native `Epic` issue types, sub-issue links and
milestones). Triage incoming issues into that structure; use native issue types rather than duplicate
classification labels. Implementing PRs use `Fixes #N`. Shared cross-repo rules and the draft-PR
discipline live in the monorepo root `AGENTS.md`.

Repo-specific watch-list for the daily engineer:

- **Track Umami releases.** When [`umami-software/umami`](https://github.com/umami-software/umami)
  ships a 3.x release, diff `src/app/api` (the routes above), `src/lib/schema.ts` and the queries they
  call against the last verified tag. Update `internal/clients/umami` and the `umamitest` fake together,
  then the verified version in this file. A 4.x release is a new API version, not a bump.
- **Dependencies.** crossplane-runtime, crossplane/apis and controller-tools move together; regenerate
  after bumping them and check the CRD diff.
- **CI/CD health.** CI runs lint, `make generate` drift, unit tests, example validation, a local deploy
  and the package build; the release workflow publishes and signs the xpkg at
  `ghcr.io/devantler-tech/provider-umami` and copies it unchanged to the Upbound Marketplace.
  Keep both green; root-cause failures.
- **Agent-file freshness.** Keep this `AGENTS.md` in sync with the layout, the validate commands, the
  endpoint table and the generated-artifact list. Copilot reads `AGENTS.md` directly — don't let it drift.
