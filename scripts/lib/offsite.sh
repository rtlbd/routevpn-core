# shellcheck shell=bash
# Helpers for the off-host copy scripts (scripts/offsite-copy.sh,
# scripts/offsite-fetch.sh): the S3-compatible remote, reached with rclone
# in a container so the host needs only Docker, age and GNU tar.
# Sourced; docs/operations/backup-restore.md#off-host-copies.
#
# Environment:
#   OFFSITE_S3_BUCKET               bucket (required)
#   OFFSITE_S3_PREFIX               key prefix inside the bucket (default routevpn)
#   OFFSITE_S3_ENDPOINT             endpoint URL; empty for AWS S3
#   OFFSITE_S3_REGION               region (default us-east-1; "auto" for R2)
#   OFFSITE_S3_PROVIDER             rclone S3 provider: AWS, Cloudflare, Wasabi,
#                                   Minio, Other, ... (default Other)
#   OFFSITE_S3_ACCESS_KEY_ID[_FILE]       credentials; the _FILE form reads
#   OFFSITE_S3_SECRET_ACCESS_KEY[_FILE]   the value from a file
#   OFFSITE_RCLONE_IMAGE            default rclone/rclone:1.76.0
#   OFFSITE_DOCKER_NETWORK          Docker network for the rclone container
#                                   (default: Docker's default bridge)

offsite_fail() { echo "${offsite_name:-offsite}: $*" >&2; exit 1; }

# offsite_secret NAME sets NAME from NAME_FILE when that is given.
offsite_secret() {
  local name=$1 file_var="${1}_FILE"
  if [ -n "${!file_var:-}" ]; then
    [ -z "${!name:-}" ] || offsite_fail "set $name or $file_var, not both"
    [ -r "${!file_var}" ] || offsite_fail "$file_var: cannot read ${!file_var}"
    printf -v "$name" '%s' "$(tr -d '\r\n' < "${!file_var}")"
  fi
  [ -n "${!name:-}" ] || offsite_fail "$name (or $file_var) is required"
}

offsite_init() {
  [ -n "${OFFSITE_S3_BUCKET:-}" ] || offsite_fail "OFFSITE_S3_BUCKET is required"
  case $OFFSITE_S3_BUCKET in *[!a-z0-9.-]* | '') offsite_fail "OFFSITE_S3_BUCKET has invalid characters" ;; esac
  offsite_prefix=${OFFSITE_S3_PREFIX-routevpn}
  case $offsite_prefix in *[!A-Za-z0-9._/-]* | /* | */ | *..* ) offsite_fail "OFFSITE_S3_PREFIX must be a relative path of [A-Za-z0-9._/-] without '..'" ;; esac
  offsite_secret OFFSITE_S3_ACCESS_KEY_ID
  offsite_secret OFFSITE_S3_SECRET_ACCESS_KEY
  command -v docker >/dev/null || offsite_fail "docker is not installed"
  command -v age >/dev/null || offsite_fail "age is not installed"
  case $(tar --version 2>/dev/null) in *"GNU tar"*) ;; *) offsite_fail "GNU tar is required" ;; esac

  # rclone reads its remote from the environment (no config file). The
  # values reach the container by name only (-e VAR), never on a command
  # line.
  export RCLONE_CONFIG_OFFSITE_TYPE=s3
  export RCLONE_CONFIG_OFFSITE_PROVIDER=${OFFSITE_S3_PROVIDER:-Other}
  export RCLONE_CONFIG_OFFSITE_ENV_AUTH=false
  export RCLONE_CONFIG_OFFSITE_ACCESS_KEY_ID=$OFFSITE_S3_ACCESS_KEY_ID
  export RCLONE_CONFIG_OFFSITE_SECRET_ACCESS_KEY=$OFFSITE_S3_SECRET_ACCESS_KEY
  export RCLONE_CONFIG_OFFSITE_REGION=${OFFSITE_S3_REGION:-us-east-1}
  export RCLONE_CONFIG_OFFSITE_ENDPOINT=${OFFSITE_S3_ENDPOINT:-}
  # Write-only credentials are enough: never create the bucket or HEAD it.
  export RCLONE_CONFIG_OFFSITE_NO_CHECK_BUCKET=true
  # Streamed uploads of unknown size use multipart parts of this size, at
  # most 10 000 of them: 16 MiB parts allow objects up to 160 GiB, and each
  # part is one request well below a CDN's limit on a request body
  # (Cloudflare: 100 MB) and short enough for a slow uplink.
  export RCLONE_CONFIG_OFFSITE_CHUNK_SIZE=16M
  # No HEAD of an uploaded object: Garage can answer 403 to a HEAD sent the
  # moment a multipart upload completes, which failed a streamed base backup
  # that had arrived whole. The upload's own response is checked; the base
  # backups' metadata records a sha256 that offsite-fetch.sh verifies.
  export RCLONE_CONFIG_OFFSITE_NO_HEAD=true
  # Accept-Encoding stays out of the signature: a CDN in front of the
  # endpoint (Cloudflare in front of a Garage such as RouteS3) rewrites it on
  # the way to the origin, which then refuses the request ("Invalid
  # signature"). An unsigned header is allowed by every S3 server.
  export RCLONE_CONFIG_OFFSITE_SIGN_ACCEPT_ENCODING=false
  # Every object is uploaded as application/octet-stream: such a CDN
  # compresses text types such as the .json metadata, drops their
  # Content-Length, and rclone then reads a size of 0 and takes a good upload
  # for a corrupted one. The data is encrypted or metadata read by these
  # scripts only; no browser needs another type.
  export RCLONE_HEADER_UPLOAD="Content-Type: application/octet-stream"
  offsite_dest="offsite:$OFFSITE_S3_BUCKET${offsite_prefix:+/$offsite_prefix}"

  # rclone runs as the caller and without capabilities (rc). That is enough
  # for what the scripts make themselves (their staging directories). It is
  # not enough for root in a directory that belongs to someone else: without
  # capabilities, uid 0 is refused there like any other user. The backup
  # directory is such a place on a host made by scripts/bootstrap-server.sh
  # (/var/backups/routevpn: the deploy user's, mode 0700, with dumps written
  # by that user before a deploy and by root from the timer). For a mount of
  # a directory the script did not make, root therefore keeps one capability:
  #   rc "${offsite_as_root[@]}" -v "$dir:/src:ro" -- ...
  # DAC_OVERRIDE covers the paths mounted into the container and nothing
  # else; DAC_READ_SEARCH would also open the host's file systems to
  # open_by_handle_at(2). Empty for every other user, who reads and writes
  # what their own uid may.
  # shellcheck disable=SC2034 # used by the scripts that source this file
  if [ "$(id -u)" -eq 0 ]; then offsite_as_root=(--cap-add DAC_OVERRIDE); else offsite_as_root=(); fi
}

# rc runs rclone; extra "docker run" options go before a "--" argument:
#   rc [docker options --] rclone arguments...
rc() {
  local opts=()
  if [[ " $* " == *" -- "* ]]; then
    while [ "$1" != -- ]; do opts+=("$1"); shift; done
    shift
  fi
  # As the caller: files it downloads belong to them, and it reads only what
  # they can. No capabilities, except the one a caller adds for root
  # (offsite_as_root, above). The remote comes from the environment:
  # --config /dev/null keeps rclone's configuration in memory, without a
  # NOTICE about a missing file in every log.
  docker run --rm -i --user "$(id -u):$(id -g)" --read-only --cap-drop ALL --security-opt no-new-privileges \
    --tmpfs /tmp:size=64m -e HOME=/tmp -e XDG_CONFIG_HOME=/tmp -e XDG_CACHE_HOME=/tmp \
    ${OFFSITE_DOCKER_NETWORK:+--network "$OFFSITE_DOCKER_NETWORK"} \
    -e RCLONE_CONFIG_OFFSITE_TYPE -e RCLONE_CONFIG_OFFSITE_PROVIDER -e RCLONE_CONFIG_OFFSITE_ENV_AUTH \
    -e RCLONE_CONFIG_OFFSITE_ACCESS_KEY_ID -e RCLONE_CONFIG_OFFSITE_SECRET_ACCESS_KEY \
    -e RCLONE_CONFIG_OFFSITE_REGION -e RCLONE_CONFIG_OFFSITE_ENDPOINT \
    -e RCLONE_CONFIG_OFFSITE_NO_CHECK_BUCKET -e RCLONE_CONFIG_OFFSITE_CHUNK_SIZE -e RCLONE_CONFIG_OFFSITE_SIGN_ACCEPT_ENCODING \
    -e RCLONE_CONFIG_OFFSITE_NO_HEAD -e RCLONE_HEADER_UPLOAD \
    "${opts[@]}" "${OFFSITE_RCLONE_IMAGE:-rclone/rclone:1.76.0}" --config /dev/null --retries 5 --low-level-retries 10 "$@"
}

# rc_names WHAT RC-ARGUMENTS... runs an "rclone lsf" through rc and prints
# the names it found; nothing for a directory that does not exist yet.
rc_names() {
  local what=$1 out err status=0
  shift
  err=$(mktemp)
  out=$(rc "$@" 2>"$err") || status=$?
  case $status in
    0) [ -z "$out" ] || printf '%s\n' "$out" ;;
    3) ;; # directory not found: nothing copied yet
    *) cat "$err" >&2; rm -f "$err"; offsite_fail "cannot $what on the remote (rclone exit $status)" ;;
  esac
  rm -f "$err"
}

# rc_ls DIR lists the file names directly under DIR of the remote, one per
# line; nothing for a directory that does not exist yet.
rc_ls() { rc_names "list $1" lsf --files-only "$offsite_dest/$1/"; }

# rc_have DIR LIST prints those of the names in the file LIST (one per line)
# that exist directly under DIR of the remote. With --files-from and
# --no-traverse rclone asks for each name by itself, one request per name,
# and does not list DIR: the price of a few names does not grow with the
# many thousands of objects DIR may hold. LIST is bind-mounted, so it must be
# under a path the Docker daemon sees.
rc_have() {
  rc_names "look for files in $1" -v "$2:/list:ro" -- \
    lsf --files-only --no-traverse --files-from-raw /list "$offsite_dest/$1/"
}
