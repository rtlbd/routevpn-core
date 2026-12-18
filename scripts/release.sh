#!/usr/bin/env bash
# Release preparation for RouteVPN Core (docs/operations/deployment.md#preparing-a-release).
# The prepare-release and release-draft workflows run it; it needs only git,
# awk and the usual tools, so it runs the same way on a laptop.
#
#   scripts/release.sh next BUMP|X.Y.Z [REF]   the next version: vX.Y.Z
#   scripts/release.sh previous VERSION [REF]  the newest release tag before VERSION in REF's history
#   scripts/release.sh notes VERSION [REF]     the release notes (Markdown) from that tag to REF
#   scripts/release.sh prepare VERSION NOTES   web/package.json, web/package-lock.json and
#                                              CHANGELOG.md for VERSION, in the working tree
#   scripts/release.sh section VERSION [FILE]  VERSION's section of CHANGELOG.md, without its heading
#   scripts/release.sh missing NOTES SECTION   the change lines of NOTES whose pull request or
#                                              commit SECTION does not mention
#   scripts/release.sh pr-workflows [DIR]      the workflows in DIR (.github/workflows) that run
#                                              on pull requests and can be started by hand: the
#                                              checks prepare-release starts on its branch
#
# BUMP is patch, minor or major. REF defaults to HEAD. Release tags are
# vMAJOR.MINOR.PATCH (release.yml). The notes list every pull request merged
# into REF's first-parent history since the previous tag, grouped by its
# title (feat:, fix:, ...) or branch (feat/, fix/, dependabot/, ...), then
# what an operator needs before upgrading: migrations, API operations, the
# Agent contract, new settings, images and toolchains.
#
# Environment:
#   RELEASE_REPO_URL  links in the notes (default: $GITHUB_SERVER_URL/$GITHUB_REPOSITORY,
#                     else the origin remote)
#   RELEASE_DATE      the date in the heading (default: today, UTC)

# The backquotes in single-quoted strings are Markdown code, not expansions.
# shellcheck disable=SC2016
set -euo pipefail

die() { echo "release.sh: $*" >&2; exit 1; }

tag_re='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

# Release tags, oldest first (by version). With a ref: only those in its history.
tags() {
  if [ $# -gt 0 ]; then git tag --merged "$1"; else git tag; fi |
    grep -E "$tag_re" | sort -V || true
}

# version_gt A B: A is a higher version than B.
version_gt() {
  [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -n1)" = "$1" ]
}

cmd_next() {
  local want=${1:?BUMP or X.Y.Z} ref=${2:-HEAD} last major minor patch next
  git rev-parse -q --verify "$ref^{commit}" >/dev/null || die "unknown ref: $ref"
  last=$(tags | tail -n1)
  [ -n "$last" ] || last=v0.0.0
  IFS=. read -r major minor patch <<<"${last#v}"
  case $want in
    patch) next="v$major.$minor.$((patch + 1))" ;;
    minor) next="v$major.$((minor + 1)).0" ;;
    major) next="v$((major + 1)).0.0" ;;
    *)
      next=v${want#v}
      [[ $next =~ $tag_re ]] || die "not a version: $want (want patch, minor, major or X.Y.Z)"
      ;;
  esac
  version_gt "$next" "$last" || die "$next is not above the newest release tag $last"
  git rev-parse -q --verify "refs/tags/$next" >/dev/null && die "tag $next already exists"
  echo "$next"
}

cmd_previous() {
  local v=${1:?VERSION} ref=${2:-HEAD} t prev=
  [[ $v =~ $tag_re ]] || die "not a release tag: $v"
  while read -r t; do
    [ -n "$t" ] || continue
    if version_gt "$v" "$t"; then prev=$t; fi
  done < <(tags "$ref")
  echo "$prev"
}

repo_url() {
  if [ -n "${RELEASE_REPO_URL:-}" ]; then
    echo "${RELEASE_REPO_URL%/}"
  elif [ -n "${GITHUB_REPOSITORY:-}" ]; then
    echo "${GITHUB_SERVER_URL:-https://github.com}/$GITHUB_REPOSITORY"
  else
    { git remote get-url origin 2>/dev/null || true; } |
      sed -E 's#^git@([^:]+):#https://\1/#; s#^https://[^@/]*@#https://#; s#\.git$##'
  fi
}

# changes FROM TO: one line per first-parent commit of TO since FROM, oldest
# first: "category<TAB>number<TAB>sha<TAB>title". number is empty for a
# commit pushed without a pull request. Release pull requests are left out.
changes() {
  local from=$1 to=$2 sha subject body num branch title range
  range=$to
  [ -z "$from" ] || range="$from..$to"
  git rev-list --first-parent --reverse "$range" | while read -r sha; do
    subject=$(git log -1 --format=%s "$sha")
    num='' branch=''
    if [[ $subject =~ ^Merge\ pull\ request\ \#([0-9]+)\ from\ [^/[:space:]]+/(.+)$ ]]; then
      num=${BASH_REMATCH[1]} branch=${BASH_REMATCH[2]}
      body=$(git log -1 --format=%b "$sha")
      title=$(printf '%s\n' "$body" | sed -n '/[^[:space:]]/{p;q;}')
      [ -n "$title" ] || title=$branch
    elif [[ $subject =~ ^(.*[^[:space:]])[[:space:]]+\(\#([0-9]+)\)$ ]]; then
      title=${BASH_REMATCH[1]} num=${BASH_REMATCH[2]}
    else
      title=$subject
    fi
    [[ $branch == release/v* ]] && continue
    [[ $title =~ ^release(\([^\)]*\))?:\ v[0-9] ]] && continue
    printf '%s\t%s\t%s\t%s\n' "$(category "$title" "$branch")" "$num" "$sha" "$title"
  done
}

# category TITLE BRANCH: feat, fix, security, deps, docs, maint or other.
category() {
  local t b=$2
  t=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
  case $t in
    security* | sec\(* | sec:*) echo security; return ;;
    build\(deps* | chore\(deps* | deps\(* | deps:* | bump\ *) echo deps; return ;;
    feat*) echo feat; return ;;
    fix* | bugfix* | hotfix*) echo fix; return ;;
    docs*) echo docs; return ;;
    ci* | build* | chore* | test* | refactor* | perf* | style*) echo maint; return ;;
  esac
  case $b in
    dependabot/*) echo deps ;;
    security/*) echo security ;;
    feat/* | feature/*) echo feat ;;
    fix/* | hotfix/*) echo fix ;;
    docs/*) echo docs ;;
    ci/* | chore/* | test/* | refactor/* | perf/*) echo maint ;;
    *) echo other ;;
  esac
}

# show REF PATH: the file at a ref, or nothing when it does not exist there.
show() { git show "$1:$2" 2>/dev/null || true; }

# OpenAPI operations ("METHOD /path") at a ref, sorted.
api_ops() {
  show "$1" "api/openapi/openapi.yaml" | awk '
    /^paths:/ { inp = 1; next }
    inp && /^[^ #]/ { inp = 0 }
    inp && /^  ["]?\// { p = $1; gsub(/["]|:$/, "", p); next }
    inp && p != "" && /^    (get|put|post|delete|patch|head|options|trace|query):/ {
      m = $1; sub(/:$/, "", m); print toupper(m) " " p
    }' | sort -u
}

# Settings named in .env.example at a ref (set or commented out), sorted.
env_keys() {
  show "$1" ".env.example" |
    sed -nE 's/^#?[[:space:]]*([A-Z][A-Z0-9_]*)=.*/\1/p' | sort -u
}

# "name tag" for every image the compose files name literally at a ref.
compose_images() {
  local f
  for f in compose.yaml compose.ha.yaml deployments/compose.production.yaml; do
    show "$1" "$f" |
      sed -nE 's/^[[:space:]]*image:[[:space:]]*["'\'']?([^"'\''[:space:]]+).*/\1/p'
  done | { grep -v '\$' || true; } | sed -E 's/^(.*[^/]):([^:/]+)$/\1 \2/' | sort -u
}

# "file:ARG value" for the version and image arguments of the Dockerfiles.
docker_args() {
  local f
  for f in Dockerfile web/Dockerfile; do
    show "$1" "$f" |
      sed -nE "s#^ARG[[:space:]]+([A-Z_]*(VERSION|IMAGE))=(.*)#$f:\\1 \\3#p"
  done | sort -u
}

# "module version" for the direct requirements of go.mod at a ref.
go_requires() {
  show "$1" "go.mod" | awk '
    /^require \(/ { inr = 1; next }
    inr && /^\)/ { inr = 0; next }
    inr && !/\/\/ indirect/ && NF >= 2 { print $1, $2 }
    /^require [^(]/ && !/\/\/ indirect/ { print $2, $3 }' | sort -u
}

# "package version" for web/package.json dependencies at a ref.
npm_deps() {
  show "$1" "web/package.json" | awk '
    /"(dependencies|devDependencies)": \{/ { ind = 1; next }
    ind && /^[[:space:]]*\}/ { ind = 0; next }
    ind && /":/ {
      line = $0; gsub(/[",]/, "", line); sub(/^[[:space:]]+/, "", line)
      split(line, kv, ": "); print kv[1], kv[2]
    }' | sort -u
}

go_line() { show "$1" "go.mod" | sed -nE "s/^$2[[:space:]]+([^[:space:]]+).*/\\1/p"; }

min_agent() {
  show "$1" "compose.yaml" |
    sed -nE 's/.*NODEGW_MIN_AGENT_VERSION:-([^}]+)\}.*/\1/p' | head -n1
}

# versions_diff OLD NEW: "name old → new", "name new (added)", "name old (removed)"
# for two "name version" lists.
versions_diff() {
  awk -v code='`' '
    NR == FNR { old[$1] = $2; next }
    { new[$1] = $2 }
    END {
      for (n in new) {
        if (!(n in old)) printf "- %s%s%s %s (added)\n", code, n, code, new[n]
        else if (old[n] != new[n]) printf "- %s%s%s %s → %s\n", code, n, code, old[n], new[n]
      }
      for (n in old) if (!(n in new)) printf "- %s%s%s %s (removed)\n", code, n, code, old[n]
    }' "$1" "$2" | sort
}

cmd_notes() {
  local v=${1:?VERSION} to=${2:-HEAD} from url date work n
  [[ $v =~ $tag_re ]] || die "not a release tag: $v"
  git rev-parse -q --verify "$to^{commit}" >/dev/null || die "unknown ref: $to"
  from=$(cmd_previous "$v" "$to")
  url=$(repo_url)
  date=${RELEASE_DATE:-$(date -u +%F)}
  work=$(mktemp -d)
  # shellcheck disable=SC2064 # expand now: $work is local
  trap "rm -rf -- '$work'" RETURN

  local base=${from:-$(git rev-list --max-parents=0 "$to" | tail -n1)}
  changes "$from" "$to" >"$work/changes"
  n=$(grep -c . "$work/changes" || true)

  echo "## $v ($date)"
  echo
  if [ -n "$from" ]; then
    echo "Changes since $from: $n."
  else
    echo "The first release: $n changes."
  fi

  local cat heading
  for cat in feat:Features fix:Fixes security:Security deps:Dependencies docs:Documentation \
    'maint:Build, CI and maintenance' other:Other; do
    heading=${cat#*:} cat=${cat%%:*}
    awk -F'\t' -v c="$cat" '$1 == c' "$work/changes" >"$work/cat"
    [ -s "$work/cat" ] || continue
    echo
    echo "### $heading"
    echo
    awk -F'\t' -v url="$url" '{
      ref = ($2 != "") ? sprintf("[#%s](%s/pull/%s)", $2, url, $2) \
                       : sprintf("[%s](%s/commit/%s)", substr($3, 1, 7), url, $3)
      printf "- %s (%s)\n", $4, ref
    }' "$work/cat"
  done

  echo
  echo "### Before upgrading"
  echo

  # Database migrations.
  git diff --name-only --diff-filter=A "$base" "$to" -- 'migrations/*.sql' | sort >"$work/mig_new"
  git diff --name-only --diff-filter=MDR "$base" "$to" -- 'migrations/*.sql' | sort >"$work/mig_changed"
  if [ -s "$work/mig_new" ]; then
    echo "- **Database migrations** ($(grep -c . "$work/mig_new")), applied by \`make up\` and the CI deploy before the services start:"
    sed -E 's#^migrations/(.*)#  - `\1`#' "$work/mig_new"
  else
    echo "- **Database migrations:** none."
  fi
  if [ -s "$work/mig_changed" ]; then
    echo "- **Warning: migrations that an earlier release shipped were changed**, which the migration policy forbids:"
    sed -E 's#^(.*)#  - `\1`#' "$work/mig_changed"
  fi

  # REST API.
  api_ops "$base" >"$work/api_old"
  api_ops "$to" >"$work/api_new"
  comm -13 "$work/api_old" "$work/api_new" >"$work/api_added"
  comm -23 "$work/api_old" "$work/api_new" >"$work/api_removed"
  if [ -s "$work/api_added" ] || [ -s "$work/api_removed" ]; then
    echo "- **REST API** (\`api/openapi/openapi.yaml\`):"
    sed -E 's#^(.*)#  - Added: `\1`#' "$work/api_added"
    sed -E 's#^(.*)#  - **Removed** (breaks API v1 clients): `\1`#' "$work/api_removed"
  elif ! git diff --quiet "$base" "$to" -- api/openapi/openapi.yaml; then
    echo "- **REST API:** no operation added or removed; the specification changed (fields, descriptions or errors)."
  else
    echo "- **REST API:** unchanged."
  fi

  # The Agent contract.
  local agent_old agent_new proto
  agent_old=$(min_agent "$base")
  agent_new=$(min_agent "$to")
  proto=$(git diff --name-only "$base" "$to" -- api/proto | sed -E 's#^(.*)#`\1`#' | paste -sd, - | sed 's/,/, /g')
  if [ -n "$proto" ]; then
    echo "- **Agent protocol:** changed ($proto)."
  else
    echo "- **Agent protocol:** unchanged."
  fi
  if [ -n "$agent_new" ] && [ "$agent_old" != "$agent_new" ]; then
    echo "- **Minimum Agent version:** ${agent_old:-none} → $agent_new (\`NODEGW_MIN_AGENT_VERSION\`): update the Agents first."
  elif [ -n "$agent_new" ]; then
    echo "- **Minimum Agent version:** $agent_new (unchanged)."
  fi

  # Settings.
  env_keys "$base" >"$work/env_old"
  env_keys "$to" >"$work/env_new"
  comm -13 "$work/env_old" "$work/env_new" >"$work/env_added"
  comm -23 "$work/env_old" "$work/env_new" >"$work/env_removed"
  if [ -s "$work/env_added" ] || [ -s "$work/env_removed" ]; then
    echo "- **Settings** (\`.env.example\`; see \`docs/operations/configuration.md\`):"
    sed -E 's#^(.*)#  - New: `\1`#' "$work/env_added"
    sed -E 's#^(.*)#  - No longer in the example: `\1`#' "$work/env_removed"
  else
    echo "- **Settings:** none added or removed in \`.env.example\`."
  fi

  # Details, only when there are any.
  local details=0
  section_start() {
    if [ "$details" = 0 ]; then
      echo
      echo "### Details"
      details=1
    fi
    echo
    echo "$1"
    echo
  }

  git diff --name-status "$base" "$to" -- 'docs/architecture/architecture-decisions/[0-9]*.md' >"$work/adr"
  if [ -s "$work/adr" ]; then
    section_start "Architecture decisions:"
    local status file title
    while IFS=$'\t' read -r status file; do
      title=$(show "$to" "$file" | sed -n 's/^# //p;' | head -n1)
      case $status in
        A) echo "- New: ${title:-$file} (\`$file\`)" ;;
        D) echo "- Removed: \`$file\`" ;;
        *) echo "- Changed: ${title:-$file} (\`$file\`)" ;;
      esac
    done <"$work/adr"
  fi

  compose_images "$base" >"$work/img_old"
  compose_images "$to" >"$work/img_new"
  versions_diff "$work/img_old" "$work/img_new" >"$work/img"
  if [ -s "$work/img" ]; then
    section_start "Images in the compose files:"
    cat "$work/img"
  fi

  docker_args "$base" >"$work/arg_old"
  docker_args "$to" >"$work/arg_new"
  versions_diff "$work/arg_old" "$work/arg_new" >"$work/arg"
  local go_old go_new
  go_old="$(go_line "$base" go) $(go_line "$base" toolchain)"
  go_new="$(go_line "$to" go) $(go_line "$to" toolchain)"
  if [ -s "$work/arg" ] || [ "$go_old" != "$go_new" ]; then
    section_start "Toolchains and base images:"
    [ "$go_old" = "$go_new" ] || echo "- \`go.mod\`: go/toolchain ${go_old% } → ${go_new% }"
    cat "$work/arg"
  fi

  go_requires "$base" >"$work/go_old"
  go_requires "$to" >"$work/go_new"
  versions_diff "$work/go_old" "$work/go_new" >"$work/go"
  if [ -s "$work/go" ]; then
    section_start "Go modules (direct):"
    cat "$work/go"
  fi

  npm_deps "$base" >"$work/npm_old"
  npm_deps "$to" >"$work/npm_new"
  versions_diff "$work/npm_old" "$work/npm_new" >"$work/npm"
  if [ -s "$work/npm" ]; then
    section_start "Dashboard packages (\`web/package.json\`):"
    cat "$work/npm"
  fi

  echo
  if [ -n "$from" ]; then
    echo "**Full changelog:** $url/compare/$from...$v"
  else
    echo "**Full history:** $url/commits/$v"
  fi
}

# set_package_version FILE VERSION COUNT: the top-level "version" (npm's
# two-space indent) and, in a lockfile, that of the root package ("" in
# "packages"); COUNT of them must exist.
set_package_version() {
  local f=$1 ver=$2 want=$3 tmp
  tmp=$(mktemp)
  awk -v ver="$ver" -v want="$want" '
    function set() { sub(/"version": "[^"]*"/, "\"version\": \"" ver "\""); n++ }
    /^  "version": "[^"]*",?$/ { set() }
    /^    "": \{$/ { root = 1 }
    root && /^      "version": "[^"]*",?$/ { set(); root = 0 }
    root && /^    \}/ { root = 0 }
    { print }
    END { if (n != want) { printf "%d version fields, want %d\n", n, want > "/dev/stderr"; exit 3 } }
  ' "$f" >"$tmp" || { rm -f "$tmp"; die "cannot set the version in $f"; }
  cat "$tmp" >"$f"
  rm -f "$tmp"
}

marker='<!-- New releases go below this line (scripts/release.sh prepare). -->'

cmd_prepare() {
  local v=${1:?VERSION} notes=${2:?NOTES file} tmp
  [[ $v =~ $tag_re ]] || die "not a release tag: $v"
  [ -s "$notes" ] || die "no notes in $notes"
  [[ $(head -n1 "$notes") == "## $v "* ]] || die "$notes is not the notes of $v"
  [ -f CHANGELOG.md ] || die "run from the repository root (no CHANGELOG.md)"
  grep -qxF "$marker" CHANGELOG.md || die "CHANGELOG.md lacks the line: $marker"
  grep -q "^## $v " CHANGELOG.md && die "CHANGELOG.md already has $v"

  set_package_version web/package.json "${v#v}" 1
  set_package_version web/package-lock.json "${v#v}" 2

  tmp=$(mktemp)
  awk -v m="$marker" -v notes="$notes" '
    { print }
    $0 == m { print ""; while ((getline l < notes) > 0) print l }
  ' CHANGELOG.md >"$tmp"
  cat "$tmp" >CHANGELOG.md
  rm -f "$tmp"
}

cmd_section() {
  local v=${1:?VERSION} f=${2:-CHANGELOG.md}
  [[ $v =~ $tag_re ]] || die "not a release tag: $v"
  awk -v v="$v" '
    index($0, "## " v " ") == 1 || $0 == "## " v { on = 1; found = 1; next }
    on && /^## / { exit }
    on { lines[++n] = $0 }
    END {
      while (n > 0 && lines[n] ~ /^[[:space:]]*$/) n--
      s = 1; while (s <= n && lines[s] ~ /^[[:space:]]*$/) s++
      for (i = s; i <= n; i++) print lines[i]
      if (!found) exit 4
    }' "$f" || die "no section for $v in $f"
}

# The references ("#123" or a 7-hex commit) of the change lines in a file.
change_refs() {
  grep -E '^- .*\((\[#[0-9]+\]|\[[0-9a-f]{7}\])\(' "$1" |
    sed -E 's/.*\((\[#[0-9]+\]|\[[0-9a-f]{7}\])\(.*/\1/' | tr -d '[]' | sort -u
}

cmd_missing() {
  local notes=${1:?NOTES} section=${2:?SECTION} r
  comm -23 <(change_refs "$notes") <(grep -oE '#[0-9]+|\b[0-9a-f]{7}\b' "$section" | sort -u) |
    while read -r r; do
      grep -E "^- .*\(\[$r\]\(" "$notes"
    done
}

# The top-level triggers of a workflow file, one per line.
workflow_triggers() {
  awk '
    /^on:[[:space:]]*\[/ { line = $0; sub(/^on:[[:space:]]*\[/, "", line); sub(/\].*/, "", line)
                          gsub(/[[:space:]]/, "", line); n = split(line, t, ","); for (i = 1; i <= n; i++) print t[i]; exit }
    /^on:[[:space:]]*[a-z_]+[[:space:]]*$/ { line = $0; sub(/^on:[[:space:]]*/, "", line); gsub(/[[:space:]]/, "", line); print line; exit }
    /^on:[[:space:]]*$/ { on = 1; next }
    on && /^[^[:space:]#]/ { exit }
    on && /^  [a-z_]+:/ { name = $1; sub(/:.*/, "", name); print name }
  ' "$1"
}

cmd_pr_workflows() {
  local dir=${1:-.github/workflows} f triggers
  [ -d "$dir" ] || die "no directory $dir"
  for f in "$dir"/*.yml "$dir"/*.yaml; do
    [ -f "$f" ] || continue
    triggers=$(workflow_triggers "$f")
    if grep -qx pull_request <<<"$triggers" && grep -qx workflow_dispatch <<<"$triggers"; then
      basename "$f"
    fi
  done | sort
}

case ${1:-} in
  next | previous | notes | prepare | section | missing | pr-workflows)
    c=${1//-/_}
    shift
    "cmd_$c" "$@"
    ;;
  *) awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "$0" >&2; exit 2 ;;
esac
