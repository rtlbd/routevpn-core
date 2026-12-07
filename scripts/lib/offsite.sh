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
  # most 10 000 of them: 32 MiB parts allow objects up to 320 GiB.
  export RCLONE_CONFIG_OFFSITE_CHUNK_SIZE=32M
  offsite_dest="offsite:$OFFSITE_S3_BUCKET${offsite_prefix:+/$offsite_prefix}"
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
  # they can.
  docker run --rm -i --user "$(id -u):$(id -g)" --read-only --cap-drop ALL --security-opt no-new-privileges \
    --tmpfs /tmp:size=64m -e HOME=/tmp -e XDG_CONFIG_HOME=/tmp -e XDG_CACHE_HOME=/tmp \
    ${OFFSITE_DOCKER_NETWORK:+--network "$OFFSITE_DOCKER_NETWORK"} \
    -e RCLONE_CONFIG_OFFSITE_TYPE -e RCLONE_CONFIG_OFFSITE_PROVIDER -e RCLONE_CONFIG_OFFSITE_ENV_AUTH \
    -e RCLONE_CONFIG_OFFSITE_ACCESS_KEY_ID -e RCLONE_CONFIG_OFFSITE_SECRET_ACCESS_KEY \
    -e RCLONE_CONFIG_OFFSITE_REGION -e RCLONE_CONFIG_OFFSITE_ENDPOINT \
    -e RCLONE_CONFIG_OFFSITE_NO_CHECK_BUCKET -e RCLONE_CONFIG_OFFSITE_CHUNK_SIZE \
    "${opts[@]}" "${OFFSITE_RCLONE_IMAGE:-rclone/rclone:1.76.0}" --retries 5 --low-level-retries 10 "$@"
}

# rc_ls DIR lists the file names directly under DIR of the remote, one per
# line; nothing for a directory that does not exist yet.
rc_ls() {
  local out err status=0
  err=$(mktemp)
  out=$(rc lsf --files-only "$offsite_dest/$1/" 2>"$err") || status=$?
  case $status in
    0) [ -z "$out" ] || printf '%s\n' "$out" ;;
    3) ;; # directory not found: nothing copied yet
    *) cat "$err" >&2; rm -f "$err"; offsite_fail "cannot list $1 on the remote (rclone exit $status)" ;;
  esac
  rm -f "$err"
}
