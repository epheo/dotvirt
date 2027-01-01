# Install (OLM)

OLM installs the operator; one `Dotvirt` resource provisions the rest.
ArgoCD and a default StorageClass must already exist; the operator waits for them.
KubeVirt may come later; virtual machines stay hidden until then.
Run everything from the repo root.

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
The sample starts a trial Forgejo.
For your own Forgejo or Gitea, drop `managed` and set `spec.forge.url` and `spec.forge.credentialsSecret`.
Not `Available`? Its message says what is missing and what to do:

```sh
kubectl -n dotvirt-operator get dotvirt dotvirt -o jsonpath='{.status.conditions[?(@.type=="Available")].message}'
```

Upgrade: each release repins `catalogsource.yaml`; re-apply it and OLM rolls the rest.
