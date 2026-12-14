#!/usr/bin/env bash
# Download a RouteVPN Agent release into the folder the API serves to new
# nodes (one-command node setup, ADR-0030, docs/operations/node-setup.md).
#
#   scripts/fetch-agent-release.sh vX.Y.Z [dir]
#
# dir defaults to AGENT_RELEASE_DIR, else ./agent-release (compose.yaml
# mounts it read-only into the API). Needs the GitHub CLI (gh), logged in
# with read access to AGENT_REPO (default rtlbd/routevpn-agent).
#
# The files are checked against the release's SHA256SUMS, and its build
# provenance is verified with "gh attestation verify" unless
# AGENT_SKIP_ATTESTATION=1. The new release replaces the old one only once
# every check has passed. Nodes set up afterwards get the new release; nodes
# already running keep theirs.
#
# On a host that runs `make up`, AGENT_RELEASE_IMAGE does this without the
# GitHub CLI (scripts/agent-release-from-image.sh; Agent releases after v0.1.1).
set -euo pipefail

cd "$(dirname "$0")/.."
export LC_ALL=C
tag=${1:-}
dir=${2:-${AGENT_RELEASE_DIR:-./agent-release}}
repo=${AGENT_REPO:-rtlbd/routevpn-agent}
files="SHA256SUMS install.sh routevpn-agent.service routevpn-agent-linux-amd64 routevpn-agent-linux-arm64"

case $tag in
	v[0-9]*.[0-9]*.[0-9]*) ;;
	*) echo "usage: scripts/fetch-agent-release.sh vX.Y.Z [dir]" >&2; exit 2 ;;
esac
command -v gh >/dev/null || { echo "fetch-agent-release: the GitHub CLI (gh) is required" >&2; exit 1; }

parent=$(dirname "$dir")
mkdir -p "$parent"
tmp=$(mktemp -d "$parent/.agent-release.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

for f in $files; do
	gh release download "$tag" --repo "$repo" --pattern "$f" --dir "$tmp"
done

# Every served file must be listed in SHA256SUMS and match it.
(
	cd "$tmp"
	for f in $files; do
		[ "$f" = SHA256SUMS ] && continue
		grep -Eq "^[0-9a-f]{64}  \*?$f\$" SHA256SUMS || { echo "fetch-agent-release: $f is not in SHA256SUMS" >&2; exit 1; }
	done
	grep -E "  \*?(install\.sh|routevpn-agent\.service|routevpn-agent-linux-(amd64|arm64))\$" SHA256SUMS | sha256sum -c --strict -
)

if [ "${AGENT_SKIP_ATTESTATION:-0}" != 1 ]; then
	for f in routevpn-agent-linux-amd64 routevpn-agent-linux-arm64; do
		gh attestation verify "$tmp/$f" --repo "$repo" >/dev/null
	done
fi

printf '%s\n' "$tag" >"$tmp/VERSION"
chmod 0755 "$tmp"
chmod 0644 "$tmp"/*
if [ -e "$dir" ]; then
	rm -rf "$dir.old"
	mv "$dir" "$dir.old"
fi
mv "$tmp" "$dir"
trap - EXIT
rm -rf "$dir.old"
echo "fetch-agent-release: $repo $tag is in $dir"
