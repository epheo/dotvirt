# Install (OLM)

OLM installs the operator; one `Dotvirt` resource provisions the rest.
ArgoCD must already exist; the operator waits for it.
KubeVirt may come later; virtual machines stay hidden until then.
Run everything from the repo root.

## Release

```sh
kubectl apply -f operator/install/namespace.yaml
kubectl apply -f operator/install/operatorgroup.yaml
kubectl apply -f operator/install/catalogsource.yaml
kubectl apply -f operator/install/subscription.yaml
kubectl -n dotvirt-operator get csv -w   # wait for Succeeded
kubectl apply -f operator/config/samples/dotvirt_v1alpha1_dotvirt.yaml
```

On OpenShift the sample works as it is.
Elsewhere set `spec.ingress.host` and `spec.forge.url` in it first.
Point `spec.metrics.url` at your own Prometheus there, or drop it.

Upgrade: each release repins `catalogsource.yaml`; re-apply it and OLM rolls the rest.

## Dev branch (preview)

Needs quay.io/epheo push access and the pinned tools (`hack/versions.env`).

```sh
VERSION=0.0.26-rc.1 hack/preview.sh
kubectl apply -f operator/install/catalogsource-preview.yaml
```

Previews and release candidates land in `candidate-v0` only; set `channel: candidate-v0` in the Subscription.
To leave a preview: delete the CSV, recreate the Subscription; OLM resolves the channel head.
