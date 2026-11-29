# Supported personas

Kubernetes is the authority.
dotvirt shows a person what the apiserver lets them list, and lets them do what it lets them do.
It works with any RBAC.

We test and support the five personas below, on OpenShift and on epheo/microshift.
Custom roles follow the same read rule, but our tests do not cover them.

## The personas

| Persona | Roles | Bound by |
| --- | --- | --- |
| Project viewer | `view` + `dotvirt-tenant-egress-view` | the platform repo, per project namespace |
| Project author | `edit` + `dotvirt-tenant-egress-view` | the platform repo, per project namespace |
| Project admin | `admin` + `dotvirt-tenant-egress` | the platform repo, per project namespace (New Project stages it for owners) |
| Platform network admin | `dotvirt-platform-network-admin` | the operator, to Group `dotvirt-platform-admins` |
| Platform admin | `cluster-admin` | the cluster |

Nothing dotvirt ships is aggregated into `view`, `edit` or `admin`.
A dotvirt role grants only the subjects it is bound to.

## What each gives in dotvirt

- Project viewer: its projects' VMs, networks, policies, egress firewalls, snapshots, events and routes; the repo's history, specs and templates. No console, no power actions, no authoring.
- Project author: the viewer's reads, plus consoles, start and stop, and proposing VMs, networks, policies, snapshots, restores and templates. Reads egress firewalls; cannot change them.
- Project admin: the author's rights, plus proposing egress firewalls. Reads its namespaces' NetworkAttachmentDefinitions; changing one goes through the platform repo.
- Platform network admin: proposes shared networks, uplinks and cluster policies through the platform repo, and reads those kinds. Their history lists only the merges that changed each object's own document, with who, when and that change, and their editor that object's own document; a merge's title and the rest of its file need the whole platform repo's read.
- Platform admin: everything.

## Why `dotvirt-tenant-egress-view`

`view` and `edit` cannot list EgressFirewalls.
EgressFirewall is a tenant kind, and reading a project's repo needs list on every kind the repo declares.
Without this role, a viewer or author loses the whole repo read the moment their repo declares one egress firewall.

## Granting a project persona

Commit the bindings to the platform repo, beside the project's admin grant.
Membership lives in your identity provider: bind Groups, not Users, where you can.

A viewer group on namespace `team-a-dev` of project `team-a`, in `rbac/team-a-dev/team-a-dev-viewers.yaml`:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: team-a-dev-viewers
  namespace: team-a-dev
  labels:
    dotvirt.io/project: team-a
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
subjects:
  - apiGroup: rbac.authorization.k8s.io
    kind: Group
    name: team-a-viewers
```

And its egress firewall reads, in `rbac/team-a-dev/team-a-dev-viewers-egress.yaml`:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: team-a-dev-viewers-egress
  namespace: team-a-dev
  labels:
    dotvirt.io/project: team-a
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: dotvirt-tenant-egress-view
subjects:
  - apiGroup: rbac.authorization.k8s.io
    kind: Group
    name: team-a-viewers
```

An author is the same pair with `edit` in place of `view`.
Bind every namespace of the project: a person who sees part of a project does not read its repo.
Nor does one who may not list a kind the repo declares.
Either sees, of its pull requests and merges, only their own.

## Desktops

Where the cluster serves DeskuBe, a platform admin turns desktops on per project namespace, from the project's Configure tab.
It stages one RoleBinding in the platform repo, beside the namespace's admin grant, which re-renders it:

| RoleBinding | Role | Subjects |
| --- | --- | --- |
| `<ns>-desktops` | `dotvirt-tenant-desktops` | the admin grant's subjects, the project's sync account among them |

`dotvirt-tenant-desktops` holds the rules of DeskuBe's pool editor and claim user roles: pool writes, `use` on pools, and the claim verbs.
DeskuBe's admission asks these of whoever sets a pool's subjects, the sync account included.
Delete on pools lets a project admin start, stop and release anyone's desktop of them with `oc`.
The console does so once it reads desktops, which comes with DeskuBe's VdiPairing.
dotvirt ships the role, so no binding depends on the name prefix a DeskuBe install chooses.
It grants no `*`, no `seat`, no `assign`, and nothing on desktops.

A project repo declares desktop pools only once Argo CD applies them as the project's own account for sure:
- the cluster serves DeskuBe;
- sync impersonation is in effect, as an earlier operator pass saw;
- the installed operator guard holds `dotvirt-argo-desktops`, which refuses every Argo CD controller's own writes of pools, desktops and claims.

The guard closes what impersonation alone leaves open: an AppProject or `argocd-cm` edited by hand, or a controller older than its CRDs, falls back to the controller's account, which on community Argo CD holds `seat`.
A cluster admin installs it from the console's Install action, or from the release's `install/guard.yaml`.
Until all three hold, dotvirt refuses to stage a pool, and Argo CD refuses one a repo declares.
No repo declares desktops, claims or pairings: a desktop carries its pending pairing PIN.

What the guard cannot see: an AppProject that maps a dotvirt project to an account holding `seat`, DeskuBe's manager or a cluster-admin ServiceAccount, applies that project's pools with `seat`.
Admission sees only the impersonated account.
Only cluster admins, and Argo CD users who may update AppProjects, can write that mapping, and with impersonation on they may already act as any account: Argo CD's own trust boundary.
The operator renders each dotvirt AppProject's mapping back on its next pass.

DeskuBe aggregates its pool and claim viewer roles into `view`, so every project persona reads pools and claims.
No persona reads desktops through dotvirt's grants.

## What the platform sync account may bind

With sync impersonation on, Argo applies the platform repo as `dotvirt-platform-sync`.
That account may bind exactly the project personas' roles: `admin`, `dotvirt-tenant-egress`, `view`, `edit`, `dotvirt-tenant-egress-view`, the publishing roles `dotvirt-tenant-routes` and `dotvirt-tenant-gateway-view`, and `dotvirt-tenant-desktops` (`pkg/tenancy.ProjectGrantRoles`).
A RoleBinding naming any other role holds the impersonation switch back, and the operator names it.
