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
- Platform network admin: proposes shared networks, uplinks and cluster policies through the platform repo, and reads those kinds. Their history lists only the merges that changed each object's own document, with who, when and that change, and their editor, draft and restores that object's own document; a merge's title and the rest of its file need the whole platform repo's read.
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

Desktops need DeskuBe v0.1.0 or later, which a cluster admin installs from its release:

    oc apply -f https://github.com/epheo/deskube/releases/download/v0.1.0/install.yaml

Never `oc delete -f` it, and keep its CRDs out of what Argo CD prunes: deleting them deletes every desktop and pool, homes included.

Where the cluster serves DeskuBe, a platform admin turns desktops on per project namespace, from the project's Configure tab.
It stages one RoleBinding in the platform repo, beside the namespace's admin grant, which re-renders it:

| RoleBinding | Role | Subjects |
| --- | --- | --- |
| `<ns>-desktops` | `dotvirt-tenant-desktops` | the admin grant's subjects, the project's sync account among them |

It also labels the namespace `vdi.desku.be/desktops: enabled` in its file in the platform repo, the label DeskuBe's portal serves by; a namespace declared elsewhere takes that label there.
That asks update on the Namespace too, so only whoever may update a Namespace opts it in to the portal.

Desktops are on in a namespace where the project's sync account may create pools, whatever grants it: this RoleBinding once Argo CD applies it, or one a provider makes when it sets the namespace up.
A provider may also refuse the portal label from the platform repo; desktops are then turned on from its side alone, and dotvirt reads them on.
Turn desktops on before any pool or desktop is staged in the namespace: until the project's account may apply one, dotvirt refuses to stage it.
A new pool's or desktop's form does not place one there: where its namespace is picked, it says desktops are off, with the one click that stages turning them on for whoever may, else who can, then whether that is staged or proposed, linking the PR.
That is told to whoever may ask Kubernetes what another account may do there (create localsubjectaccessreviews, which the admin role holds), or could make a pool or a desktop there.
Classes need no such step: the platform repo's account writes them cluster-wide.

DeskuBe asks use on the class a pool or a desktop names, by name, in its namespace, of whoever writes it: the person staging it, and the project's sync account Argo CD applies it as.
`dotvirt-tenant-desktops` aggregates every ClusterRole labelled `dotvirt.io/aggregate-to-tenant-desktops: "true"`; dotvirt labels none that grants a class.
A cluster admin grants the classes every namespace with desktops on may use:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: desktop-classes-standard
  labels:
    dotvirt.io/aggregate-to-tenant-desktops: "true"
rules:
- apiGroups: ["vdi.desku.be"]
  resources: ["vdiclasses"]
  resourceNames: ["office", "workstation"]
  verbs: ["use"]
```

A class for some namespaces alone, a GPU tier say, is a role of its own bound there; a provider binds it as it sets the namespace up.
A new pool's or desktop's form lists the classes both may use there; staging one naming another is refused, saying which right is missing.

`dotvirt-tenant-desktops` holds the rules of DeskuBe's pool editor, desktop editor and claim user roles, and create on pairing requests: pool and desktop writes, `use` on pools, and the claim verbs.
DeskuBe's admission asks these of whoever sets a pool's subjects or a desktop's owner, the sync account included.
The admin grant beside it carries the rest DeskuBe asks of a desktop's owner: create on rolebindings, and get on the desktop's admin Secret.
Delete on pools lets a project admin start, stop and give back anyone's desktop of them with `oc`.
The console does so once it reads desktops, which comes with DeskuBe's VdiPairing.
The desktop writes let a project admin restart or delete any desktop there with `oc`, a pool's included; only DeskuBe changes a pool's desktop's spec.
Delete on a desktop made one by one lets a project admin start and stop it on its owner's claim, as the console does.
The console never deletes that claim: it frees no seat, keeps the home, and DeskuBe keeps the claim's last stop on the desktop.
Create on pairing requests pairs a client in its holder's own name only, so only with a desktop they own.
dotvirt ships the role, so no binding depends on the name prefix a DeskuBe install chooses.
It grants no `*`, no `seat`, no `assign`, and no read of pairing requests, each carrying its pending PIN.

A project repo declares desktop pools, and desktops made one by one, only once Argo CD applies them as the project's own account for sure:
- the cluster serves DeskuBe with its VdiPairing, so no desktop carries a pending pairing PIN;
- sync impersonation is in effect, as an earlier operator pass saw;
- the installed operator guard holds `dotvirt-argo-desktops`, which refuses every Argo CD controller's own writes of pools, desktops and claims.

The guard closes what impersonation alone leaves open: an AppProject or `argocd-cm` edited by hand, or a controller older than its CRDs, falls back to the controller's account, which on community Argo CD holds `seat`.
A cluster admin installs it from the console's Install action, or from the release's `install/guard.yaml`.
Until all three hold, dotvirt refuses to stage either, and Argo CD refuses one a repo declares.
No repo declares a pool's own desktops, claims or pairings: DeskuBe makes a pool's desktops, a claim is a person's live hold, and a pairing request carries its pending PIN.
A desktop's owner is set once: handing one over is a new desktop under another name in git, with a fresh home.

What the guard cannot see: an AppProject that maps a dotvirt project to an account holding `seat`, DeskuBe's manager or a cluster-admin ServiceAccount, applies that project's pools and desktops with `seat`.
Admission sees only the impersonated account.
Only cluster admins, and Argo CD users who may update AppProjects, can write that mapping, and with impersonation on they may already act as any account: Argo CD's own trust boundary.
The operator renders each dotvirt AppProject's mapping back on its next pass.

dotvirt grants no read in Argo CD's own UI and never touches its RBAC. Argo CD's controller reads every kind a repo declares, so whoever Argo's own policy lets read an Application sees its live objects: VMs, networks, grants, and a pool's desktops with their owners. Keep Argo CD's Application read no wider than `view` in the project's namespaces.

DeskuBe aggregates its pool, claim and desktop viewer roles into `view`, so every project persona reads pools, claims and desktops, and keeps the repo read where it declares them.
No persona reads pairing requests.

Whoever reads a pool, or a desktop made one by one, is shown the file declaring it and its Argo CD sync and health, its manifest, its history and each change in it.
One git declares that the cluster does not run is a row and a page of its own, In git, not running, with the same, and what it waits on:
- desktops turned on there, to whoever is told they are off;
- a resync, where Argo CD's last sync failed on the revision declaring it: Argo CD never tries that revision again by itself;
- else Argo CD's own apply error.
A resync syncs that one pool or desktop from git, as a VM's does, by whoever may change it, weighed under their own rights, and only where desktops are on.
A class's file goes to who may create classes; its apply error too, the other class readers seeing that it failed.
Adopting one asks create or update on its kind, and a repo that may declare it; until then a caller who could is told what holds it back.
A new pool, or a desktop made one by one, is staged as a file of its own from its project's Desktops page, by whoever may create its kind there; a new class goes to the platform repo, by who may create classes.
Each form says what DeskuBe would refuse before it sends, and refuses a name git declares or the cluster runs: its page changes that one.
Its page's Edit opens the same form, read from git's version, for whoever may change it there; Edit manifest stays beside it.
The edit changes what the form shows in place, in the object's own document: what the form does not show stays as it is, a subject's other fields included.
Its name, its place, and a desktop's owner once set, show as set once, and are kept.
An edit made on a version git has since moved past is refused, as the manifest editor's is.
A pool's subjects and a desktop's owner are picked, first from whom the platform repo grants in the project's namespaces, each namespace's shown to who may list its role bindings there.
A typed name searches the cluster's users and groups under the caller's own token, where the cluster serves them (OpenShift's `user.openshift.io`) and the caller may list them; elsewhere the name is typed, and dotvirt cannot check it.
A name the search does not find is still used on a click, marked not found: someone not signed in yet, or a group not made yet; only its syntax is checked.
Where the caller reads no class, a class author adds DeskuBe's own sample class, `desktop`, in one click, with the nested sandboxes its image's Chromium needs; the others are told who can.
The form makes a desktop of a class, which carries what its image needs; one of an image alone is written in its manifest.
Where DeskuBe says an image needs a field its class, or its manifest without one, does not set, the desktop's page opens that manifest to whoever may change it, else says who can.
A pool, a desktop made one by one and a class are deleted as a VM is: the removal of their file staged as a pull request, by whoever may delete their kind there, desktops on or not; Argo CD prunes them once it merges.
The confirm, typed by name, says what DeskuBe then does, from what the caller may list:
- a desktop goes with its home, its owner's files, unless its storage keeps them;
- a pool goes once no seat is held, DeskuBe refusing while desktops are held, and each held desktop's home goes when its claim is given back; it says how many seats are held now, and while some are, offers its drain, `spec.closed` staged as an edit;
- a class goes once no desktop names it, a pool's included, staying Terminating until then, and a pool of it with no desktop then makes none; it lists the desktops and the pools naming it, and says when others may.

No one deletes or adopts a pool's desktop from dotvirt: giving it back is its claim's act.
Staging one refuses, by field, what DeskuBe would refuse at sync: an owner git holds changed or removed, a pool's name, labels or owner reference, a restart request, and DeskuBe's rules on the spec, a class's included; restoring a version drops a restart it carried.
A desktop's owner, and a pool's subjects, that git or the cluster does not hold yet ask their writer for what DeskuBe asks of whoever grants them: the project's account, which applies them, holds it all.
A desktop made one by one is turned on or off in git as a VM is: its spec.running alone, staged by whoever may change it there, through the same refusals.
Until a claim of its owner holds it, its Actions start and stop it in git, applying when the pull request merges; once one does, they act on that claim.
Whoever reads a desktop opens it from its page, and from its Actions, on each door serving its namespace: DeskuBe's status.links, its http and https URLs alone.
Its page shows what git declares, its owner's claim on top, and DeskuBe's stop with no claim holding it, with the step that turns it on.

## What the platform sync account may bind

With sync impersonation on, Argo applies the platform repo as `dotvirt-platform-sync`.
That account may bind exactly the project personas' roles: `admin`, `dotvirt-tenant-egress`, `view`, `edit`, `dotvirt-tenant-egress-view`, the publishing roles `dotvirt-tenant-routes` and `dotvirt-tenant-gateway-view`, and `dotvirt-tenant-desktops` (`pkg/tenancy.ProjectGrantRoles`).
A RoleBinding naming any other role holds the impersonation switch back, and the operator names it.
