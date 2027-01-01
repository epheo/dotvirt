# Shared helpers for the release + preview orchestrators (hack/release.sh, hack/preview.sh).
# SOURCED, not executed. Holds the parts that are byte-identical between the two flows:
# image build/push (reusing what an earlier run of the version pushed), digest resolution +
# pinning, the catalog template, and the recorded channel heads.
# Each orchestrator keeps only its divergent tail (commit-vs-restore, validation).
# Sourcing this also cds to the repo root and pins the tool versions.
LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$LIB_DIR/versions.env"
cd "$LIB_DIR/.."   # repo root — every path below is root-relative

REG="${REG:-quay.io/epheo}"                  # images live under quay.io/epheo
TOOL="${CONTAINER_TOOL:-podman}"
PLATFORMS="${PLATFORMS:-linux/amd64,linux/arm64}"   # multi-arch: operands run on amd64 + arm64 nodes
# Without this tag opm links gpgme through cgo, absent on CI runners.
OPM="${OPM:-go run -tags containers_image_openpgp github.com/operator-framework/operator-registry/cmd/opm@$OPM_VERSION}"
CSV=operator/config/manifests/bases/dotvirt-operator.clusterserviceversion.yaml
TMPL=operator/catalog-template.yaml

# digest <image-ref> -> sha256:<hex>   the immutable digest of a pushed tag (a manifest
# list, once multi-arch — which is exactly what we want to pin).
digest() { skopeo inspect --format '{{.Digest}}' "docker://$1"; }

# published <image-name-without-tag> <sha256:digest>   record a pushed image for signing:
# one <name>@<digest> line in $PUBLISHED_REFS, which the workflows hand to hack/sign-images.sh.
published() { [ -z "${PUBLISHED_REFS:-}" ] || echo "$1@$2" >>"$PUBLISHED_REFS"; }

# repin <image-name-without-tag> <sha256:digest> <file>...   swap a pinned digest in place.
# Anchored on '@' so .../dotvirt never matches .../dotvirt-operator.
repin() { local ref="$1" d="$2"; shift 2; sed -i -E "s#${ref}@sha256:[0-9a-f]{64}#${ref}@${d}#g" "$@"; }

# pushed <ref> -> succeeds when <ref> is on the registry. Any error but "manifest unknown"
# aborts: reading it as absent would rebuild, moving a tag something already pins.
pushed() {
	local err
	err="$(skopeo inspect --raw "docker://$1" 2>&1 >/dev/null)" && return 0
	grep -q 'manifest unknown' <<<"$err" && return 1
	echo "$err" >&2
	exit 1
}

# reuse <tag> -> succeeds when this run keeps <tag> where an earlier run of this version
# pushed it. Rebuilding would move the tag, and quay prunes the digest that run already
# pinned into its pin PR, its draft Release, and any cluster that applied them. Every later
# image pins this one, so once one is rebuilt FORCE=1 rebuilds the rest.
reuse() {
	if [ "${FORCE:-}" != 1 ] && pushed "$1"; then
		echo "   reusing $1 (FORCE=1 rebuilds)"
		return 0
	fi
	FORCE=1
	return 1
}

# build_push <dockerfile> <context> <tag> [build args...]   build a multi-arch image
# ($PLATFORMS) and push it as a manifest list, unless reuse keeps the pushed tag. Bridges
# docker (buildx builds+pushes in one step) and podman (build a --manifest, then push it).
# Extra args (e.g. --build-arg VERSION=) pass through. digest() then resolves the
# manifest-list digest, which is what we pin.
build_push() {
	local file="$1" ctx="$2" tag="$3"; shift 3
	reuse "$tag" && return 0
	case "$TOOL" in
	docker)
		docker buildx build --platform "$PLATFORMS" "$@" -f "$file" -t "$tag" --push "$ctx"
		;;
	*)
		$TOOL manifest rm "$tag" 2>/dev/null || true
		$TOOL build --platform "$PLATFORMS" --manifest "$tag" "$@" -f "$file" "$ctx"
		$TOOL manifest push --all "$tag" "docker://$tag"
		;;
	esac
}

# push_bundle -> regenerate operator/bundle at $VERSION and push it as :v$VERSION. A reused
# tag keeps the earlier run's bundle; the regenerated tree differs from it only in createdAt.
push_bundle() {
	make -C operator bundle VERSION="$VERSION" >/dev/null
	reuse "$REG/dotvirt-operator-bundle:v$VERSION" ||
		make -C operator bundle-build bundle-push VERSION="$VERSION" CONTAINER_TOOL="$TOOL" >/dev/null
}

# push_catalog -> render $TMPL into operator/catalog and push it as :v$VERSION. A pushed tag
# is reused only when it serves this exact render: a re-run with another PREV renders a
# different catalog, and shipping the earlier one would contradict the committed pins.
push_catalog() {
	local tag="$REG/dotvirt-operator-catalog:v$VERSION"
	make -C operator catalog VERSION="$VERSION" >/dev/null
	if [ "${FORCE:-}" != 1 ] && pushed "$tag" &&
		$OPM render "$tag" -o yaml 2>/dev/null | cmp -s - operator/catalog/dotvirt-operator/catalog.yaml; then
		echo "   reusing $tag (serves this exact catalog)"
		return 0
	fi
	FORCE=1
	build_push operator/catalog.Dockerfile operator "$tag"
}

# entry <version> [replaces] -> one olm.channel entry for $TMPL. The catalog keeps only the
# channel heads, and replaces is an edge from the one version it names, so alone it strands
# every other install: an older release, an rc (each rc replaces the release, not the
# previous rc), or the release whose pin PR had not merged when the next tag was cut.
# skipRange is the edge OLM follows from any older installed CSV, in the catalog or not.
entry() {
	echo "      - name: dotvirt-operator.v$1"
	[ -z "${2:-}" ] || echo "        replaces: dotvirt-operator.v$2"
	echo "        skipRange: '>=0.0.0 <$1'"
}

# channel_head <channel> -> the version at the head of that channel of $TMPL: stable-v0's is
# the current release (what the next version replaces), candidate-v0's the last one cut.
channel_head() {
	awk -v ch="$1" '
		$1 == "name:" { in_ch = ($2 == ch) }
		in_ch && sub(/.*- name: dotvirt-operator\.v/, "") { print; exit }
	' "$TMPL"
}

# stable_bundle -> the stable head's pinned bundle image. write_catalog lists it first.
stable_bundle() { grep -m1 -oE "$REG/dotvirt-operator-bundle@sha256:[0-9a-f]{64}" "$TMPL"; }

# write_catalog <version> <prev> <bundle image> -> $TMPL with <version> heading candidate-v0.
# A release heads stable-v0 too. A prerelease leaves stable-v0 as it is: subscribers there
# approve automatically, so an rc in it would roll onto production installs.
write_catalog() {
	local version="$1" prev="$2" bundle="$3" stable stable_img
	local candidate; candidate="$(entry "$version" "$prev")"
	if [[ "$version" == *-* ]]; then
		stable="$(channel_head stable-v0)" stable_img="$(stable_bundle)"
		[ -n "$stable" ] && [ -n "$stable_img" ] || { echo "no stable-v0 head in $TMPL" >&2; exit 1; }
		stable="$(entry "$stable")"
	else
		stable="$candidate" stable_img="$bundle"
	fi
	cat >"$TMPL" <<YAML
# File-Based Catalog source (opm basic template), written by hack/lib.sh (write_catalog): hand
# edits are lost at the next release. make catalog renders it into catalog/dotvirt-operator/.
schema: olm.template.basic
entries:
  - schema: olm.package
    name: dotvirt-operator
    defaultChannel: stable-v0
  - schema: olm.channel
    package: dotvirt-operator
    name: stable-v0 # released versions only: the channel external consumers subscribe to
    entries:
$stable
  - schema: olm.channel
    package: dotvirt-operator
    name: candidate-v0 # release-candidates + releases: the QA/preview channel (hetznet)
    entries:
$candidate
  - schema: olm.bundle
    image: $stable_img
YAML
	[ "$stable_img" = "$bundle" ] || printf '  - schema: olm.bundle\n    image: %s\n' "$bundle" >>"$TMPL"
}
