#!/usr/bin/env bash
# Cut a digest-pinned dotvirt OLM release. Builds + pushes the app, operator, bundle, and
# catalog to quay.io/epheo, resolves each image's immutable @sha256 digest, and pins it into
# the operand fallback (DefaultImage) + the RELATED_IMAGE_* env, the operator Deployment (via
# the kustomize digest), the catalog template, and the CatalogSource. The bundle's
# relatedImages is assembled from those env vars by operator-manifest-tools at `make bundle`.
# NEVER pushes a moving :latest, only the immutable :vVERSION tags. The per-commit SHA tag
# belongs to CI's image job: a second push there orphans its digest (quay prunes untagged
# manifests) under whoever pinned it.
#
#   VERSION=0.0.6 PREV=0.0.5 hack/release.sh        # PREV = the version this replaces
#
# Idempotent: a re-run reuses every :v$VERSION image already pushed and re-pins; FORCE=1
# rebuilds and moves those tags. Afterwards the working tree holds the digest-pinned files:
# commit them as the release commit and tag v$VERSION. The images are already published;
# `kubectl apply -f operator/install/catalogsource.yaml` rolls a cluster forward (OLM
# upgrades within the stable-v0 channel).
set -euo pipefail
VERSION="${VERSION:?set VERSION=x.y.z}"
PREV="${PREV:?set PREV=x.y.z — the version $VERSION replaces}"
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

echo ">> [1/4] app  -> $REG/dotvirt:v$VERSION"
build_push Containerfile . "$REG/dotvirt:v$VERSION" --build-arg VERSION="$VERSION"
D_APP="$(digest "$REG/dotvirt:v$VERSION")"; echo "   app digest: $D_APP"
published "$REG/dotvirt" "$D_APP"
repin "$REG/dotvirt" "$D_APP" operator/internal/install/dotvirt.go operator/config/manager/manager.yaml

echo ">> [2/4] operator -> $REG/dotvirt-operator:v$VERSION"
build_push operator/Dockerfile . "$REG/dotvirt-operator:v$VERSION" --build-arg VERSION="$VERSION"
D_OP="$(digest "$REG/dotvirt-operator:v$VERSION")"; echo "   operator digest: $D_OP"
published "$REG/dotvirt-operator" "$D_OP"
repin "$REG/dotvirt-operator" "$D_OP" "$CSV"
sed -i -E "s#(digest: )sha256:[0-9a-f]{64}#\1${D_OP}#" operator/config/default/kustomization.yaml

echo ">> [3/4] bundle -> $REG/dotvirt-operator-bundle:v$VERSION"
push_bundle
D_BUNDLE="$(digest "$REG/dotvirt-operator-bundle:v$VERSION")"; echo "   bundle digest: $D_BUNDLE"
published "$REG/dotvirt-operator-bundle" "$D_BUNDLE"

echo ">> [4/4] catalog -> $REG/dotvirt-operator-catalog:v$VERSION"
write_catalog "$VERSION" "$PREV" "$REG/dotvirt-operator-bundle@$D_BUNDLE"
push_catalog
D_CAT="$(digest "$REG/dotvirt-operator-catalog:v$VERSION")"; echo "   catalog digest: $D_CAT"
published "$REG/dotvirt-operator-catalog" "$D_CAT"
repin "$REG/dotvirt-operator-catalog" "$D_CAT" operator/install/catalogsource.yaml

echo ">> validate"
operator-sdk bundle validate ./operator/bundle --select-optional suite=operatorframework
$OPM validate operator/catalog

cat <<EOF

Release v$VERSION published (all digest-pinned, replaces v$PREV):
  app      $REG/dotvirt@$D_APP
  operator $REG/dotvirt-operator@$D_OP
  bundle   $REG/dotvirt-operator-bundle@$D_BUNDLE
  catalog  $REG/dotvirt-operator-catalog@$D_CAT

Commit the pinned files + tag, then roll a cluster:
  git commit -am "release v$VERSION" && git tag v$VERSION
  kubectl apply -f operator/install/catalogsource.yaml
EOF
