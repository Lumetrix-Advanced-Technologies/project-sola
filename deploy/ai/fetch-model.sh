#!/usr/bin/env bash
# Download ONE approved open-weight model file (GGUF) for deploy/ai/compose.ai.yml, pinned to a Hugging Face revision
# and checked against its SHA-256. Run it on the server, by hand, after the founders approved that download
# (kb/runbooks/ai-models.md §3: name, source, size and licence of every candidate). Model files never go into Git.
#
#   deploy/ai/fetch-model.sh --list
#   deploy/ai/fetch-model.sh qwen3.5-2b-q4km                 # into $OWLETLY_MODELS_DIR (default /srv/owletly/models)
#   deploy/ai/fetch-model.sh qwen3.5-2b-q4km /data/models --yes
#
# HF_TOKEN (optional) is sent only to huggingface.co, for gated repositories; none of the listed models is gated.
#
# Owletly's own model (beta D5, D-1693): its releases are pinned in deploy/ai/own-models.catalog (the same format; the
# line training/release.sh prints) and live in the PRIVATE Hugging Face organisation. They need the read-only token
# OWLETLY_HUGGINGFACE_TOKEN (the environment, else deploy/prod/.env), sent only to huggingface.co; never HF_TOKEN.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
own_catalog=${OWLETLY_OWN_MODELS_CATALOG:-$here/own-models.catalog}

# name | repository | revision (commit) | file | bytes | sha256 | licence
CATALOG=$(cat <<'EOF'
qwen3.5-0.8b-q4km|unsloth/Qwen3.5-0.8B-GGUF|6ab461498e2023f6e3c1baea90a8f0fe38ab64d0|Qwen3.5-0.8B-Q4_K_M.gguf|532517120|bd258782e35f7f458f8aced1adc053e6e92e89bc735ba3be89d38a06121dc517|Apache-2.0
qwen3.5-2b-q4km|unsloth/Qwen3.5-2B-GGUF|f6d5376be1edb4d416d56da11e5397a961aca8ae|Qwen3.5-2B-Q4_K_M.gguf|1280835840|aaf42c8b7c3cab2bf3d69c355048d4a0ee9973d48f16c731c0520ee914699223|Apache-2.0
qwen3.5-2b-q8|unsloth/Qwen3.5-2B-GGUF|f6d5376be1edb4d416d56da11e5397a961aca8ae|Qwen3.5-2B-Q8_0.gguf|2012012800|1b04acba824817554f4ce23639bc8495ff70453b8fcb047900c731521021f2c1|Apache-2.0
qwen3.5-4b-q4km|unsloth/Qwen3.5-4B-GGUF|e87f176479d0855a907a41277aca2f8ee7a09523|Qwen3.5-4B-Q4_K_M.gguf|2740937888|00fe7986ff5f6b463e62455821146049db6f9313603938a70800d1fb69ef11a4|Apache-2.0
gemma-4-e2b-q4|ggml-org/gemma-4-E2B-it-GGUF|2a8538c2e2d4687953a86c422c7c623cfd022880|gemma-4-E2B-it-Q4_0.gguf|2841481184|8e30dff3ac4c8434c49a7036fa15564bdbb6044e42bf04550bf1a096ad7e6a52|Apache-2.0
gemma-4-e4b-q4|ggml-org/gemma-4-E4B-it-GGUF|8903cb408c7df39cde2ed15fac397e6d7be92951|gemma-4-E4B-it-Q4_0.gguf|4590807392|a555b900214b477d8880e7832e0b8925e139b0159640036b09fe472b6f2097f2|Apache-2.0
qwen3-4b-2507-q4km|unsloth/Qwen3-4B-Instruct-2507-GGUF|a06e946bb6b655725eafa393f4a9745d460374c9|Qwen3-4B-Instruct-2507-Q4_K_M.gguf|2497281120|3605803b982cb64aead44f6c1b2ae36e3acdb41d8e46c8a94c6533bc4c67e597|Apache-2.0
EOF
)

# the own releases: comments and blank lines left out, every field checked (a bad pin is never fetched)
OWN=""
if [[ -f $own_catalog ]]; then
  while IFS= read -r line; do
    [[ -z ${line// /} || $line == \#* ]] && continue
    IFS='|' read -r n r v f b h l extra <<< "$line"
    if [[ -n ${extra:-} || ! $n =~ ^[a-z0-9][a-z0-9.-]*$ || ! $r =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ || ! $v =~ ^[0-9a-f]{40}$ \
          || ! $f =~ ^[A-Za-z0-9._-]+\.gguf$ || ! $b =~ ^[0-9]+$ || ! $h =~ ^[0-9a-f]{64}$ || -z $l ]]; then
      echo "bad catalog line in $own_catalog: $line" >&2
      exit 2
    fi
    OWN+="$line"$'\n'
  done < "$own_catalog"
fi
CATALOG+=$'\n'"${OWN%$'\n'}"
CATALOG=${CATALOG%$'\n'}

is_own() { grep -qE "^${1//./\\.}\|" <<< "$OWN"; }

usage() {
  echo "usage: $0 --list | <name> [models-dir] [--yes]" >&2
  exit 2
}

list() {
  printf '%-20s %9s  %-11s %s\n' NAME SIZE LICENCE SOURCE
  while IFS='|' read -r name repo rev file bytes _sha licence; do
    [[ -n $name ]] || continue
    printf '%-20s %7.2f GB  %-11s https://huggingface.co/%s/blob/%s/%s%s\n' \
      "$name" "$(awk "BEGIN{print $bytes/1e9}")" "$licence" "$repo" "$rev" "$file" "$(is_own "$name" && echo '  (own, private)')"
  done <<< "$CATALOG"
}

[[ $# -ge 1 ]] || usage
if [[ $1 == --list ]]; then
  list
  exit 0
fi

name=$1
shift
dir=${OWLETLY_MODELS_DIR:-/srv/owletly/models}
yes=0
for arg in "$@"; do
  case $arg in
    --yes) yes=1 ;;
    -*) usage ;;
    *) dir=$arg ;;
  esac
done

line=$(grep -E "^${name//./\\.}\|" <<< "$CATALOG" || true)
[[ -n $line ]] || { echo "unknown model '$name' (see --list)" >&2; exit 2; }
IFS='|' read -r _ repo rev file bytes sha licence <<< "$line"
url="https://huggingface.co/${repo}/resolve/${rev}/${file}"

auth=()
if is_own "$name"; then
  # a private release of Owletly's own model: the read-only token of the organisation, from the server's env file
  token=${OWLETLY_HUGGINGFACE_TOKEN:-}
  if [[ -z $token && -r $here/../prod/.env ]]; then
    token=$(sed -n 's/^OWLETLY_HUGGINGFACE_TOKEN=//p' "$here/../prod/.env" | tail -1 | tr -d '"'"'"'')
  fi
  [[ -n $token ]] || { echo "$name is a private release: set OWLETLY_HUGGINGFACE_TOKEN (read-only, deploy/prod/.env)" >&2; exit 1; }
  auth=(-H "Authorization: Bearer ${token}")
elif [[ -n ${HF_TOKEN:-} ]]; then
  auth=(-H "Authorization: Bearer ${HF_TOKEN}")
fi

echo "model:   $name ($licence)"
echo "source:  $url"
echo "size:    $(awk "BEGIN{printf \"%.2f\", $bytes/1e9}") GB"
echo "target:  $dir/$file"
if [[ $yes -ne 1 ]]; then
  read -r -p "Download this approved model? [y/N] " answer
  [[ $answer == y || $answer == Y ]] || { echo "aborted"; exit 1; }
fi

mkdir -p "$dir"
target="$dir/$file"
if [[ -f $target ]] && echo "$sha  $target" | sha256sum -c --status; then
  echo "already present and verified: $target"
  exit 0
fi
free_kb=$(df -Pk "$dir" | awk 'NR==2 {print $4}')
if (( free_kb * 1024 < bytes + 1073741824 )); then
  echo "not enough disk space in $dir (need the file plus 1 GB)" >&2
  exit 1
fi

partial="$target.partial"
curl --fail --location --progress-bar --retry 5 --retry-delay 5 --continue-at - --proto '=https' --tlsv1.2 \
  "${auth[@]}" -o "$partial" "$url"

got=$(stat -c %s "$partial")
if [[ $got -ne $bytes ]]; then
  mv "$partial" "$partial.bad"
  echo "size mismatch: got $got bytes, expected $bytes; kept as $partial.bad" >&2
  exit 1
fi
if ! echo "$sha  $partial" | sha256sum -c --status; then
  mv "$partial" "$partial.bad"   # never resume onto a corrupt file
  echo "SHA-256 mismatch: kept as $partial.bad for inspection; nothing installed" >&2
  exit 1
fi
mv "$partial" "$target"
chmod 0644 "$target"   # the llm container runs as uid 10002 and mounts the directory read-only
chmod 0755 "$dir"
echo "ok: $target (sha256 $sha)"
echo "next: set OWLETLY_LLM_MODEL_FILE=$file in the deploy/ai/profiles/*.env you use, then"
echo "      docker compose --env-file <profile> -f deploy/ai/compose.ai.yml up -d llm"
