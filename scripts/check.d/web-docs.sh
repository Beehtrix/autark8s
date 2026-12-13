# shellcheck shell=bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# web-docs/nav.yaml lays out the website; web-docs/README.md describes it.
# - Every Markdown file under docs/ and design/ is a page or index of the
#   layout, matched by one of its globs, or matched by `exclude`.
# - Every listed page and index exists.
# - nav.yaml matches web-docs/nav.schema.json.
# - Entries resolve in file order: a glob adds the matches not listed before it,
#   and a file listed twice fails. No two pages share a route.
# - No `was:` is a live route, and none is on two pages.
# - A glob never takes an excluded file.
# - The top-level `index` is a listed page or section index.
# - Every runbook_url under kubernetes/ is https://autark8s.org/docs/latest/<route>/, a route of a page
#   or index; scripts/publish-oci gives a release its own docs in place of dev.

# _web_docs_regex GLOB: an anchored regex; `*` stops at `/`, `**` does not.
_web_docs_regex() {
  local g=$1
  g=$(printf '%s' "$g" | sed -e 's/[][\.^$+(){}|]/\\&/g' -e 's|\*\*|\x01|g' -e 's|\*|[^/]*|g' -e 's|?|[^/]|g' -e 's|\x01|.*|g')
  printf '^%s$' "$g"
}

# _web_docs_join PARENT SEGMENT: the route of SEGMENT under PARENT.
_web_docs_join() {
  if [[ -z $1 ]]; then printf '%s' "$2"; elif [[ -z $2 ]]; then printf '%s' "$1"; else printf '%s/%s' "$1" "$2"; fi
}

# _web_docs_walk NODE ROUTE: appends the entries under NODE (a yq path), whose route is ROUTE,
# to _wd_entries in file order, as kind<TAB>route<TAB>value: index, page or glob.
# A page's was: routes go to _wd_was, as route<TAB>was.
_web_docs_walk() {
  local node=$1 route=$2 nav=$REPO_ROOT/web-docs/nav.yaml idx file seg kind value i was
  idx=$(yq -r "$node.index // \"\"" "$nav")
  [[ -z $idx ]] || _wd_entries+=("index|$route|$idx")
  while IFS=$'\t' read -r i kind value seg; do
    [[ -n $kind ]] || continue
    case $kind in
      page)
        file=$value
        [[ -n $seg ]] || {
          seg=$(basename "$file" .md)
          seg=${seg,,}
        }
        _wd_entries+=("page|$(_web_docs_join "$route" "$seg")|$file")
        while IFS= read -r was; do
          [[ -z $was ]] || _wd_was+=("$(_web_docs_join "$route" "$seg")"$'\t'"$was")
        done < <(yq -r "$node.pages[$i].was[]? // \"\"" "$nav")
        ;;
      glob) _wd_entries+=("glob|$route|$value") ;;
      group) _web_docs_walk "$node.pages[$i]" "$(_web_docs_join "$route" "$seg")" ;;
    esac
  done < <(yq -r "$node.pages | to_entries | .[] | .key as \$i | .value |
    if tag == \"!!str\" then [\$i, \"page\", ., \"\"]
    elif has(\"page\") then [\$i, \"page\", .page, .route // \"\"]
    elif has(\"glob\") then [\$i, \"glob\", .glob, \"\"]
    else [\$i, \"group\", .group, .route // \"\"] end | @tsv" "$nav")
}

check_web_docs() {
  local nav=$REPO_ROOT/web-docs/nav.yaml bad=0 files md f i n s kind route file glob rx out top
  if [[ ! -f $nav ]]; then
    echo "web-docs/nav.yaml: missing"
    return 1
  fi
  if ! yq -e '.' "$nav" >/dev/null 2>&1; then
    echo "web-docs/nav.yaml: does not parse as YAML"
    return 1
  fi
  if ! out=$(jv -f "$REPO_ROOT/web-docs/nav.schema.json" "$nav" 2>&1); then
    echo "web-docs/nav.yaml: does not match web-docs/nav.schema.json"
    { grep -E '^ *- at ' <<<"$out" || echo "$out"; } | sed 's/^/  /'
    return 1
  fi

  files=$(check_files)
  md=$(grep -E '^(docs|design)/.*\.md$' <<<"$files") || true

  _wd_entries=() _wd_was=()
  n=$(yq -r '.sections | length' "$nav")
  for ((s = 0; s < n; s++)); do
    _web_docs_walk ".sections[$s]" "$(yq -r ".sections[$s].route // \"\"" "$nav")"
  done

  local -a excl=()
  while IFS= read -r glob; do
    [[ -n $glob ]] && excl+=("$(_web_docs_regex "$glob")")
  done < <(yq -r '.exclude[]? // ""' "$nav")

  # Entries resolve in file order; a glob adds the matching files not listed before it.
  declare -A listed=() routes=() reached=()
  _web_docs_excluded() {
    local x
    for x in "${excl[@]}"; do
      [[ $1 =~ $x ]] && return 0
    done
    return 1
  }
  _web_docs_add() {
    if [[ -n ${routes[$1]:-} ]]; then
      echo "web-docs/nav.yaml: route $1 is used by ${routes[$1]} and $2"
      bad=1
    fi
    routes[$1]=$2
    listed[$2]=$1
    reached[$2]=1
  }
  for i in "${_wd_entries[@]}"; do
    IFS='|' read -r kind route file <<<"$i"
    if [[ $kind == glob ]]; then
      rx=$(_web_docs_regex "$file")
      while IFS= read -r f; do
        [[ -n $f ]] || continue
        ! _web_docs_excluded "$f" || continue
        reached[$f]=1
        [[ -z ${listed[$f]+x} ]] || continue
        glob=$(basename "$f" .md)
        _web_docs_add "$(_web_docs_join "$route" "${glob,,}")" "$f"
      done < <(grep -E -- "$rx" <<<"$md" | sort)
      continue
    fi
    if ! grep -qxF -- "$file" <<<"$files"; then
      echo "web-docs/nav.yaml: $file is listed but does not exist"
      bad=1
    fi
    if [[ -n ${listed[$file]+x} ]]; then
      echo "web-docs/nav.yaml: $file is listed twice"
      bad=1
      continue
    fi
    _web_docs_add "$route" "$file"
  done

  declare -A wasby=()
  for i in "${_wd_was[@]}"; do
    route=${i%%$'\t'*}
    file=${i#*$'\t'}
    if [[ -n ${routes[$file]:-} ]]; then
      echo "web-docs/nav.yaml: was: $file, of route $route, is the route of ${routes[$file]}"
      bad=1
    fi
    if [[ -n ${wasby[$file]:-} ]]; then
      echo "web-docs/nav.yaml: was: $file is on both $route and ${wasby[$file]}"
      bad=1
    fi
    wasby[$file]=$route
  done

  top=$(yq -r '.index' "$nav")
  if [[ -z ${listed[$top]+x} ]]; then
    echo "web-docs/nav.yaml: index $top is not a listed page"
    bad=1
  fi

  while IFS= read -r f; do
    [[ -n $f && -z ${reached[$f]:-} ]] || continue
    ! _web_docs_excluded "$f" || continue
    echo "$f: not in web-docs/nav.yaml, and not excluded"
    bad=1
  done <<<"$md"

  local line url
  [[ ! -d $REPO_ROOT/kubernetes ]] || while IFS= read -r line; do
    f=${line%%:*}
    url=${line#*runbook_url:}
    url=${url#"${url%%[![:space:]\"\']*}"}
    url=${url%%[\"\' ]*}
    if [[ ! $url =~ ^https://autark8s\.org/docs/latest/([a-z0-9/-]+)/(#.*)?$ ]]; then
      echo "$f: runbook_url $url isn't https://autark8s.org/docs/latest/<route>/"
      bad=1
    elif [[ -z ${routes[${BASH_REMATCH[1]}]:-} ]]; then
      echo "$f: runbook_url names ${BASH_REMATCH[1]}, which web-docs/nav.yaml has no page for"
      bad=1
    fi
  done < <(cd "$REPO_ROOT" && grep -rHE 'runbook_url:' kubernetes --include='*.yaml' | LC_ALL=C sort)
  return "$bad"
}
