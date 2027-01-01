# provider-umami

`provider-umami` lets you manage [Umami](https://umami.is) analytics — teams, websites, logins and
team memberships — as Kubernetes resources. It is for people who already run
[Crossplane](https://crossplane.io/), a Kubernetes add-on that keeps external systems in line with
resources you declare, and who want their Umami instance configured from Git instead of by hand or by
a script.

It is a native Crossplane *provider*, the plug-in that teaches Crossplane one external system. It
talks to the Umami 3.x HTTP API directly.

This creates a team and a website that belongs to it:

```yaml
apiVersion: umami.m.crossplane.io/v1alpha1
kind: Team
metadata:
  name: example
  namespace: default
spec:
  forProvider:
    name: Example
---
apiVersion: umami.m.crossplane.io/v1alpha1
kind: Website
metadata:
  name: example
  namespace: default
spec:
  forProvider:
    name: Example
    domain: example.com
    teamIdRef:
      name: example
```

Deleting these resources also deletes the analytics data; [Deleting](#deleting) says how to keep it.

## Install

Browse published package versions on the [Upbound Marketplace](https://marketplace.upbound.io/providers/devantler-tech/provider-umami).

You need a Kubernetes cluster with Crossplane v2 installed. Apply
[`examples/install.yaml`](examples/install.yaml), which names a recent
[release](https://github.com/devantler-tech/provider-umami/releases):

```sh
kubectl apply -f https://raw.githubusercontent.com/devantler-tech/provider-umami/main/examples/install.yaml
kubectl get providers.pkg.crossplane.io provider-umami
```

The provider is ready when the second command shows `INSTALLED` and `HEALTHY` as `True`. Installing
it only adds resource types to the cluster; nothing reaches Umami until you configure credentials and
create a resource. To verify the package before installing, use the
[signed-package steps below](#verify-the-package-before-installing).

Crossplane turns on a provider's resource types only when a `ManagedResourceActivationPolicy`
activates them. The default policy that Crossplane installs activates every type. If your Crossplane
installation disables or replaces that default, the Umami `ManagedResourceDefinition`s stay inactive
and their kinds cannot be created. Apply a policy that activates them:

```yaml
apiVersion: apiextensions.crossplane.io/v1alpha1
kind: ManagedResourceActivationPolicy
metadata:
  name: provider-umami
spec:
  activate:
    - "*.umami.m.crossplane.io"
```

### Verify the package before installing

Use [Cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 3, `jq`, and `yq` 4 to
verify the package against the tagged GitHub Actions workflow. The last step installs the digest
from the verified signature.

```sh
(
  set -eu
  curl -fsSLo umami-install.yaml \
    https://raw.githubusercontent.com/devantler-tech/provider-umami/main/examples/install.yaml
  package=$(yq -er '.spec.package' umami-install.yaml)
  if ! printf '%s\n' "$package" | grep -Eq '^ghcr[.]io/devantler-tech/provider-umami:v[0-9]+[.][0-9]+[.][0-9]+$'; then
    printf '%s\n' 'Expected a released Umami provider package.' >&2
    exit 1
  fi
  version=${package##*:}
  publisher=https://github.com/devantler-tech/provider-umami/.github/workflows/publish-provider-package.yml
  cosign verify --output json \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity "$publisher@refs/tags/$version" \
    "$package" > umami-signatures.json
  digest=$(jq -er '
    [.[].critical.image["docker-manifest-digest"]] | unique |
    if length == 1 and (.[0] | type == "string" and test("^sha256:[0-9a-f]{64}$"))
    then .[0] else error("Expected one verified SHA-256 digest") end
  ' umami-signatures.json)
  verified_package="${package%:*}@$digest"
  yq -e ".spec.package = \"$verified_package\"" umami-install.yaml > umami-install-verified.yaml
  kubectl apply -f umami-install-verified.yaml
)
```

## Configure

The provider signs in to Umami as an **admin login without two-factor authentication**. Put the
instance URL and that login in a `Secret` as one JSON value:

```json
{"url": "https://umami.example.com", "username": "admin", "password": "..."}
```

The `url` must use `https`, because the provider sends the admin password and its session token
there. Plain `http` is accepted only for a host that looks like a Service inside the cluster: one with
no dots (`umami`), or one that ends in `.svc` or `.svc.cluster.local`
(`umami.analytics.svc.cluster.local`). An IP address needs `https`.

This is a check of the name only. The provider does not check that the name resolves to a Service, so
a single-label name such as `localhost`, or one a DNS search domain resolves outside the cluster, is
accepted too. Over `http` the password and session token cross the cluster network in clear: use
`https` unless you trust that network, and prefer the full `.svc.cluster.local` name.

Then point a provider config at it. Start from
[`examples/providerconfig/`](examples/providerconfig/).

**Whoever may create these resources acts as that Umami admin.** The provider does whatever a
resource asks with the admin login of the config it uses. With a `ClusterProviderConfig`, that is
anyone who may create a `Team`, `Website`, `User` or `TeamUser` in *any* namespace: for example, a
`Website` whose external name is another website's id (it is public, in the tracking snippet) adopts
that website, and deleting the resource deletes it with its analytics data. So prefer one namespace
for all Umami resources, with its own `ProviderConfig`:

1. Fill in the `Secret` in `providerconfig.yaml` and apply it to that namespace, with its
   `ProviderConfig`. Keep the filled-in file out of Git. The `ProviderConfig` reads only a `Secret`
   in its own namespace.
2. Set `spec.providerConfigRef: {kind: ProviderConfig, name: umami}` on every resource.
3. Use Kubernetes RBAC so that only the people and controllers who should administer Umami may
   create these kinds, and only in that namespace.

A `ClusterProviderConfig` named `default` (`secret.yaml` and `clusterproviderconfig.yaml`) is used
by every resource that sets no `spec.providerConfigRef`. Use it only where everyone who may create
these kinds in any namespace may also administer Umami.

## Create resources

All resources are namespaced, in the API group `umami.m.crossplane.io/v1alpha1`. Resources refer to
each other by reference (`teamIdRef`, `userIdRef`), so no Umami id has to be pasted in by hand.

| Resource   | Example                                 | What it manages                                                             |
|------------|-----------------------------------------|-----------------------------------------------------------------------------|
| `Team`     | [team.yaml](examples/team.yaml)         | a team (its join code is never copied into `status`)                        |
| `Website`  | [website.yaml](examples/website.yaml)   | a website owned by a team, and its public share link                        |
| `User`     | [user.yaml](examples/user.yaml)         | a login with a role (`admin`, `user` or `view-only`)                        |
| `TeamUser` | [teamuser.yaml](examples/teamuser.yaml) | a user's role in a team (`team-manager`, `team-member` or `team-view-only`) |

Things to know:

- **Readiness.** If Umami reports that an object or membership is missing, its resource shows
  `Ready=False` with a reason, even under `managementPolicies: [Observe]`. It returns to
  `Ready=True` when the provider finds it again.
- **Adopting what already exists.** Set the `crossplane.io/external-name` annotation to the object's
  Umami id before the first reconcile, and the provider adopts the object instead of creating a
  duplicate. For a `Website` this is the id in its tracking snippet; if no website has that id yet, the
  provider creates the website with exactly that id, so the snippet keeps working. Without the
  annotation, a `Website` or `User` gets a random id that the provider records there before it
  creates the object. A `TeamUser`'s external name is `<teamId>/<userId>`, and an existing membership is adopted on its own,
  except a team's owner, which the provider never adopts, changes or removes. A `TeamUser` that points
  at a team's owner stays in error; to delete it, first set its `spec.managementPolicies` to `[Observe]`.
- **A `Team` gets its id from Umami.** Umami does not accept an id when it creates a team, so if the
  create request fails after Umami saved the team (a timeout, for example), the retry creates a
  second team. Delete the extra team in Umami if that happens.
- **Passwords are set once.** A `User`'s password is read from `passwordSecretRef` only when the
  provider creates the login. It never resets the password afterwards, so the person can change it.
- **Share links.** A `Website`'s `shareId` is left alone when unset. Set it to a slug to make that the
  website's only share link (other links are removed, including older ones Umami no longer shows on the
  website), or to `""` to remove sharing.
- **Moving a website.** Changing a `Website`'s team transfers it to that team.

## Deleting

Deleting a resource deletes the object in Umami, and Umami deletes data with it:

- deleting a `Website` deletes its analytics data;
- deleting a `Team` deletes the team **and every website it owns**, with their data;
- deleting a `User` deletes the login **and every team that login owns**, with those teams'
  memberships, and every website the login owns itself, with its data;
- deleting a `TeamUser` only removes the membership.

To stop managing something without deleting it, leave `Delete` out of `spec.managementPolicies`, for
example `[Observe, Create, Update, LateInitialize]`. With `[Observe]` alone the provider only reports
the object's state in `status.atProvider` and never changes it.

## Contribute

Build and test with `make` (see [`AGENTS.md`](AGENTS.md) for the layout and the checks a change must
pass). The generated files under `apis/v1alpha1/zz_generated.*` and `package/crds/` come from
`make generate`; never edit them by hand.

## Report a bug

Open an [issue](https://github.com/devantler-tech/provider-umami/issues). Report a security
vulnerability privately through
[Report a vulnerability](https://github.com/devantler-tech/provider-umami/security/advisories/new)
instead.

[Devantler Tech](https://devantler.tech/about/) maintains this provider. For help connecting Umami
to other systems, see [integration services](https://devantler.tech/integrations/).

## License

Apache-2.0, see [`LICENSE`](LICENSE).
