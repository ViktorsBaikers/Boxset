#!/bin/sh
# Host-owned deployment proof driver for onboarding SLICE-002/003.
# It never receives a Docker socket, host source mount, or host environment:
# ordinary proof children run without it (.dockerignore excludes this leaf),
# and real native/container runtime cells run only on the host under the
# separate admission named in DEC-010 of the onboarding workspace. The
# offline arm checks only the finite case inventory and exclusion contract.
set -eu

case ${1:-} in
offline)
	cases=testdata/onboarding/deployment-cases.json
	for name in native container-docker-marker container-podman-marker unknown-stat-error; do
		grep -Fq "\"name\": \"$name\"" "$cases" || { echo "DEPLOY-OFFLINE-FAIL missing case $name" >&2; exit 1; }
	done
	for kind in native container unknown; do
		grep -Fq "\"expectedKind\": \"$kind\"" "$cases" || { echo "DEPLOY-OFFLINE-FAIL missing kind $kind" >&2; exit 1; }
	done
	grep -Fxq 'scripts/onboarding-deployment-test.sh' .dockerignore || { echo "DEPLOY-OFFLINE-FAIL driver not excluded from image" >&2; exit 1; }
	for tmpl in deploy/unraid/boxset.xml deploy/truenas/boxset.yaml; do
		grep -Fq 'BOXSET_SETUP_TOKEN' "$tmpl" || { echo "DEPLOY-OFFLINE-FAIL missing optional token field in $tmpl" >&2; exit 1; }
		grep -Fq 'ghcr.io/viktorsbaikers/boxset' "$tmpl" || { echo "DEPLOY-OFFLINE-FAIL missing image in $tmpl" >&2; exit 1; }
	done
	grep -Fq 'BOXSET_SETUP_TOKEN=' deploy/truenas/boxset.yaml || { echo "DEPLOY-OFFLINE-FAIL truenas token entry not empty" >&2; exit 1; }
	if grep -Fq 'BOXSET_SETUP_TOKEN="' deploy/unraid/boxset.xml deploy/truenas/boxset.yaml; then echo "DEPLOY-OFFLINE-FAIL template seeds a token default" >&2; exit 1; fi
	if grep -Eq 'docker[.]sock' "$0"; then echo "DEPLOY-OFFLINE-FAIL socket delegation" >&2; exit 1; fi
	echo "DEPLOY-OFFLINE-PASS cases=4 driver_excluded=true socket_delegated=false"
	;;
	native|container|unraid|truenas)
	echo "DEPLOY-BLOCKED runtime cell '$1' requires separate host admission (DEC-010); no runtime proof claimed" >&2
	exit 2
	;;
*)
	echo "usage: $0 offline|native|container|unraid|truenas" >&2
	exit 2
	;;
esac
