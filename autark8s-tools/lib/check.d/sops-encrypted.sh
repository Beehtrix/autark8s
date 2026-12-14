# shellcheck shell=bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Every *.sops.yaml file is encrypted: it has a top-level sops.mac, and every
# value SOPS should have encrypted is an ENC[...] string. A value added by hand
# (an editor, `yq -i`) keeps sops.mac but stays plain text, and gitleaks skips
# *.sops.yaml on the strength of this check.
#
# What SOPS encrypts follows the file's own metadata: encrypted_regex or
# encrypted_suffix say what is encrypted; otherwise unencrypted_regex or
# unencrypted_suffix say what isn't. The creation rules file, .sops.yaml, is not
# an encrypted file.

# Prints the path of every leaf that SOPS should have encrypted but isn't ENC[...], with a tab and "empty" after
# one whose value is empty.
SOPS_PLAINTEXT_LEAVES='
  (.sops.encrypted_regex // "") as $er |
  (.sops.encrypted_suffix // "") as $es |
  (.sops.unencrypted_regex // "") as $ur |
  (.sops.unencrypted_suffix // "") as $us |
  .. | select(tag != "!!map" and tag != "!!seq") | select(path[0] != "sops") |
  ([path[] | select(tag == "!!str")]) as $keys |
  select(
    ($er != "" and ([$keys[] | select(test($er))] | length > 0)) or
    ($er == "" and $es != "" and ([$keys[] | select(test($es + "$"))] | length > 0)) or
    ($er == "" and $es == "" and $ur != "" and ([$keys[] | select(test($ur))] | length == 0)) or
    ($er == "" and $es == "" and $ur == "" and
      ($us == "" or ([$keys[] | select(test($us + "$"))] | length == 0)))
  ) |
  select(tag != "!!str" or (test("^ENC\\[") | not)) |
  (. == "") as $empty |
  (path | map(tostring) | join(".")) + (if $empty then "\tempty" else "" end)
'

check_sops_encrypted() {
  local f leaves bad=0
  while IFS= read -r f; do
    [[ ${f##*/} == .sops.yaml ]] && continue
    if ! yq -e '.sops.mac' "$f" >/dev/null 2>&1; then
      echo "$f: no sops.mac, so it is not encrypted"
      bad=1
      continue
    fi
    if ! leaves=$(yq "$SOPS_PLAINTEXT_LEAVES" "$f" 2>&1); then
      echo "$f: cannot check its values: $leaves"
      bad=1
      continue
    fi
    while IFS=$'\t' read -r leaf empty; do
      [[ -n $leaf ]] || continue
      if [[ -n $empty ]]; then
        echo "$f: $leaf is empty: fill it in with sops edit $f"
      else
        echo "$f: $leaf is not encrypted"
      fi
      bad=1
    done <<<"$leaves"
  done < <(check_files | grep -E '\.sops\.ya?ml$')
  return "$bad"
}
