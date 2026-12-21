#!/usr/bin/env bash
# Put the Agent release that one-command node setup serves (ADR-0030,
# docs/operations/node-setup.md) into AGENT_RELEASE_DIR from the Agent's
# release-files image, ghcr.io/rtlbd/routevpn-agent-release:vX.Y.Z (every
# Agent release publishes one). `make up` runs it when the env file sets
# AGENT_RELEASE_IMAGE; `make agent-release` runs it alone.
#
#   scripts/agent-release-from-image.sh IMAGE [dir]
#
# dir defaults to AGENT_RELEASE_DIR, else ./agent-release (compose.yaml mounts
# it read-only into the API). The image is pulled with the host's registry
# login (`make up` logs in with GHCR_USER and GHCR_TOKEN); no GitHub CLI.
# AGENT_RELEASE_PULL: always (default) pulls every time, missing only when
# the image is not on the host, never not at all.
#
# The image's files are checked against its SHA256SUMS. The folder is
# updated in place, file by file, and only where a file changed: the API's
# bind mount keeps seeing it, so a running API serves the new release without
# a restart. Nodes set up afterwards get the new release; nodes already
# running keep theirs. scripts/fetch-agent-release.sh (from the GitHub release,
# with the GitHub CLI) does the same from a release's downloads.
#
# When the image's SHA256SUMS lists the AmneziaWG files (Agent v0.3.0 and
# later; fleet setups need v0.3.1, ADR-0048 decision 55), all six are
# checked and copied too; when it lists none, AmneziaWG files left from an
# earlier release are removed (fleet setups then answer 503).
set -euo pipefail

export LC_ALL=C
image=${1:-}
dir=${2:-${AGENT_RELEASE_DIR:-./agent-release}}
pull=${AGENT_RELEASE_PULL:-always}
files="SHA256SUMS install.sh routevpn-agent.service routevpn-agent-linux-amd64 routevpn-agent-linux-arm64"
awg_files="amneziawg-go-linux-amd64 amneziawg-go-linux-arm64 routevpn-awg@.service routevpn-netbase.service routevpn-awg-helper.sh routevpn-awg.tmpfiles.conf"
awg_re='(amneziawg-go-linux-(amd64|arm64)|routevpn-awg@\.service|routevpn-netbase\.service|routevpn-awg-helper\.sh|routevpn-awg\.tmpfiles\.conf)'

[ -n "$image" ] || { echo "usage: scripts/agent-release-from-image.sh IMAGE [dir]" >&2; exit 2; }
# A registry reference: name[:tag][@sha256:digest], nothing a shell or Docker
# would read as an option.
[[ "$image" =~ ^[a-z0-9][a-z0-9._/:-]*(@sha256:[0-9a-f]{64})?$ ]] || {
  echo "agent-release: '$image' is not an image reference (e.g. ghcr.io/rtlbd/routevpn-agent-release:v0.1.2)" >&2
  exit 2
}
case $pull in always | missing | never) ;; *) echo "agent-release: AGENT_RELEASE_PULL must be always, missing or never" >&2; exit 2 ;; esac

if [ "$pull" = always ] || { [ "$pull" = missing ] && ! docker image inspect "$image" >/dev/null 2>&1; }; then
  docker pull -q "$image" >/dev/null || {
    echo "agent-release: could not pull $image (logged in to the registry? GHCR_USER and GHCR_TOKEN in the env file, a token with read:packages)" >&2
    exit 1
  }
fi
docker image inspect "$image" >/dev/null 2>&1 || { echo "agent-release: $image is not on this host" >&2; exit 1; }

mkdir -p "$dir"
tmp=$(mktemp -d "$(dirname "$dir")/.agent-release.XXXXXX")
cid=
cleanup() {
  [ -z "$cid" ] || docker rm "$cid" >/dev/null 2>&1 || true
  rm -rf -- "$tmp"
}
trap cleanup EXIT

# The image has nothing to run; a container is only created to copy from.
cid=$(docker create "$image" /none)
docker cp "$cid:/agent-release/." "$tmp/" || { echo "agent-release: $image holds no /agent-release (not an Agent release-files image?)" >&2; exit 1; }

# Every served file must be listed in SHA256SUMS and match it.
(
  cd "$tmp"
  for f in $files VERSION; do
    [ -f "$f" ] && [ ! -L "$f" ] || { echo "agent-release: $image has no $f" >&2; exit 1; }
  done
  for f in $files; do
    [ "$f" = SHA256SUMS ] && continue
    grep -Eq "^[0-9a-f]{64}  \*?$f\$" SHA256SUMS || { echo "agent-release: $f is not in SHA256SUMS" >&2; exit 1; }
  done
  grep -E "  \*?(install\.sh|routevpn-agent\.service|routevpn-agent-linux-(amd64|arm64))\$" SHA256SUMS | sha256sum -c --strict --quiet - ||
    { echo "agent-release: the files in $image do not match its SHA256SUMS" >&2; exit 1; }
  # The AmneziaWG files: all six or none.
  # Each one at most once, so a duplicate cannot stand in for a missing one.
  listed=0
  for f in $awg_files; do
    case $(grep -cE "^[0-9a-f]{64}  \*?${f//./\\.}\$" SHA256SUMS || true) in
      0) ;;
      1) listed=$((listed + 1)) ;;
      *) echo "agent-release: the SHA256SUMS of $image lists $f more than once" >&2; exit 1 ;;
    esac
  done
  case $listed in
    0) ;;
    6)
      for f in $awg_files; do
        [ -f "$f" ] && [ ! -L "$f" ] || { echo "agent-release: $image has no $f (its SHA256SUMS lists it)" >&2; exit 1; }
      done
      grep -E "  \*?$awg_re\$" SHA256SUMS | sha256sum -c --strict --quiet - ||
        { echo "agent-release: the files in $image do not match its SHA256SUMS" >&2; exit 1; }
      ;;
    *) echo "agent-release: the SHA256SUMS of $image lists some AmneziaWG files but not all six" >&2; exit 1 ;;
  esac
)
version=$(head -c 64 "$tmp/VERSION" | tr -cd 'A-Za-z0-9._-')
if grep -qE "^[0-9a-f]{64}  \*?$awg_re\$" "$tmp/SHA256SUMS"; then
  awg=$awg_files
else
  awg=''
fi

# In place: each changed file is written next to its target and renamed over
# it. SHA256SUMS and VERSION go last, after the files they describe.
# AmneziaWG files of an earlier release that this one does not have go
# first, so the folder never offers files its SHA256SUMS does not list.
changed=0
if [ -z "$awg" ]; then
  for f in $awg_files; do
    if [ -e "$dir/$f" ] || [ -L "$dir/$f" ]; then
      rm -f -- "$dir/$f"
      changed=1
    fi
  done
fi
for f in routevpn-agent-linux-amd64 routevpn-agent-linux-arm64 install.sh routevpn-agent.service $awg SHA256SUMS VERSION; do
  if cmp -s "$tmp/$f" "$dir/$f"; then continue; fi
  cp "$tmp/$f" "$dir/.$f.new"
  chmod 0644 "$dir/.$f.new"
  mv -f "$dir/.$f.new" "$dir/$f"
  changed=1
done
chmod 0755 "$dir"

if [ "$changed" = 1 ]; then
  echo "agent-release: Agent ${version:-?} from $image is in $dir"
else
  echo "agent-release: Agent ${version:-?} in $dir is already that of $image"
fi
